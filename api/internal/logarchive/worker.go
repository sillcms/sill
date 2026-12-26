package logarchive

import (
	"context"
	"time"

	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
)

type Args struct{}

func (Args) Kind() string { return "archive_log_rows" }

func (Args) InsertOpts() river.InsertOpts {
	return river.InsertOpts{
		Queue: "deploy", MaxAttempts: 5,
		UniqueOpts: river.UniqueOpts{ByState: []rivertype.JobState{
			rivertype.JobStateAvailable, rivertype.JobStatePending, rivertype.JobStateRetryable,
			rivertype.JobStateRunning, rivertype.JobStateScheduled,
		}},
	}
}

type Worker struct {
	river.WorkerDefaults[Args]
	store *Store
}

func NewWorker(store *Store) *Worker {
	return &Worker{store: store}
}

func (w *Worker) Work(ctx context.Context, _ *river.Job[Args]) error {
	return w.store.Run(ctx)
}

func PeriodicJob() *river.PeriodicJob {
	return river.NewPeriodicJob(river.PeriodicInterval(24*time.Hour), func() (river.JobArgs, *river.InsertOpts) {
		return Args{}, nil
	}, &river.PeriodicJobOpts{RunOnStart: true})
}
