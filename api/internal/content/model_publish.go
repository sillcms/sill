package content

import (
	"context"
	"log/slog"
	"time"

	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
)

// publishModelRetry is how long a failed model publication waits before its
// next try. Snoozing does not spend one of the job's attempts, so a database
// or publisher outage cannot exhaust them.
const publishModelRetry = time.Minute

type PublishModelArgs struct{}

func (PublishModelArgs) Kind() string { return "publish_model_change" }

func (PublishModelArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{
		UniqueOpts: river.UniqueOpts{ByState: []rivertype.JobState{
			rivertype.JobStateAvailable, rivertype.JobStatePending, rivertype.JobStateRetryable,
			rivertype.JobStateRunning, rivertype.JobStateScheduled,
		}},
	}
}

// PublishModelWorker publishes the site after the content model changed. The
// check is idempotent, so every server start may queue it and concurrent
// starts absorb into one job.
type PublishModelWorker struct {
	river.WorkerDefaults[PublishModelArgs]
	store *Store
}

func NewPublishModelWorker(store *Store) *PublishModelWorker {
	return &PublishModelWorker{store: store}
}

func (w *PublishModelWorker) Work(ctx context.Context, _ *river.Job[PublishModelArgs]) error {
	if err := w.store.PublishModelChange(ctx); err != nil {
		if ctx.Err() != nil {
			return err
		}
		slog.WarnContext(ctx, "publish after a content model change", "event", "content.model_change_publish_failed", "err", err)
		return river.JobSnooze(publishModelRetry)
	}
	return nil
}
