package audit

import (
	"context"
	"time"

	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
)

type CleanupArgs struct{}

func (CleanupArgs) Kind() string { return "cleanup_audit_log" }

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
	store     *Store
	retention time.Duration
}

// NewCleanupWorker deletes audit rows older than retention.
func NewCleanupWorker(store *Store, retention time.Duration) *CleanupWorker {
	return &CleanupWorker{store: store, retention: retention}
}

func (w *CleanupWorker) Work(ctx context.Context, _ *river.Job[CleanupArgs]) error {
	_, err := w.store.DeleteExpired(ctx, w.retention)
	return err
}

func CleanupPeriodicJob() *river.PeriodicJob {
	return river.NewPeriodicJob(river.PeriodicInterval(24*time.Hour), func() (river.JobArgs, *river.InsertOpts) {
		return CleanupArgs{}, nil
	}, &river.PeriodicJobOpts{RunOnStart: true})
}
