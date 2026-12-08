package auth

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
)

type CleanupArgs struct{}

func (CleanupArgs) Kind() string { return "cleanup_session_retention" }

func (CleanupArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{
		Queue: "deploy", MaxAttempts: 5,
		UniqueOpts: river.UniqueOpts{ByState: []rivertype.JobState{
			rivertype.JobStateAvailable, rivertype.JobStatePending, rivertype.JobStateRetryable,
			rivertype.JobStateRunning, rivertype.JobStateScheduled,
		}},
	}
}

type CleanupWorker struct {
	river.WorkerDefaults[CleanupArgs]
	pool      *pgxpool.Pool
	retention time.Duration
}

func NewCleanupWorker(pool *pgxpool.Pool, retention time.Duration) *CleanupWorker {
	return &CleanupWorker{pool: pool, retention: retention}
}

func (w *CleanupWorker) Work(ctx context.Context, _ *river.Job[CleanupArgs]) error {
	return pgx.BeginFunc(ctx, w.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM admin_sessions s USING session_policy p
			WHERE s.expires_at <= now()
				OR s.last_seen_at <= now() - make_interval(secs => p.idle_seconds)
				OR s.created_at + make_interval(secs => p.absolute_seconds) <= now()`); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM login_history WHERE created_at < now() - make_interval(secs => $1)`, w.retention.Seconds())
		return err
	})
}

func CleanupPeriodicJob() *river.PeriodicJob {
	return river.NewPeriodicJob(river.PeriodicInterval(24*time.Hour), func() (river.JobArgs, *river.InsertOpts) {
		return CleanupArgs{}, nil
	}, &river.PeriodicJobOpts{RunOnStart: true})
}
