package webhooks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/db"
)

// Delivery states. A pending delivery has a River job that sends or retries it.
const (
	StatusPending   = "pending"
	StatusWaiting   = "waiting" // Held back while the endpoint is off.
	StatusDelivered = "delivered"
	StatusFailed    = "failed"
	StatusDropped   = "dropped" // Waited, and was left out when the endpoint went back on.
)

var deliveryStatuses = []string{StatusPending, StatusWaiting, StatusDelivered, StatusFailed, StatusDropped}

// How many test events, and how many deliveries someone sent again, may wait for
// one endpoint.
const (
	maxWaitingTests   = 5
	maxWaitingResends = 20
)

var (
	errNotRetryable = db.Conflict("this delivery is still queued or waiting")
	errBeingSent    = db.Conflict("this delivery is being sent at the moment; try again when that attempt is over")
	errEndpointOff  = db.Conflict("turn the endpoint on before you retry a delivery")
	errTestsFull    = db.Conflict(fmt.Sprintf("%d test events are already waiting for this endpoint; try again when one has a result", maxWaitingTests))
	errResendsFull  = db.Conflict(fmt.Sprintf("%d deliveries that were sent again are already waiting for this endpoint; try again when one has a result", maxWaitingResends))
)

// The log keeps a delivery for LogRetention and the newest LogPerEndpoint of
// each endpoint, waiting ones included.
const (
	LogRetention   = 30 * 24 * time.Hour
	LogPerEndpoint = 5000
)

// A pending delivery ends as failed at the first cleanup after its job is over:
// the last attempt was cut off, or its result could not be saved. A test also
// ends when its job is testLifetime old, such as when no server ran.
const (
	testLifetime = 3 * time.Minute
	testLost     = "webhook: the test has no result; send another one"
	eventLost    = "webhook: the last attempt has no result; send it again"
)

// Delivery is one row of the log. StatusCode, Error, DurationMS and
// LastAttemptAt describe the last attempt, or the one that arrived while Status
// is delivered.
type Delivery struct {
	ID            int64      `json:"id"`
	EndpointID    uuid.UUID  `json:"endpoint_id"`
	Event         string     `json:"event"`
	Status        string     `json:"status"`
	Attempts      int        `json:"attempts"`
	StatusCode    *int       `json:"status_code"`
	Error         string     `json:"error"`
	DurationMS    *int       `json:"duration_ms"`
	LastAttemptAt *time.Time `json:"last_attempt_at"`
	CreatedAt     time.Time  `json:"created_at"`
}

// DeliveryDetail adds what was sent and what came back. Both are nil for a
// caller who may not read them.
type DeliveryDetail struct {
	Delivery
	Payload      json.RawMessage `json:"payload"`
	ResponseBody *string         `json:"response_body"`
}

const deliveryCols = `id, endpoint_id, event, status, attempts, status_code, error, duration_ms, last_attempt_at, created_at`

// Filter narrows the log. Zero fields match everything.
type Filter struct {
	EndpointID uuid.UUID
	Status     string
}

// Deliveries returns the log, newest first.
func (s *Store) Deliveries(ctx context.Context, f Filter, limit, offset int) ([]Delivery, error) {
	if f.Status != "" && !slices.Contains(deliveryStatuses, f.Status) {
		return nil, ValidationError{Msg: "status must be pending, waiting, delivered, failed or dropped", Field: "status"}
	}
	rows, err := s.pool.Query(ctx, `SELECT `+deliveryCols+` FROM webhook_deliveries
		WHERE ($1::uuid IS NULL OR endpoint_id = $1) AND ($2 = '' OR status = $2)
		ORDER BY id DESC LIMIT $3 OFFSET $4`,
		uuid.NullUUID{UUID: f.EndpointID, Valid: f.EndpointID != uuid.Nil}, f.Status, limit, offset)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Delivery])
}

func (s *Store) Delivery(ctx context.Context, id int64) (DeliveryDetail, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+deliveryCols+`, payload, response_body FROM webhook_deliveries WHERE id = $1`, id)
	if err != nil {
		return DeliveryDetail{}, err
	}
	return deliveryRow(pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[DeliveryDetail]))
}

func deliveryRow[T any](d T, err error) (T, error) {
	if errors.Is(err, pgx.ErrNoRows) {
		return d, ErrNotFound
	}
	return d, err
}

