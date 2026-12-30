package webhooks

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"gocms/api/internal/botauth"
	"gocms/api/internal/content"
	"gocms/api/internal/db"
	"gocms/api/internal/deploy"
	"gocms/api/internal/model"
	"gocms/api/internal/redirects"
)

// DeliveryTimeout bounds one POST, from dial to the end of the response.
const DeliveryTimeout = 10 * time.Second

// An endpoint is switched off after this many failed attempts in a row, once
// they span at least this long, so a short outage on a busy site does not do it.
const (
	disableAfterFailures = 10
	disableAfter         = time.Hour
)

// A response body is read up to responseReadLimit, and the log keeps the first
// responseKept bytes of it.
const (
	responseReadLimit = 64 << 10
	responseKept      = 4 << 10
)

// ManualQueue runs the deliveries someone sent again, so a slow receiver of
// those takes no worker from the events of other endpoints. The log's cleanup
// runs there too and goes first.
const ManualQueue = "webhooks_manual"

// TestQueue runs the test events. They are limited for each endpoint only, so
// they have their own workers.
const TestQueue = "webhooks_tests"

// DeliverArgs carries the payload already rendered at enqueue time, so a
// retry sends the same bytes and the entry may since have changed or gone.
// DeliveryID is the delivery's row in the log. Jobs queued before the log
// existed have none until their first attempt gives them their own id.
type DeliverArgs struct {
	DeliveryID int64           `json:"delivery_id,omitempty"`
	EndpointID uuid.UUID       `json:"endpoint_id"`
	Event      string          `json:"event"`
	Payload    json.RawMessage `json:"payload"`
	// Resent marks an entry event that someone sent again.
	Resent bool `json:"resent,omitempty"`
}

func (DeliverArgs) Kind() string { return "webhook_delivery" }

// River's default retry policy backs off by attempt^4 seconds, so ten
// attempts span roughly five hours. A test gets one, since someone waits for
// its result.
func (a DeliverArgs) InsertOpts() river.InsertOpts {
	switch {
	case a.Event == EventTest:
		return river.InsertOpts{Queue: TestQueue, MaxAttempts: 1}
	case a.Resent:
		return river.InsertOpts{Queue: ManualQueue, MaxAttempts: 10, Priority: 2}
	}
	return river.InsertOpts{Queue: "webhooks", MaxAttempts: 10}
}

// Payload is the JSON body of every delivery. It never carries the entry body.
type Payload struct {
	Event     string    `json:"event"`
	EntryID   uuid.UUID `json:"entry_id"`
	Type      string    `json:"type"`
	Lang      string    `json:"lang"`
	Slug      string    `json:"slug"`
	URL       string    `json:"url"`
	Timestamp time.Time `json:"timestamp"`
}

// Notifier implements content.EntryEventNotifier.
type Notifier struct {
	client  *river.Client[pgx.Tx]
	siteURL string
	model   *model.Model
}

func NewNotifier(client *river.Client[pgx.Tx], siteURL string) *Notifier {
	return &Notifier{client: client, siteURL: strings.TrimRight(siteURL, "/"), model: content.DeclaredModel()}
}

// WithModel makes entry addresses follow the same model as the content store
// a test or the server wired the notifier to.
func (n *Notifier) WithModel(m *model.Model) *Notifier {
	n.model = m
	return n
}

