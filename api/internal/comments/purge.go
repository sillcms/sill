package comments

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
)

// Retention is how long spam and trash stay before the daily purge deletes
// them for good, counted from when they entered that state.
const Retention = 30 * 24 * time.Hour

type PurgeArgs struct{}

func (PurgeArgs) Kind() string { return "purge_comments" }

func (PurgeArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{
		Queue: "deploy", MaxAttempts: 5,
		UniqueOpts: river.UniqueOpts{ByState: []rivertype.JobState{
			rivertype.JobStateAvailable, rivertype.JobStatePending, rivertype.JobStateRetryable,
			rivertype.JobStateRunning, rivertype.JobStateScheduled,
		}},
	}
}

// PurgeWorker deletes spam and trash older than Retention.
type PurgeWorker struct {
	river.WorkerDefaults[PurgeArgs]
	pool *pgxpool.Pool
}

func NewPurgeWorker(pool *pgxpool.Pool) *PurgeWorker {
	return &PurgeWorker{pool: pool}
}

func (w *PurgeWorker) Work(ctx context.Context, _ *river.Job[PurgeArgs]) error {
	return PurgeExpired(ctx, w.pool)
}

// PurgeExpired deletes spam and trash whose state is older than Retention,
// and the replies below them, which were hidden all that time. No visitor saw
// any of these, so no page is purged.
func PurgeExpired(ctx context.Context, pool *pgxpool.Pool) error {
	const expired = `state IN ('spam', 'trash') AND state_changed_at < now() - make_interval(secs => $1)`
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if err := LockModerationTx(ctx, tx); err != nil {
			return err
		}
		// Rows in id order, as moderation locks them; the delete has no order.
		if _, err := tx.Exec(ctx, `SELECT 1 FROM comments
			WHERE (`+expired+`) OR parent_id IN (SELECT id FROM comments WHERE `+expired+`)
			ORDER BY id FOR UPDATE`, Retention.Seconds()); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM comments WHERE `+expired, Retention.Seconds())
		return err
	})
}

func PurgePeriodicJob() *river.PeriodicJob {
	return river.NewPeriodicJob(river.PeriodicInterval(24*time.Hour), func() (river.JobArgs, *river.InsertOpts) {
		return PurgeArgs{}, nil
	}, &river.PeriodicJobOpts{RunOnStart: true})
}