// Test queues one delivery that says nothing about the site's content. It is
// sent once, also to an endpoint that is off, and does not count as one of its
// failures. It returns a conflict while maxWaitingTests wait for the endpoint.
func (s *Store) Test(ctx context.Context, endpoint uuid.UUID) (Delivery, error) {
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) (Delivery, error) {
		var id uuid.UUID
		err := tx.QueryRow(ctx, `SELECT id FROM webhook_endpoints WHERE id = $1 FOR NO KEY UPDATE`, endpoint).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return Delivery{}, ErrNotFound
		}
		if err != nil {
			return Delivery{}, err
		}
		if err := checkRoom(ctx, tx, id, EventTest); err != nil {
			return Delivery{}, err
		}
		payload, err := json.Marshal(map[string]any{"event": EventTest, "timestamp": time.Now().UTC()})
		if err != nil {
			return Delivery{}, err
		}
		queued, err := queueTx(ctx, tx, s.jobs, []uuid.UUID{id}, EventTest, payload)
		if err != nil {
			return Delivery{}, err
		}
		return readDelivery(ctx, tx, queued[0].DeliveryID)
	})
}

// Retry sends a finished delivery again, with the same id and payload. Its new
// job replaces a retry that was planned before the delivery was dropped. It
// returns a conflict while maxWaitingResends wait for the endpoint, or
// maxWaitingTests for a test event.
func (s *Store) Retry(ctx context.Context, id int64) (Delivery, error) {
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) (Delivery, error) {
		var on bool
		err := tx.QueryRow(ctx, `SELECT e.disabled_at IS NULL FROM webhook_endpoints e JOIN webhook_deliveries d ON d.endpoint_id = e.id
			WHERE d.id = $1 FOR NO KEY UPDATE OF e`, id).Scan(&on)
		if errors.Is(err, pgx.ErrNoRows) {
			return Delivery{}, ErrNotFound
		}
		if err != nil {
			return Delivery{}, err
		}
		args := DeliverArgs{DeliveryID: id}
		err = tx.QueryRow(ctx, `UPDATE webhook_deliveries SET status = 'pending', resent = event <> $2
			WHERE id = $1 AND status NOT IN ('pending', 'waiting') RETURNING endpoint_id, event, payload, resent`, id, EventTest).
			Scan(&args.EndpointID, &args.Event, &args.Payload, &args.Resent)
		if errors.Is(err, pgx.ErrNoRows) {
			return Delivery{}, errNotRetryable
		}
		if err != nil {
			return Delivery{}, err
		}
		if !on && args.Event != EventTest {
			return Delivery{}, errEndpointOff
		}
		if err := deletePlannedJob(ctx, tx, id); err != nil {
			return Delivery{}, err
		}
		if err := checkRoom(ctx, tx, args.EndpointID, args.Event); err != nil {
			return Delivery{}, err
		}
		if err := insertJobs(ctx, tx, s.jobs, []DeliverArgs{args}); err != nil {
			return Delivery{}, err
		}
		return readDelivery(ctx, tx, id)
	})
}

// deletePlannedJob deletes what River has yet to run for a delivery. It returns
// errBeingSent when an attempt runs, which River would retry next to a new job.
func deletePlannedJob(ctx context.Context, tx pgx.Tx, delivery int64) error {
	if _, err := tx.Exec(ctx, `DELETE FROM river_job WHERE kind = 'webhook_delivery' AND finalized_at IS NULL AND state <> 'running'
		AND args @> jsonb_build_object('delivery_id', $1::bigint)`, delivery); err != nil {
		return err
	}
	var running bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM river_job WHERE kind = 'webhook_delivery' AND finalized_at IS NULL
		AND args @> jsonb_build_object('delivery_id', $1::bigint))`, delivery).Scan(&running); err != nil {
		return err
	}
	if running {
		return errBeingSent
	}
	return nil
}

// checkRoom refuses a test event, or else a delivery that is sent again, when as
// many as may wait for the endpoint do. The caller holds the endpoint's row FOR NO
// KEY UPDATE, so two callers can't both take the last place.
func checkRoom(ctx context.Context, tx pgx.Tx, endpoint uuid.UUID, event string) error {
	var tests, resends int
	if err := tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE d.event = $2), count(*) FILTER (WHERE d.resent)
		FROM river_job j JOIN webhook_deliveries d ON d.id = (j.args->>'delivery_id')::bigint
		WHERE j.kind = 'webhook_delivery' AND j.finalized_at IS NULL AND j.args @> jsonb_build_object('endpoint_id', $1::uuid)
			AND d.status = 'pending'`, endpoint, EventTest).Scan(&tests, &resends); err != nil {
		return err
	}
	switch {
	case event == EventTest && tests >= maxWaitingTests:
		return errTestsFull
	case event != EventTest && resends >= maxWaitingResends:
		return errResendsFull
	}
	return nil
}

func readDelivery(ctx context.Context, tx pgx.Tx, id int64) (Delivery, error) {
	rows, err := tx.Query(ctx, `SELECT `+deliveryCols+` FROM webhook_deliveries WHERE id = $1`, id)
	if err != nil {
		return Delivery{}, err
	}
	return deliveryRow(pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[Delivery]))
}

