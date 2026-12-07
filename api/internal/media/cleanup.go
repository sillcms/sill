package media

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/storage"
)

type CleanupPendingArgs struct{}

func (CleanupPendingArgs) Kind() string { return "cleanup_pending_media" }

func (CleanupPendingArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{
		Queue: "deploy", MaxAttempts: 5,
		UniqueOpts: river.UniqueOpts{ByState: []rivertype.JobState{
			rivertype.JobStateAvailable, rivertype.JobStatePending, rivertype.JobStateRetryable,
			rivertype.JobStateRunning, rivertype.JobStateScheduled,
		}},
	}
}

type CleanupWorker struct {
	river.WorkerDefaults[CleanupPendingArgs]
	pool   *pgxpool.Pool
	driver storage.Driver
}

func NewCleanupWorker(pool *pgxpool.Pool, driver storage.Driver) *CleanupWorker {
	return &CleanupWorker{pool: pool, driver: driver}
}

func (w *CleanupWorker) Work(ctx context.Context, _ *river.Job[CleanupPendingArgs]) error {
	tx, err := w.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	rows, err := tx.Query(ctx, `SELECT id, storage_key FROM media WHERE status='pending' AND created_at < now() - interval '24 hours' ORDER BY created_at LIMIT 100 FOR UPDATE SKIP LOCKED`)
	if err != nil {
		return err
	}
	type pendingObject struct {
		id  uuid.UUID
		key string
	}
	var pending []pendingObject
	for rows.Next() {
		var row pendingObject
		if err := rows.Scan(&row.id, &row.key); err != nil {
			rows.Close()
			return err
		}
		pending = append(pending, row)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, row := range pending {
		if err := w.driver.Delete(ctx, row.key); err != nil && !errors.Is(err, storage.ErrNotFound) {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM media WHERE id=$1 AND status='pending'`, row.id); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func CleanupPeriodicJob() *river.PeriodicJob {
	return river.NewPeriodicJob(river.PeriodicInterval(time.Hour), func() (river.JobArgs, *river.InsertOpts) {
		return CleanupPendingArgs{}, nil
	}, &river.PeriodicJobOpts{RunOnStart: true})
}
