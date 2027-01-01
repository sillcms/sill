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
	pool                 *pgxpool.Pool
	retention            time.Duration
	passkeyRP            string
	keepLoginHistoryRows bool
}

// NewCleanupWorker deletes ended sessions and what is older than retention.
// passkeyRP is as in NewTwoFactorReminderWorker.
func NewCleanupWorker(pool *pgxpool.Pool, retention time.Duration, passkeyRP string) *CleanupWorker {
	return &CleanupWorker{pool: pool, retention: retention, passkeyRP: passkeyRP}
}

// KeepLoginHistoryForArchive leaves login history retention to the archive job.
func (w *CleanupWorker) KeepLoginHistoryForArchive() *CleanupWorker {
	w.keepLoginHistoryRows = true
	return w
}

func (w *CleanupWorker) Work(ctx context.Context, _ *river.Job[CleanupArgs]) error {
	return pgx.BeginFunc(ctx, w.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM admin_sessions s USING `+oneSessionPolicy+` WHERE `+expiredSessionWhere("$1"), w.passkeyRP); err != nil {
			return err
		}
		if err := deleteTrustedBrowsers(ctx, tx, `expires_at <= now()`); err != nil {
			return err
		}
		if !w.keepLoginHistoryRows {
			if _, err := tx.Exec(ctx, `DELETE FROM login_history WHERE created_at < now() - make_interval(secs => $1)`, w.retention.Seconds()); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `DELETE FROM sign_in_alerts WHERE last_failed_at < now() - make_interval(secs => $1)`, w.retention.Seconds()); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM network_access_attempts WHERE last_at < now() - interval '7 days'`); err != nil {
			return err
		}
		for _, sweep := range []string{
			`DELETE FROM oauth_authorization_codes WHERE expires_at <= now()`,
			`DELETE FROM oauth_authorization_states WHERE expires_at <= now()`,
			`DELETE FROM oauth_access_tokens WHERE expires_at <= now()`,
			`DELETE FROM oauth_refresh_tokens WHERE expires_at <= now()`,
			`DELETE FROM oidc_sign_in_states WHERE expires_at <= now()`,
		} {
			if _, err := tx.Exec(ctx, sweep); err != nil {
				return err
			}
		}
		return nil
	})
}

func CleanupPeriodicJob() *river.PeriodicJob {
	return river.NewPeriodicJob(river.PeriodicInterval(24*time.Hour), func() (river.JobArgs, *river.InsertOpts) {
		return CleanupArgs{}, nil
	}, &river.PeriodicJobOpts{RunOnStart: true})
}