// queueTx logs one delivery of payload per endpoint and queues its job. The
// caller holds the endpoints' rows, so none can be deleted before it commits.
func queueTx(ctx context.Context, tx pgx.Tx, jobs *river.Client[pgx.Tx], endpoints []uuid.UUID, event string, payload []byte) ([]DeliverArgs, error) {
	rows, err := tx.Query(ctx, `INSERT INTO webhook_deliveries (id, endpoint_id, event, payload)
		SELECT nextval('river_job_id_seq'), endpoint, $2, $3 FROM unnest($1::uuid[]) AS endpoint
		RETURNING id, endpoint_id, event, payload, false`, endpoints, event, payload)
	if err != nil {
		return nil, err
	}
	queued, err := pgx.CollectRows(rows, pgx.RowToStructByPos[DeliverArgs])
	if err != nil {
		return nil, fmt.Errorf("log webhook deliveries: %w", err)
	}
	return queued, insertJobs(ctx, tx, jobs, queued)
}

func insertJobs(ctx context.Context, tx pgx.Tx, jobs *river.Client[pgx.Tx], deliveries []DeliverArgs) error {
	if len(deliveries) == 0 {
		return nil
	}
	params := make([]river.InsertManyParams, len(deliveries))
	for i, args := range deliveries {
		params[i] = river.InsertManyParams{Args: args}
	}
	_, err := jobs.InsertManyTx(ctx, tx, params)
	return err
}

type CleanupArgs struct{}

func (CleanupArgs) Kind() string { return "cleanup_webhook_deliveries" }

func (CleanupArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{
		Queue: ManualQueue, MaxAttempts: 5,
		UniqueOpts: river.UniqueOpts{ByState: []rivertype.JobState{
			rivertype.JobStateAvailable, rivertype.JobStatePending, rivertype.JobStateRetryable,
			rivertype.JobStateRunning, rivertype.JobStateScheduled,
		}},
	}
}

// CleanupWorker keeps the log bounded, ends deliveries that will get no result
// and forgets replaced secrets that no longer sign.
type CleanupWorker struct {
	river.WorkerDefaults[CleanupArgs]
	pool *pgxpool.Pool
}

func NewCleanupWorker(pool *pgxpool.Pool) *CleanupWorker {
	return &CleanupWorker{pool: pool}
}

func (w *CleanupWorker) Work(ctx context.Context, _ *river.Job[CleanupArgs]) error {
	return cleanUp(ctx, w.pool, LogRetention, LogPerEndpoint)
}

// cleanUp keeps pending deliveries past perEndpoint, since a large import queues
// more than the log keeps.
func cleanUp(ctx context.Context, pool *pgxpool.Pool, retention time.Duration, perEndpoint int) error {
	// A delivery can be dropped and sent again while this runs. The check of xmin
	// then leaves its row, since the new job is not visible to this statement.
	if _, err := pool.Exec(ctx, `WITH lost AS (
			SELECT id, xmin AS version FROM webhook_deliveries d WHERE status = 'pending' AND NOT EXISTS (SELECT 1 FROM river_job
				WHERE kind = 'webhook_delivery' AND finalized_at IS NULL AND (args->>'delivery_id')::bigint = d.id
					AND (d.event <> $1 OR created_at > now() - make_interval(secs => $2))))
		UPDATE webhook_deliveries d SET status = 'failed', error = CASE WHEN d.event = $1 THEN $3 ELSE $4 END
		FROM lost WHERE d.id = lost.id AND d.xmin = lost.version`,
		EventTest, testLifetime.Seconds(), testLost, eventLost); err != nil {
		return fmt.Errorf("end webhook deliveries without a result: %w", err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM webhook_deliveries WHERE created_at < now() - make_interval(secs => $1)`,
		retention.Seconds()); err != nil {
		return fmt.Errorf("delete old webhook deliveries: %w", err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM webhook_deliveries d USING webhook_endpoints e, LATERAL (
			SELECT id FROM webhook_deliveries WHERE endpoint_id = e.id ORDER BY id DESC OFFSET $1 LIMIT 1) AS newest_extra
		WHERE d.endpoint_id = e.id AND d.id <= newest_extra.id AND d.status <> 'pending'`, perEndpoint); err != nil {
		return fmt.Errorf("delete extra webhook deliveries: %w", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE webhook_endpoints SET previous_secret_sealed = '', previous_secret_expires_at = NULL
		WHERE previous_secret_expires_at < now()`); err != nil {
		return fmt.Errorf("delete replaced webhook secrets: %w", err)
	}
	return nil
}

func CleanupPeriodicJob() *river.PeriodicJob {
	return river.NewPeriodicJob(river.PeriodicInterval(5*time.Minute), func() (river.JobArgs, *river.InsertOpts) {
		return CleanupArgs{}, nil
	}, &river.PeriodicJobOpts{RunOnStart: true})
}
