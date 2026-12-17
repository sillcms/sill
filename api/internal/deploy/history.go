package deploy

import (
	"context"
	"errors"
	"time"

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
)

// Run is one deploys row as the admin API shows it. It never carries the
// detail column, which older rows filled with raw error text.
type Run struct {
	ID            int64      `json:"id"`
	Kind          string     `json:"kind"`
	Status        string     `json:"status"`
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
	Live         *Run `json:"live"`
	LatestFailed *Run `json:"latest_failed"`
}

// ErrRunNotFound is returned by GetRun for an id with no row.
var ErrRunNotFound = errors.New("deploy run not found")

const runColumns = `id, kind, status, started_at, finished_at,
	floor(extract(epoch FROM finished_at - started_at) * 1000)::bigint,
	pages_total, pages_done, failed_page, failure_reason, hook_name, hook_http_status`

func scanRun(row pgx.Row) (Run, error) {
	var r Run
	err := row.Scan(&r.ID, &r.Kind, &r.Status, &r.StartedAt, &r.FinishedAt, &r.DurationMS,
		&r.PagesTotal, &r.PagesDone, &r.FailedPage, &r.FailureReason, &r.HookName, &r.HTTPStatus)
	return r, err
}

// ListRuns returns runs newest first.
func ListRuns(ctx context.Context, pool *pgxpool.Pool, limit, offset int) ([]Run, error) {
	rows, err := pool.Query(ctx, `SELECT `+runColumns+` FROM deploys ORDER BY id DESC LIMIT $1 OFFSET $2`, limit, offset)
	if err != nil {
		return nil, err
	}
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
	r, err := scanRun(pool.QueryRow(ctx, `SELECT `+runColumns+` FROM deploys WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Run{}, ErrRunNotFound
	}
	return r, err
}

// Live returns the newest succeeded publish or republish, and the newest
// failed run when it started after that one.
func Live(ctx context.Context, pool *pgxpool.Pool) (LiveState, error) {
	var state LiveState
	live, err := scanRun(pool.QueryRow(ctx, `SELECT `+runColumns+` FROM deploys
		WHERE status = 'succeeded' AND kind IN ('publish', 'republish') ORDER BY id DESC LIMIT 1`))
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
	failed, err := scanRun(pool.QueryRow(ctx, `SELECT `+runColumns+` FROM deploys
		WHERE status = 'failed' AND id > $1 ORDER BY id DESC LIMIT 1`, after))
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
func RecordCacheClearTx(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `INSERT INTO deploys (status, kind, finished_at) VALUES ('succeeded', $1, now())`, KindCacheClear)
	return err
}
