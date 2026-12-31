package deploy

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Deploy run kinds. KindUnknown marks rows from before kinds were recorded.
const (
	KindUnknown    = "unknown"
	KindPublish    = "publish"
	KindRepublish  = "republish"
	KindHook       = "hook"
	KindCacheClear = "cache_clear"
	KindCachePurge = "cache_purge"
)

// RunActor is the user credited with a run, or null when the change was made
// by the system, an unnamed write, or a user since deleted.
type RunActor struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
}

// Run is one deploys row as the admin API shows it. It never carries the
// detail column, which older rows filled with raw error text.
type Run struct {
	ID     int64     `json:"id"`
	Kind   string    `json:"kind"`
	Status string    `json:"status"`
	Actor  *RunActor `json:"actor"`
	// Impersonator is the administrator who made the change while viewing
	// the admin as Actor, or null.
	Impersonator  *RunActor  `json:"impersonator"`
	UploadSkipped bool       `json:"upload_skipped"`
	Summary       string     `json:"summary"`
	StartedAt     time.Time  `json:"started_at"`
	FinishedAt    *time.Time `json:"finished_at"`
	DurationMS    *int64     `json:"duration_ms"`
	PagesTotal    *int       `json:"pages_total"`
	PagesDone     *int       `json:"pages_done"`
	FailedPage    string     `json:"failed_page"`
	FailureReason string     `json:"failure_reason"`
	HookName      string     `json:"hook_name"`
	HTTPStatus    *int       `json:"http_status"`
}

// LiveState is the run visitors see and, when newer, the run that failed
// after it. Either is nil when there is none.
type LiveState struct {
	Live            *Run        `json:"live"`
	LatestFailed    *Run        `json:"latest_failed"`
	CloudflarePages *PagesState `json:"cloudflare_pages,omitempty"`
}

// ErrRunNotFound is returned by GetRun for an id with no row.
var ErrRunNotFound = errors.New("deploy run not found")

// actorExpr falls back to the payload while a running row waits for
// creditRunActor, so crash recovery does not show the actor as deleted or system.
const actorExpr = `COALESCE(deploys.actor_id, (deploys.payload->>'actor_id')::uuid)`
const runFrom = ` FROM deploys LEFT JOIN users ON users.id = ` + actorExpr +
	` LEFT JOIN users impersonator ON impersonator.id = deploys.impersonator_id`
const runColumns = `deploys.id, deploys.kind, deploys.status, ` + actorExpr + `, users.name, deploys.summary,
	deploys.started_at, deploys.finished_at,
	floor(extract(epoch FROM deploys.finished_at - deploys.started_at) * 1000)::bigint,
	deploys.pages_total, deploys.pages_done, deploys.failed_page, deploys.failure_reason,
	deploys.hook_name, deploys.hook_http_status, impersonator.id, impersonator.name,
	COALESCE((deploys.payload->>'upload_skipped')::boolean, false)`

func scanRun(row pgx.Row) (Run, error) {
	var r Run
	var actorID *uuid.UUID
	var actorName *string
	var impersonatorID *uuid.UUID
	var impersonatorName *string
	err := row.Scan(&r.ID, &r.Kind, &r.Status, &actorID, &actorName, &r.Summary,
		&r.StartedAt, &r.FinishedAt, &r.DurationMS,
		&r.PagesTotal, &r.PagesDone, &r.FailedPage, &r.FailureReason, &r.HookName, &r.HTTPStatus,
		&impersonatorID, &impersonatorName, &r.UploadSkipped)
	if actorID != nil && actorName != nil {
		r.Actor = &RunActor{ID: *actorID, Name: *actorName}
	}
	if impersonatorID != nil && impersonatorName != nil {
		r.Impersonator = &RunActor{ID: *impersonatorID, Name: *impersonatorName}
	}
	return r, err
}

