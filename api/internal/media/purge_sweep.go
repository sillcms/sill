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
)

// SweepDeletedArgs is the hourly job that revives discarded object deletes.
type SweepDeletedArgs struct{}

func (SweepDeletedArgs) Kind() string { return "sweep_deleted_media" }

func (SweepDeletedArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{
		Queue: "deploy", MaxAttempts: 5,
		UniqueOpts: river.UniqueOpts{ByState: []rivertype.JobState{
			rivertype.JobStateAvailable, rivertype.JobStatePending, rivertype.JobStateRetryable,
			rivertype.JobStateRunning, rivertype.JobStateScheduled,
		}},
	}
}

// deletedSweepLimit bounds one sweep; the next one takes the rest.
const deletedSweepLimit = 1000

// DeletedSweepWorker queues discarded purge_deleted_media jobs again. River
// discards one after its last attempt, but the file it should remove stays
// publicly readable until the object is gone. The sweep runs well inside the
// seven days River keeps a discarded job, and every failed attempt starts that
// time over, so no object delete is ever dropped.
type DeletedSweepWorker struct {
	river.WorkerDefaults[SweepDeletedArgs]
	pool *pgxpool.Pool
}

func NewDeletedSweepWorker(pool *pgxpool.Pool) *DeletedSweepWorker {
	return &DeletedSweepWorker{pool: pool}
}

func (w *DeletedSweepWorker) Work(ctx context.Context, _ *river.Job[SweepDeletedArgs]) error {
	client, err := river.ClientFromContextSafely[pgx.Tx](ctx)
	if err != nil {
		return err
	}
	rows, err := w.pool.Query(ctx, `SELECT id FROM river_job WHERE kind = $1 AND state = 'discarded' ORDER BY finalized_at LIMIT $2`,
		PurgeDeletedArgs{}.Kind(), deletedSweepLimit)
	if err != nil {
		return fmt.Errorf("list discarded media deletes: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return fmt.Errorf("list discarded media deletes: %w", err)
	}
	if len(ids) == 0 {
		return nil
	}
	for _, id := range ids {
		if _, err := client.JobRetry(ctx, id); err != nil && !errors.Is(err, rivertype.ErrNotFound) {
			return fmt.Errorf("retry media delete job %d: %w", id, err)
		}
	}
	slog.WarnContext(ctx, "deleted media files are still in storage; deleting them again", "event", "media.object_delete_retried", "count", len(ids))
	return nil
}

func DeletedSweepPeriodicJob() *river.PeriodicJob {
	return river.NewPeriodicJob(river.PeriodicInterval(time.Hour), func() (river.JobArgs, *river.InsertOpts) {
		return SweepDeletedArgs{}, nil
	}, &river.PeriodicJobOpts{RunOnStart: true})
}
