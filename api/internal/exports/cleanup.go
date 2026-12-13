package exports

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"gocms/api/internal/storage"
)

// CleanupArgs deletes the files of expired runs; the runs stay as history.
type CleanupArgs struct{}

func (CleanupArgs) Kind() string { return "cleanup_expired_exports" }

func (CleanupArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: Queue, MaxAttempts: 5}
}

type CleanupWorker struct {
	river.WorkerDefaults[CleanupArgs]
	pool   *pgxpool.Pool
	driver storage.Driver
}

func NewCleanupWorker(pool *pgxpool.Pool, driver storage.Driver) *CleanupWorker {
	return &CleanupWorker{pool: pool, driver: driver}
}

func (w *CleanupWorker) Work(ctx context.Context, _ *river.Job[CleanupArgs]) error {
	rows, err := w.pool.Query(ctx, `SELECT id, file_key FROM export_runs
		WHERE file_key <> '' AND expires_at <= now() AND status IN ('succeeded', 'failed')
		ORDER BY expires_at LIMIT 100`)
	if err != nil {
		return err
	}
	type expired struct {
		ID  uuid.UUID
		Key string
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[expired])
	if err != nil {
		return err
	}
	var errs []error
	for _, run := range list {
		if err := w.driver.Delete(ctx, run.Key); err != nil && !errors.Is(err, storage.ErrNotFound) {
			errs = append(errs, err)
			continue
		}
		if _, err := w.pool.Exec(ctx, `UPDATE export_runs SET file_key = '' WHERE id = $1`, run.ID); err != nil {
			return err
		}
	}
	return errors.Join(errs...)
}

func CleanupPeriodicJob() *river.PeriodicJob {
	return river.NewPeriodicJob(river.PeriodicInterval(time.Hour), func() (river.JobArgs, *river.InsertOpts) {
		return CleanupArgs{}, nil
	}, &river.PeriodicJobOpts{RunOnStart: true})
}