// EntryEventTx queues one delivery per endpoint subscribed to event in the
// entry's language, switched off or not: the worker holds back those of an
// endpoint that is off, so a content write never waits for one to be switched.
func (n *Notifier) EntryEventTx(ctx context.Context, tx pgx.Tx, event string, e content.Entry) error {
	rows, err := tx.Query(ctx, `SELECT id FROM webhook_endpoints
		WHERE $1 = ANY (events) AND (languages = '{}' OR $2 = ANY (languages)) ORDER BY id FOR KEY SHARE`, event, e.Lang)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil || len(ids) == 0 {
		return err
	}
	langs, err := redirects.AllLanguages(ctx, tx)
	if err != nil {
		return err
	}
	ref := redirects.EntryRef{Type: e.Type, Slug: e.Slug, Lang: e.Lang, Homepage: e.WasHomepage}
	if !ref.Homepage {
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM entries WHERE id = $1 AND `+redirects.IsHomepage+`)`, e.ID).Scan(&ref.Homepage); err != nil {
			return err
		}
	}
	url := redirects.EntryPathForModel(ref, langs, n.model)
	if url != "" { // Empty for a type without pages.
		// A webhook payload is machine-facing, so the address carries the
		// canonical encoded spelling, not the stored raw one.
		url = n.siteURL + redirects.PagePath(url)
	}
	payload, err := json.Marshal(Payload{
		Event: event, EntryID: e.ID, Type: e.Type, Lang: e.Lang, Slug: e.Slug,
		URL: url, Timestamp: time.Now().UTC(),
	})
	if err != nil {
		return err
	}
	_, err = queueTx(ctx, tx, n.client, ids, event, payload)
	return err
}

type Worker struct {
	river.WorkerDefaults[DeliverArgs]
	pool    *pgxpool.Pool
	http    *http.Client
	signer  *botauth.Signer
	secrets *Secrets
}

// NewWorker delivers through a client that refuses non-public addresses unless
// allowPrivate is set for local development. Redirects are never followed. A
// nil signer skips the Web Bot Auth signature.
func NewWorker(pool *pgxpool.Pool, signer *botauth.Signer, secrets *Secrets, allowPrivate bool) *Worker {
	client := botauth.PublicHTTPClient(DeliveryTimeout)
	if allowPrivate {
		client = &http.Client{
			Timeout:       DeliveryTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
	}
	return &Worker{pool: pool, http: client, signer: signer, secrets: secrets}
}

func (w *Worker) Timeout(*river.Job[DeliverArgs]) time.Duration {
	return DeliveryTimeout + 5*time.Second
}

func (w *Worker) Work(ctx context.Context, job *river.Job[DeliverArgs]) error {
	args := job.Args
	beforeLog := args.DeliveryID == 0
	if beforeLog {
		args.DeliveryID = job.ID
	}
	to, err := w.claim(ctx, job.ID, args, beforeLog)
	if err != nil || to == nil {
		return err
	}
	out := outcome{at: time.Now(), last: job.Attempt >= job.MaxAttempts}
	out.sendErr = w.send(ctx, *to, args, &out)
	out.duration = time.Since(out.at)
	return errors.Join(out.sendErr, w.record(ctx, job.ID, args, out))
}

// target is where and how to send one delivery. next is the secret that takes
// over when an ongoing rotation ends.
type target struct {
	url, secret, next string
	unreadable        error
}

// claim returns nil when there is nothing to send: the endpoint is gone or off,
// or the log has no pending delivery, such as when River runs a job again that
// had finished, or when the delivery was dropped and cleaned up since. It also
// leaves the delivery to a newer job for it, which a server of an older release
// can queue next to a planned retry. Only a job queued before the log existed adds
// its own row, and only once: from then on its stored args name the delivery.
func (w *Worker) claim(ctx context.Context, job int64, args DeliverArgs, beforeLog bool) (*target, error) {
	return db.InTx(ctx, w.pool, func(tx pgx.Tx) (*target, error) {
		var to target
		var plain, sealed, previous string
		var on bool
		err := tx.QueryRow(ctx, `SELECT url, secret, secret_sealed,
				CASE WHEN previous_secret_expires_at > now() THEN previous_secret_sealed ELSE '' END, disabled_at IS NULL
			FROM webhook_endpoints WHERE id = $1 FOR SHARE`, args.EndpointID).Scan(&to.url, &plain, &sealed, &previous, &on)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if beforeLog {
			if _, err := tx.Exec(ctx, `INSERT INTO webhook_deliveries (id, endpoint_id, event, payload) VALUES ($1, $2, $3, $4)
				ON CONFLICT (id) DO NOTHING`, args.DeliveryID, args.EndpointID, args.Event, args.Payload); err != nil {
				return nil, err
			}
			if _, err := tx.Exec(ctx, `UPDATE river_job SET args = args || jsonb_build_object('delivery_id', id) WHERE id = $1`, args.DeliveryID); err != nil {
				return nil, err
			}
		}
		if !on && args.Event != EventTest {
			_, err := tx.Exec(ctx, `UPDATE webhook_deliveries SET status = 'waiting' WHERE id = $1 AND status = 'pending'`, args.DeliveryID)
			return nil, err
		}
		var pending bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM webhook_deliveries WHERE id = $1 AND status = 'pending')
			AND NOT EXISTS (SELECT 1 FROM river_job WHERE kind = 'webhook_delivery' AND finalized_at IS NULL AND id > $2
				AND args @> jsonb_build_object('delivery_id', $1::bigint))`,
			args.DeliveryID, job).Scan(&pending); err != nil || !pending {
			return nil, err
		}
		to.secret, to.unreadable = w.secrets.open(args.EndpointID, plain, sealed)
		if previous != "" && to.unreadable == nil {
			to.next = to.secret
			to.secret, to.unreadable = w.secrets.open(args.EndpointID, "", previous)
		}
		return &to, nil
	})
}

// outcome is what one attempt led to. status is nil when no response arrived.
type outcome struct {
	at       time.Time
	duration time.Duration
	status   *int
	body     string
	sendErr  error
	last     bool
}

