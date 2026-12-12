package deploy

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
)

// A worker that dies after draining leaves its run marked running with the
// drained work; the job's next attempt takes that work back and publishes it
// under the same summary, and the abandoned run is marked failed.
func TestWorkRecoversInterruptedRun(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `DELETE FROM pending_publish_tags; DELETE FROM pending_publish_changes`); err != nil {
		t.Fatalf("clear pending work: %v", err)
	}
	tag := "menu:interrupted-" + time.Now().Format("150405.000000000")
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		return RecordPublicChangeTx(Describe(ctx, "Saved a menu"), tx, []string{tag})
	})
	if err != nil {
		t.Fatalf("record change: %v", err)
	}

	var events [][]string
	worker := NewWorker(pool, Settings{Debounce: time.Millisecond}, PublisherFunc(func(ctx context.Context, event PublishEvent) error {
		events = append(events, event.Tags)
		return nil
	}))
	job := &river.Job[StaticDeployArgs]{
		JobRow: &rivertype.JobRow{ID: time.Now().UnixNano()},
		Args:   StaticDeployArgs{Reason: "content_changed"},
	}

	// The first attempt drains and records its run, then dies before publishing.
	first, err := worker.startRun(ctx, job, false)
	if err != nil {
		t.Fatalf("start run: %v", err)
	}
	var pending int
	if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM pending_publish_tags) + (SELECT count(*) FROM pending_publish_changes)`).Scan(&pending); err != nil {
		t.Fatal(err)
	}
	if pending != 0 {
		t.Fatalf("%d pending rows after the drain, want 0", pending)
	}

	// River rescues the job and runs it again under the same id.
	if err := worker.Work(ctx, job); err != nil {
		t.Fatalf("second attempt: %v", err)
	}
	if len(events) != 1 || !slices.Contains(events[0], tag) {
		t.Fatalf("published %v, want the interrupted run's tag %q", events, tag)
	}
	abandoned, err := Get(ctx, pool, first.id)
	if err != nil {
		t.Fatal(err)
	}
	if abandoned.Status != "failed" || abandoned.FailureReason != interruptedReason || abandoned.FinishedAt == nil {
		t.Fatalf("abandoned run = %+v, want failed as interrupted", abandoned)
	}
	runs, err := List(ctx, pool, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := runs[0]; got.ID <= first.id || got.Status != "succeeded" || got.Summary != "Saved a menu" {
		t.Fatalf("recovered run = %+v, want a succeeded run named after the menu change", got)
	}
	var payloads int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM deploys WHERE id >= $1 AND payload IS NOT NULL`, first.id).Scan(&payloads); err != nil {
		t.Fatal(err)
	}
	if payloads != 0 {
		t.Fatalf("%d finished runs still hold a payload", payloads)
	}
}
