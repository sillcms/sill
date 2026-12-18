package analytics

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
)

// topPagesStored is how many top pages a sync keeps; the route clamps below it.
const topPagesStored = 100

// SyncArgs is the hourly job that copies the provider's numbers into the
// stored reports.
type SyncArgs struct{}

func (SyncArgs) Kind() string { return "analytics_sync" }

func (SyncArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{
		MaxAttempts: 3,
		UniqueOpts: river.UniqueOpts{ByState: []rivertype.JobState{
			rivertype.JobStateAvailable, rivertype.JobStatePending, rivertype.JobStateRetryable,
			rivertype.JobStateRunning, rivertype.JobStateScheduled,
		}},
	}
}

// SyncPeriodicJob runs the sync every hour and once at start.
func SyncPeriodicJob() *river.PeriodicJob {
	return river.NewPeriodicJob(river.PeriodicInterval(time.Hour), func() (river.JobArgs, *river.InsertOpts) {
		return SyncArgs{}, nil
	}, &river.PeriodicJobOpts{RunOnStart: true})
}

// SyncWorker runs the sync.
type SyncWorker struct {
	river.WorkerDefaults[SyncArgs]
	store  *Store
	client *Client
}

func NewSyncWorker(store *Store, client *Client) *SyncWorker {
	return &SyncWorker{store: store, client: client}
}

// Work fetches the last 14 days and the week's top pages and replaces the
// stored copy, so a rerun gives the same rows. It makes no request when no
// site is connected or no key is set. A provider failure marks the connection
// as needing attention and ends the run without a retry: the next hourly run
// tries again.
func (w *SyncWorker) Work(ctx context.Context, _ *river.Job[SyncArgs]) error {
	if !w.client.Configured() {
		return nil
	}
	siteID, revision, err := w.store.Connection(ctx)
	if err != nil {
		return err
	}
	if siteID == "" {
		return nil
	}
	today := w.store.today()
	weekFrom := today.AddDate(0, 0, -(windowDays - 1))
	from := weekFrom.AddDate(0, 0, -windowDays)

	days, err := w.client.Daily(ctx, siteID, from, today)
	var pages []Page
	if err == nil {
		pages, err = w.client.TopPages(ctx, siteID, weekFrom, today, topPagesStored)
	}
	if err != nil {
		if !IsProviderError(err) {
			return err
		}
		pe, _ := errors.AsType[*ProviderError](err)
		slog.WarnContext(ctx, "analytics sync failed", "event", "analytics.sync_failed", "status", pe.Status)
		return w.store.MarkAttention(ctx, siteID, revision)
	}
	saved, err := w.store.Save(ctx, siteID, revision, from, days, pages)
	if err != nil {
		return err
	}
	if !saved {
		return nil
	}
	slog.InfoContext(ctx, "analytics synced", "event", "analytics.synced", "days", len(days), "pages", len(pages))
	return nil
}