// ListRuns returns runs newest first. A cache_purge run with a job repeats a
// purge an earlier row already lists, so it is listed only when it failed. One
// without a job is an address clear RecordAddressPurgeTx added.
func ListRuns(ctx context.Context, pool *pgxpool.Pool, limit, offset int) ([]Run, error) {
	rows, err := pool.Query(ctx, `SELECT `+runColumns+runFrom+`
		WHERE deploys.kind <> '`+KindCachePurge+`' OR deploys.status = 'failed' OR deploys.job_id IS NULL
		ORDER BY deploys.id DESC LIMIT $1 OFFSET $2`, limit, offset)
	if err != nil {
		return nil, err
	}
	return collectRuns(rows)
}

// ListEntryRuns returns the runs started at or after since that hold a change
// of entry, newest first.
func ListEntryRuns(ctx context.Context, pool *pgxpool.Pool, entry uuid.UUID, since time.Time, limit, offset int) ([]Run, error) {
	rows, err := pool.Query(ctx, `SELECT `+runColumns+runFrom+`
		WHERE deploys.started_at >= $1 AND deploys.payload->'entry_ids' ? $2::text
		ORDER BY deploys.id DESC LIMIT $3 OFFSET $4`, since, entry.String(), limit, offset)
	if err != nil {
		return nil, err
	}
	return collectRuns(rows)
}

func collectRuns(rows pgx.Rows) ([]Run, error) {
	defer rows.Close()
	out := []Run{}
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// GetRun returns one run, or ErrRunNotFound.
func GetRun(ctx context.Context, pool *pgxpool.Pool, id int64) (Run, error) {
	r, err := scanRun(pool.QueryRow(ctx, `SELECT `+runColumns+runFrom+` WHERE deploys.id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Run{}, ErrRunNotFound
	}
	return r, err
}

// Live returns the newest succeeded publish or republish, and the newest
// failed run when it started after that one.
func Live(ctx context.Context, pool *pgxpool.Pool) (LiveState, error) {
	var state LiveState
	live, err := scanRun(pool.QueryRow(ctx, `SELECT `+runColumns+runFrom+`
		WHERE deploys.status = 'succeeded' AND deploys.kind IN ('publish', 'republish') ORDER BY deploys.id DESC LIMIT 1`))
	switch {
	case err == nil:
		state.Live = &live
	case !errors.Is(err, pgx.ErrNoRows):
		return state, err
	}
	var after int64
	if state.Live != nil {
		after = state.Live.ID
	}
	failed, err := scanRun(pool.QueryRow(ctx, `SELECT `+runColumns+runFrom+`
		WHERE deploys.status = 'failed' AND deploys.id > $1 ORDER BY deploys.id DESC LIMIT 1`, after))
	switch {
	case err == nil:
		state.LatestFailed = &failed
	case !errors.Is(err, pgx.ErrNoRows):
		return state, err
	}
	return state, nil
}

// RecordCacheClearTx adds a finished cache_clear run in the clearing
// transaction, so the history shows the clear only when it committed.
func RecordCacheClearTx(ctx context.Context, tx pgx.Tx, actorID uuid.UUID, summary string) error {
	_, err := tx.Exec(ctx, `INSERT INTO deploys (status, kind, actor_id, summary, finished_at)
		VALUES ('succeeded', $1, $2, $3, now())`, KindCacheClear, actorID, summary)
	return err
}

// RecordAddressPurgeTx adds a finished cache_purge run in the clearing
// transaction. The caller records its tags with a KindRepurge change, so the
// run that drops them is listed only when it fails.
func RecordAddressPurgeTx(ctx context.Context, tx pgx.Tx, actorID uuid.UUID, summary string) error {
	_, err := tx.Exec(ctx, `INSERT INTO deploys (status, kind, actor_id, impersonator_id, summary, finished_at)
		VALUES ('succeeded', $1, $2, $3, $4, now())`, KindCachePurge, actorID, ImpersonatorFrom(ctx), summary)
	return err
}
