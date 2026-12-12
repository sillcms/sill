package deploy

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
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

// interruptRun records a change for tag and starts a run that never finishes,
// leaving it running with its payload for a later attempt to recover.
func interruptRun(t *testing.T, ctx context.Context, worker *Worker, job *river.Job[StaticDeployArgs], change context.Context, tag string) startedRun {
	t.Helper()
	if err := pgx.BeginFunc(ctx, worker.pool, func(tx pgx.Tx) error {
		return RecordPublicChangeTx(change, tx, []string{tag})
	}); err != nil {
		t.Fatalf("record change: %v", err)
	}
	run, err := worker.startRun(ctx, job, false)
	if err != nil {
		t.Fatalf("start run: %v", err)
	}
	return run
}

// A write that has bumped the purge generation but not yet recorded its tag
// must not deadlock with a worker recovering an interrupted run, which bumps
// the same generation while it restores tags. Both finish.
func TestRecoveryAlongsideWriteDoesNotDeadlock(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `DELETE FROM pending_publish_tags; DELETE FROM pending_publish_changes`); err != nil {
		t.Fatalf("clear pending work: %v", err)
	}
	suffix := time.Now().Format("150405.000000000")
	worker := NewWorker(pool, Settings{Debounce: time.Millisecond}, PublisherFunc(func(context.Context, PublishEvent) error { return nil }))
	job := &river.Job[StaticDeployArgs]{
		JobRow: &rivertype.JobRow{ID: time.Now().UnixNano()},
		Args:   StaticDeployArgs{Reason: "content_changed"},
	}
	interruptRun(t, ctx, worker, job, Describe(ctx, "Saved a menu"), "menu:recover-"+suffix)

	// The write's first statement: RecordTagsTx bumps the purge generation.
	write, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = write.Rollback(ctx) }()
	var writePID int
	if err := write.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&writePID); err != nil {
		t.Fatal(err)
	}
	if _, err := write.Exec(ctx, `UPDATE purge_generation_state SET generation = generation + 1 WHERE id = true`); err != nil {
		t.Fatal(err)
	}

	// The job's next attempt recovers the run while the write is open.
	done := make(chan error, 1)
	go func() { done <- worker.Work(ctx, job) }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		var blocked bool
		if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE $1 = ANY (pg_blocking_pids(pid)))`, writePID).Scan(&blocked); err != nil {
			t.Fatal(err)
		}
		if blocked {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the recovering worker never waited on the open write")
		}
		time.Sleep(10 * time.Millisecond)
	}

	// The write records its tag and change, then commits.
	if err := RecordPublicChangeTx(Describe(ctx, "Saved a page"), write, []string{"entry:recover-" + suffix}); err != nil {
		t.Fatalf("write alongside recovery: %v", err)
	}
	if err := write.Commit(ctx); err != nil {
		t.Fatalf("commit write: %v", err)
	}
	select {
	case err := <-done:
		if err != nil && !isSnooze(err) {
			t.Fatalf("recovering attempt: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("recovering attempt did not finish within the lock timeout")
	}
}

func isSnooze(err error) bool {
	var snooze *river.JobSnoozeError
	return errors.As(err, &snooze)
}

// A run's actor deleted before recovery restores as no actor instead of
// failing the foreign key, so the deploy pipeline does not wedge.
func TestRecoveryRestoresDeletedActorAsNull(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `DELETE FROM pending_publish_tags; DELETE FROM pending_publish_changes`); err != nil {
		t.Fatalf("clear pending work: %v", err)
	}
	actor := uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO users (id, email, name, role) VALUES ($1, $2, 'Gone', 'editor')`,
		actor, actor.String()+"@example.test"); err != nil {
		t.Fatalf("create user: %v", err)
	}
	worker := NewWorker(pool, Settings{Debounce: time.Millisecond}, PublisherFunc(func(context.Context, PublishEvent) error { return nil }))
	job := &river.Job[StaticDeployArgs]{
		JobRow: &rivertype.JobRow{ID: time.Now().UnixNano()},
		Args:   StaticDeployArgs{Reason: "content_changed"},
	}
	interruptRun(t, ctx, worker, job, WithActor(Describe(ctx, "Saved a menu"), actor), "menu:gone-"+time.Now().Format("150405.000000000"))
	if _, err := pool.Exec(ctx, `DELETE FROM users WHERE id = $1`, actor); err != nil {
		t.Fatalf("delete user: %v", err)
	}

	if err := worker.Work(ctx, job); err != nil && !isSnooze(err) {
		t.Fatalf("recovering attempt: %v", err)
	}
	runs, err := List(ctx, pool, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := runs[0]; got.Status != "succeeded" || got.ActorID != nil || got.Summary != "Saved a menu" {
		t.Fatalf("recovered run = %+v, want a succeeded run with no actor", got)
	}
}

// A write holding the pending-work locks past the lock timeout fails the
// worker's attempt for River to retry, instead of stalling it.
func TestStartRunGivesUpAfterLockTimeout(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	old := pendingLockTimeout
	pendingLockTimeout = "200ms"
	t.Cleanup(func() { pendingLockTimeout = old })

	write, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = write.Rollback(ctx) }()
	if err := RecordTagsTx(ctx, write, []string{"menu:slow-" + time.Now().Format("150405.000000000")}); err != nil {
		t.Fatal(err)
	}
	worker := NewWorker(pool, Settings{Debounce: time.Millisecond})
	job := &river.Job[StaticDeployArgs]{Args: StaticDeployArgs{Reason: "content_changed"}}
	start := time.Now()
	_, err = worker.startRun(ctx, job, false)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "55P03" {
		t.Fatalf("start run beside a slow write = %v, want a lock timeout", err)
	}
	if waited := time.Since(start); waited > 5*time.Second {
		t.Fatalf("waited %s for the lock", waited)
	}
}