func (w *Worker) send(ctx context.Context, to target, args DeliverArgs, out *outcome) error {
	if to.unreadable != nil {
		return to.unreadable
	}
	body := []byte(args.Payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, to.url, bytes.NewReader(body))
	if err != nil {
		return errors.New("webhook: invalid URL")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CMS-Event", args.Event)
	req.Header.Set("X-CMS-Delivery", strconv.FormatInt(args.DeliveryID, 10))
	now := time.Now()
	deploy.SignHook(req, to.secret, body, now)
	if to.next != "" {
		next := &http.Request{Header: http.Header{}}
		deploy.SignHook(next, to.next, body, now)
		req.Header.Set("X-CMS-Timestamp-Signature-Next", next.Header.Get("X-CMS-Timestamp-Signature"))
	}
	if w.signer != nil {
		w.signer.SignRequest(req)
	}
	resp, err := w.http.Do(req)
	if err != nil {
		// The URL can carry a token in its query; keep it out of the log.
		if uerr, ok := errors.AsType[*url.Error](err); ok {
			err = uerr.Err
		}
		return errors.New(loggable("webhook: "+err.Error(), to))
	}
	defer resp.Body.Close()
	// What arrived before a read error is still worth showing.
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, responseReadLimit))
	out.status, out.body = &resp.StatusCode, loggable(string(raw), to)
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("webhook returned %d", resp.StatusCode)
	}
	return nil
}

// loggable makes text from a receiver fit for the log: without the secrets it
// may echo, valid for PostgreSQL, which takes no NUL, and cut to responseKept.
func loggable(text string, to target) string {
	for _, secret := range []string{to.secret, to.next} {
		if secret != "" {
			text = strings.ReplaceAll(text, secret, "[secret]")
		}
	}
	text = strings.ReplaceAll(text, "\x00", "")
	if len(text) > responseKept {
		text = text[:responseKept]
	}
	return strings.ToValidUTF8(text, "")
}

// record writes the attempt to the log and, except for a test, to the endpoint,
// which it switches off when it keeps failing. A success marks the delivery as
// delivered whatever else is queued for it, and a newer job then sends nothing.
// A failure that comes after it adds only to the attempts. After any other
// failure the status belongs to the newest open job, as in claim.
func (w *Worker) record(ctx context.Context, job int64, args DeliverArgs, out outcome) error {
	ctx = context.WithoutCancel(ctx)
	status, detail := StatusDelivered, ""
	if out.sendErr != nil {
		detail = out.sendErr.Error()
		status = StatusPending
		if out.last {
			status = StatusFailed
		}
	}
	switchedOff := false
	err := pgx.BeginFunc(ctx, w.pool, func(tx pgx.Tx) error {
		if args.Event != EventTest {
			// A slow earlier attempt must not overwrite a newer outcome.
			if _, err := tx.Exec(ctx, `UPDATE webhook_endpoints
				SET last_status = $2, last_error = $3, last_delivery_at = $4, last_duration_ms = $5,
					failures = CASE WHEN $3 = '' THEN 0 ELSE failures + 1 END,
					failing_since = CASE WHEN $3 = '' THEN NULL ELSE coalesce(failing_since, $4) END
				WHERE id = $1 AND (last_delivery_at IS NULL OR last_delivery_at <= $4)`,
				args.EndpointID, out.status, detail, out.at, out.duration.Milliseconds()); err != nil {
				return err
			}
			tag, err := tx.Exec(ctx, `UPDATE webhook_endpoints SET disabled_at = now(), disabled_reason = $2
				WHERE id = $1 AND disabled_at IS NULL AND failures >= $3 AND failing_since <= $4`,
				args.EndpointID, DisabledByFailing, disableAfterFailures, out.at.Add(-disableAfter))
			if err != nil {
				return err
			}
			switchedOff = tag.RowsAffected() > 0
		}
		// Locked in a statement of its own, so the update below also sees a job
		// that was queued by a transaction it waited for.
		var before string
		err := tx.QueryRow(ctx, `SELECT status FROM webhook_deliveries WHERE id = $1 FOR NO KEY UPDATE`, args.DeliveryID).Scan(&before)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // Deleted during the attempt.
		}
		if err != nil {
			return err
		}
		if before == StatusDelivered && status != StatusDelivered {
			_, err := tx.Exec(ctx, `UPDATE webhook_deliveries SET attempts = attempts + 1 WHERE id = $1`, args.DeliveryID)
			return err
		}
		// The delivery may have been dropped during the attempt. A failure then
		// leaves it so; a success is what the receiver has seen.
		_, err = tx.Exec(ctx, `UPDATE webhook_deliveries SET status = CASE WHEN $2 = 'delivered' OR (status = 'pending'
					AND NOT EXISTS (SELECT 1 FROM river_job WHERE kind = 'webhook_delivery' AND finalized_at IS NULL AND id > $8
						AND args @> jsonb_build_object('delivery_id', $1::bigint))) THEN $2 ELSE status END,
				attempts = attempts + 1, status_code = $3, error = $4, response_body = $5, duration_ms = $6, last_attempt_at = $7
			WHERE id = $1`,
			args.DeliveryID, status, out.status, detail, out.body, out.duration.Milliseconds(), out.at, job)
		return err
	})
	if err == nil && switchedOff {
		slog.WarnContext(ctx, "webhook endpoint switched off after repeated failures", "event", "webhook.endpoint_disabled", "endpoint_id", args.EndpointID)
	}
	return err
}
