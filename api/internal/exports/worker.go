package exports

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"gocms/api/internal/adminevents"
	"gocms/api/internal/content"
	"gocms/api/internal/storage"
)

// Worker writes one export run. A retry rewrites the file under the same key,
// and a run that already succeeded is left alone.
type Worker struct {
	river.WorkerDefaults[RunArgs]
	pool    *pgxpool.Pool
	content *content.Store
	driver  storage.Driver
	siteURL string
}

// NewWorker takes the public site URL, which WXR files use for links and
// absolute media URLs.
func NewWorker(pool *pgxpool.Pool, entries *content.Store, driver storage.Driver, siteURL string) *Worker {
	return &Worker{pool: pool, content: entries, driver: driver, siteURL: strings.TrimRight(siteURL, "/")}
}

func (w *Worker) Timeout(*river.Job[RunArgs]) time.Duration { return 30 * time.Minute }

// stageError carries the failure reason shown to admins; River keeps the cause
// in the job's errors.
type stageError struct {
	reason string
	err    error
}

func (e stageError) Error() string { return e.reason + ": " + e.err.Error() }
func (e stageError) Unwrap() error { return e.err }

func (w *Worker) Work(ctx context.Context, job *river.Job[RunArgs]) error {
	var format string
	var f Filters
	err := w.pool.QueryRow(ctx, `UPDATE export_runs
		SET status = 'running', started_at = coalesce(started_at, now()), progress = 0
		WHERE id = $1 AND status <> 'succeeded'
		RETURNING format, filters`, job.Args.RunID).Scan(&format, &f)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	notifyExport(ctx, w.pool, job.Args.RunID.String(), "running")
	key, size, written, err := w.write(ctx, job.Args.RunID.String(), format, f, func(n int) error {
		_, err := w.pool.Exec(ctx, `UPDATE export_runs SET progress = $2 WHERE id = $1`, job.Args.RunID, n)
		return err
	})
	if err != nil {
		return w.fail(ctx, job, "", err)
	}
	_, err = w.pool.Exec(ctx, `UPDATE export_runs
		SET status = 'succeeded', progress = $2, file_key = $3, size_bytes = $4, error = '',
			finished_at = now(), expires_at = now() + make_interval(secs => $5)
		WHERE id = $1`, job.Args.RunID, written, key, size, FileTTL.Seconds())
	if err != nil {
		return w.fail(ctx, job, key, stageError{"could not record the finished export", err})
	}
	notifyExport(ctx, w.pool, job.Args.RunID.String(), "succeeded")
	return nil
}

func (w *Worker) write(ctx context.Context, id, format string, f Filters, progress func(int) error) (string, int64, int, error) {
	tmp, err := os.CreateTemp("", "export-*")
	if err != nil {
		return "", 0, 0, stageError{"could not prepare the export file", err}
	}
	defer func() {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
	}()
	keep := func(e content.Entry) bool { return f.keep(e.Status, e.Type, e.Lang) }
	ext, contentType := ".jsonl", "application/x-ndjson"
	var written int
	switch {
	case f.IncludeMedia:
		ext, contentType = ".zip", "application/zip"
		written, err = w.writeBundle(ctx, tmp, format, f, keep, progress)
	case format == "wxr":
		ext, contentType = ".xml", "application/xml"
		written, err = w.writeWXR(ctx, tmp, f, keep, nil, progress)
	default:
		written, err = w.content.ExportJSONL(ctx, "", tmp, keep, progress)
	}
	if err != nil {
		if _, ok := errors.AsType[stageError](err); !ok {
			err = stageError{"could not read entries", err}
		}
		return "", 0, 0, err
	}
	size, err := tmp.Seek(0, io.SeekCurrent)
	if err != nil {
		return "", 0, 0, stageError{"could not prepare the export file", err}
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return "", 0, 0, stageError{"could not prepare the export file", err}
	}
	key := KeyPrefix + "/" + id + ext
	if err := w.driver.Put(ctx, key, tmp, size, contentType); err != nil {
		return "", 0, 0, stageError{"could not store the export file", err}
	}
	return key, size, written, nil
}

// fail records the reason and returns err so River retries; after the last
// attempt the run is marked failed. A file already written under key is
// recorded as expired, so the cleanup job deletes it once the run fails or a
// retry replaces it.
func (w *Worker) fail(ctx context.Context, job *river.Job[RunArgs], key string, err error) error {
	reason := "export failed"
	if se, ok := errors.AsType[stageError](err); ok {
		reason = se.reason
	}
	status, finished := "queued", false
	if job.Attempt >= job.MaxAttempts {
		status, finished = "failed", true
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if _, uerr := w.pool.Exec(ctx, `UPDATE export_runs
		SET status = $2, error = $3, finished_at = CASE WHEN $4 THEN now() END,
			file_key = CASE WHEN $5 <> '' THEN $5 ELSE file_key END,
			expires_at = CASE WHEN $5 <> '' THEN now() ELSE expires_at END
		WHERE id = $1`, job.Args.RunID, status, reason, finished, key); uerr != nil {
		return fmt.Errorf("record export failure: %w (after %w)", uerr, err)
	}
	notifyExport(ctx, w.pool, job.Args.RunID.String(), status)
	return err
}

func notifyExport(ctx context.Context, pool *pgxpool.Pool, id, status string) {
	// Live UI hint; River must not retry a committed export state on a notify error.
	_ = adminevents.Publish(ctx, pool, adminevents.Event{
		Type:   adminevents.TypeJobChanged,
		Kind:   adminevents.JobExport,
		JobID:  id,
		Status: status,
	})
}
