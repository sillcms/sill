package media

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/db"
)

// SweepDeletedArgs is the hourly job that revives discarded object deletes.
type SweepDeletedArgs struct{}

func (SweepDeletedArgs) Kind() string { return "sweep_deleted_media" }

func (SweepDeletedArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{
		Queue: PurgeQueue, MaxAttempts: 5,
		UniqueOpts: river.UniqueOpts{ByState: []rivertype.JobState{
			rivertype.JobStateAvailable, rivertype.JobStatePending, rivertype.JobStateRetryable,
			rivertype.JobStateRunning, rivertype.JobStateScheduled,
		}},
	}
}

// DiscardedJobRetention turns off River's own cleanup of discarded jobs: it
// cannot tell a delete whose file is still public from any other job. The sweep
// removes the other kinds after discardedJobMaxAge instead.
const DiscardedJobRetention time.Duration = -1

const discardedJobMaxAge = 7 * 24 * time.Hour

// deletedSweepBatch is how many jobs one transaction of a sweep revives or removes.
const deletedSweepBatch = 1000

// DeletedSweepWorker queues discarded purge_deleted_media jobs again. River
// discards one after its last attempt, but the file it should remove stays
// publicly readable until the object is gone. Discarded deletes never expire, so
// one that no sweep reaches for weeks is still revived by the next.
type DeletedSweepWorker struct {
	river.WorkerDefaults[SweepDeletedArgs]
	pool *pgxpool.Pool
}

func NewDeletedSweepWorker(pool *pgxpool.Pool) *DeletedSweepWorker {
	return &DeletedSweepWorker{pool: pool}
}

// Timeout leaves room for a large backlog. Each batch commits on its own, the
// oldest first, so a run that is cut short keeps what it did.
func (w *DeletedSweepWorker) Timeout(*river.Job[SweepDeletedArgs]) time.Duration {
	return 30 * time.Minute
}

func (w *DeletedSweepWorker) Work(ctx context.Context, _ *river.Job[SweepDeletedArgs]) error {
	client, err := river.ClientFromContextSafely[pgx.Tx](ctx)
	if err != nil {
		return err
	}
	// Jobs discarded after the start failed again during this sweep. Leaving
	// them to the next one ends the run while the storage is still down.
	started := time.Now()
	total := 0
	for {
		count, err := w.retryBatch(ctx, client, started)
		if err != nil {
			return err
		}
		if count == 0 {
			break
		}
		total += count
	}
	if total > 0 {
		slog.WarnContext(ctx, "deleted media files are still in storage; deleting them again", "event", "media.object_delete_retried", "count", total)
	}
	return w.removeOldDiscarded(ctx)
}

// removeOldDiscarded deletes the other kinds of discarded jobs past their age.
// It runs after the deletes are revived, so a backlog here never delays them.
func (w *DeletedSweepWorker) removeOldDiscarded(ctx context.Context) error {
	before := time.Now().Add(-discardedJobMaxAge)
	for {
		tag, err := w.pool.Exec(ctx, `DELETE FROM river_job WHERE id IN (
			SELECT id FROM river_job WHERE state = 'discarded' AND kind <> $1 AND finalized_at < $2
			ORDER BY finalized_at LIMIT $3 FOR UPDATE SKIP LOCKED)`, PurgeDeletedArgs{}.Kind(), before, deletedSweepBatch)
		if err != nil {
			return fmt.Errorf("remove old discarded jobs: %w", err)
		}
		if tag.RowsAffected() < deletedSweepBatch {
			return nil
		}
	}
}

// retryBatch revives up to deletedSweepBatch jobs discarded before the given
// time and returns how many it found.
func (w *DeletedSweepWorker) retryBatch(ctx context.Context, client *river.Client[pgx.Tx], before time.Time) (int, error) {
	return db.InTx(ctx, w.pool, func(tx pgx.Tx) (int, error) {
		rows, err := tx.Query(ctx, `SELECT id FROM river_job WHERE kind = $1 AND state = 'discarded' AND finalized_at < $2
			ORDER BY finalized_at LIMIT $3`, PurgeDeletedArgs{}.Kind(), before, deletedSweepBatch)
		if err != nil {
			return 0, fmt.Errorf("list discarded media deletes: %w", err)
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			return 0, fmt.Errorf("list discarded media deletes: %w", err)
		}
		for _, id := range ids {
			if _, err := client.JobRetryTx(ctx, tx, id); err != nil {
				if errors.Is(err, rivertype.ErrNotFound) {
					continue
				}
				return 0, fmt.Errorf("retry media delete job %d: %w", id, err)
			}
			if _, err := tx.Exec(ctx, `UPDATE river_job SET queue = $2 WHERE id = $1`, id, PurgeQueue); err != nil {
				return 0, fmt.Errorf("move media delete job %d to %s: %w", id, PurgeQueue, err)
			}
		}
		return len(ids), nil
	})
}

func DeletedSweepPeriodicJob() *river.PeriodicJob {
	return river.NewPeriodicJob(river.PeriodicInterval(time.Hour), func() (river.JobArgs, *river.InsertOpts) {
		return SweepDeletedArgs{}, nil
	}, &river.PeriodicJobOpts{RunOnStart: true})
}
