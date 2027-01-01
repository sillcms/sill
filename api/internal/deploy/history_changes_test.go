package deploy

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/auth"
	"gocms/api/internal/db"
)

func clearPendingWork(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `DELETE FROM pending_publish_tags`); err != nil {
		t.Fatalf("clear pending tags: %v", err)
	}
	if _, err := pool.Exec(context.Background(), `DELETE FROM pending_publish_changes`); err != nil {
		t.Fatalf("clear pending changes: %v", err)
	}
}

func recordPublicChange(t *testing.T, pool *pgxpool.Pool, tag string, changes ...Change) {
	t.Helper()
	err := pgx.BeginFunc(context.Background(), pool, func(tx pgx.Tx) error {
		return RecordPublicChangeTx(context.Background(), tx, []string{tag}, changes...)
	})
	if err != nil {
		t.Fatalf("record public change: %v", err)
	}
}

func beginPublicChange(t *testing.T, pool *pgxpool.Pool, tag, summary string) pgx.Tx {
	t.Helper()
	tx, err := pool.Begin(context.Background())
	if err != nil {
		t.Fatalf("begin write: %v", err)
	}
	if err := RecordPublicChangeTx(context.Background(), tx, []string{tag}, Change{Kind: KindPublish, Summary: summary}); err != nil {
		_ = tx.Rollback(context.Background())
		t.Fatalf("record write in transaction: %v", err)
	}
	return tx
}

func createEditor(t *testing.T, pool *pgxpool.Pool, name string) auth.User {
	t.Helper()
	u, err := auth.NewStore(pool).CreateUser(context.Background(), uuid.NewString()+"@example.test", name, auth.RoleEditor)
	if err != nil {
		t.Fatalf("create editor: %v", err)
	}
	return u
}

func staticJob(id int64, reason string) *river.Job[StaticDeployArgs] {
	return &river.Job[StaticDeployArgs]{
		JobRow: &rivertype.JobRow{ID: id},
		Args:   StaticDeployArgs{Reason: reason},
	}
}

func addressPurgeJob(id int64) *river.Job[StaticDeployArgs] {
	return &river.Job[StaticDeployArgs]{
		JobRow: &rivertype.JobRow{ID: id},
		Args:   StaticDeployArgs{Reason: "content_changed", AddressPurge: true},
	}
}

func settleInterruptedRuns(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	worker := NewWorker(pool, Settings{Debounce: time.Millisecond})
	if err := worker.Work(context.Background(), staticJob(time.Now().UnixNano(), "manual")); err != nil {
		t.Fatalf("settle prior interrupted runs: %v", err)
	}
}

func runBySummary(t *testing.T, pool *pgxpool.Pool, summary string) Run {
	t.Helper()
	var id int64
	if err := pool.QueryRow(context.Background(), `SELECT id FROM deploys WHERE summary = $1 ORDER BY id DESC LIMIT 1`, summary).Scan(&id); err != nil {
		t.Fatalf("find deploy run with summary %q: %v", summary, err)
	}
	run, err := GetRun(context.Background(), pool, id)
	if err != nil {
		t.Fatalf("get deploy run with summary %q: %v", summary, err)
	}
	return run
}

func TestWorkerNamesNewestChangeAndCountsEveryChange(t *testing.T) {
	pool := testPool(t)
	clearPendingWork(t, pool)
	first := createEditor(t, pool, "First Editor")
	last := createEditor(t, pool, "Last Editor")
	suffix := uuid.NewString()[:8]
	recordPublicChange(t, pool, "entry:first-"+suffix, Change{Kind: KindPublish, ActorID: &first.ID, Summary: "Published 'First " + suffix + "'"})
	recordPublicChange(t, pool, "entry:second-"+suffix, Change{Kind: KindPublish, ActorID: &first.ID, Summary: "Published 'Second " + suffix + "'"})
	newestSummary := "Published 'Third " + suffix + "'"
	recordPublicChange(t, pool, "entry:third-"+suffix, Change{Kind: KindPublish, ActorID: &last.ID, Summary: newestSummary})

	worker := NewWorker(pool, Settings{Debounce: time.Millisecond}, PublisherFunc(func(context.Context, PublishEvent) error { return nil }))
	if err := worker.Work(context.Background(), &river.Job[StaticDeployArgs]{Args: StaticDeployArgs{Reason: "content_changed"}}); err != nil {
		t.Fatalf("work: %v", err)
	}
	run := runBySummary(t, pool, newestSummary+" and 2 more changes")
	if run.Actor == nil || run.Actor.Name != "Last Editor" {
		t.Fatalf("run actor = %+v, want Last Editor", run.Actor)
	}

	clearPendingWork(t, pool)
	sameSummary := "Updated 'Same " + suffix + "'"
	recordPublicChange(t, pool, "entry:same-"+suffix, Change{Kind: KindPublish, ActorID: &first.ID, Summary: sameSummary})
	recordPublicChange(t, pool, "entry:same-"+suffix, Change{Kind: KindPublish, ActorID: &first.ID, Summary: sameSummary})
	if err := worker.Work(context.Background(), &river.Job[StaticDeployArgs]{Args: StaticDeployArgs{Reason: "content_changed"}}); err != nil {
		t.Fatalf("work repeated entry: %v", err)
	}
	runBySummary(t, pool, sameSummary+" and 1 more change")
}

func TestWorkerCountsAnUnnamedChangeWithoutAnActor(t *testing.T) {
	pool := testPool(t)
	clearPendingWork(t, pool)
	tag := "menu:" + uuid.NewString()[:8]
	recordPublicChange(t, pool, tag)

	worker := NewWorker(pool, Settings{Debounce: time.Millisecond}, PublisherFunc(func(context.Context, PublishEvent) error { return nil }))
	if err := worker.Work(context.Background(), &river.Job[StaticDeployArgs]{Args: StaticDeployArgs{Reason: "content_changed"}}); err != nil {
		t.Fatalf("work: %v", err)
	}
	run := runBySummary(t, pool, "1 change")
	if run.Actor != nil {
		t.Fatalf("unnamed run actor = %+v, want null", run.Actor)
	}
}

func TestWorkerDrainAndDeleteUserDoNotDeadlock(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	clearPendingWork(t, pool)
	actor := createEditor(t, pool, "Ed Editor")
	suffix := uuid.NewString()[:8]
	tag := "entry:delete-deadlock-" + suffix
	summary := "Published 'Delete deadlock " + suffix + "'"
	recordPublicChange(t, pool, tag, Change{Kind: KindPublish, ActorID: &actor.ID, Summary: summary})

	// A trigger blocked on a session advisory lock holds DeleteUser after it
	// locks the user row. The worker's blocked user lookup then reproduces the
	// lock inversion exactly: user first in DeleteUser, pending work first in
	// the worker.
	const advisoryKey int64 = 424424001
	if _, err := pool.Exec(ctx, `CREATE OR REPLACE FUNCTION test_block_user_delete_424() RETURNS trigger AS $$
		BEGIN
			PERFORM 1 FROM users WHERE id = OLD.id FOR UPDATE;
			PERFORM pg_advisory_xact_lock(424424001);
			RETURN OLD;
		END
		$$ LANGUAGE plpgsql`); err != nil {
		t.Fatalf("create delete block function: %v", err)
	}
	if _, err := pool.Exec(ctx, `CREATE TRIGGER "0test_block_user_delete_424" BEFORE DELETE ON users
		FOR EACH ROW EXECUTE FUNCTION test_block_user_delete_424()`); err != nil {
		t.Fatalf("create delete block trigger: %v", err)
	}
	t.Cleanup(func() {
		cleanupCtx := context.WithoutCancel(ctx)
		if _, err := pool.Exec(cleanupCtx, `DROP TRIGGER IF EXISTS "0test_block_user_delete_424" ON users`); err != nil {
			t.Errorf("drop delete block trigger: %v", err)
		}
		if _, err := pool.Exec(cleanupCtx, `DROP FUNCTION IF EXISTS test_block_user_delete_424()`); err != nil {
			t.Errorf("drop delete block function: %v", err)
		}
	})
	lockConn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire advisory lock connection: %v", err)
	}
	defer lockConn.Release()
	if _, err := lockConn.Exec(ctx, `SELECT pg_advisory_lock($1)`, advisoryKey); err != nil {
		t.Fatalf("take advisory lock: %v", err)
	}
	defer func() {
		if _, err := lockConn.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock($1)`, advisoryKey); err != nil {
			t.Errorf("release advisory lock: %v", err)
		}
	}()

	deleteErr := make(chan error, 1)
	go func() {
		_, err := auth.NewStore(pool).DeleteUser(ctx, actor.ID)
		deleteErr <- err
	}()
	waitForQueryLock(t, pool, "DELETE FROM users WHERE id")

	worker := NewWorker(pool, Settings{Debounce: time.Millisecond}, PublisherFunc(func(context.Context, PublishEvent) error { return nil }))
	worker.drainHook = func(ctx context.Context, tx pgx.Tx) error {
		var id uuid.UUID
		err := tx.QueryRow(ctx, `SELECT id FROM users WHERE id = $1 FOR KEY SHARE`, actor.ID).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	}
	workErr := make(chan error, 1)
	go func() {
		workErr <- worker.Work(ctx, &river.Job[StaticDeployArgs]{Args: StaticDeployArgs{Reason: "content_changed"}})
	}()
	waitForQueryLock(t, pool, "FOR KEY SHARE")
	if _, err := lockConn.Exec(ctx, `SELECT pg_advisory_unlock($1)`, advisoryKey); err != nil {
		t.Fatalf("release blocking advisory lock: %v", err)
	}

	var deleteResult, workResult error
	select {
	case deleteResult = <-deleteErr:
	case <-time.After(3 * time.Second):
		t.Fatal("DeleteUser did not finish")
	}
	select {
	case workResult = <-workErr:
	case <-time.After(3 * time.Second):
		t.Fatal("worker did not finish")
	}
	for name, err := range map[string]error{"DeleteUser": deleteResult, "worker": workResult} {
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if state := db.SQLState(err); state == "40P01" {
			t.Fatalf("%s deadlocked: %v", name, err)
		}
	}
	run := runBySummary(t, pool, summary)
	if run.Actor != nil {
		t.Fatalf("deleted actor run actor = %+v, want null", run.Actor)
	}

	nextSummary := "Published 'After delete " + suffix + "'"
	recordPublicChange(t, pool, "entry:after-delete-"+suffix, Change{Kind: KindPublish, Summary: nextSummary})
	worker = NewWorker(pool, Settings{Debounce: time.Millisecond}, PublisherFunc(func(context.Context, PublishEvent) error { return nil }))
	if err := worker.Work(ctx, &river.Job[StaticDeployArgs]{Args: StaticDeployArgs{Reason: "content_changed"}}); err != nil {
		t.Fatalf("publish after user delete: %v", err)
	}
}

func waitForQueryLock(t *testing.T, pool *pgxpool.Pool, queryPart string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		var waiting bool
		if err := pool.QueryRow(context.Background(), `SELECT EXISTS (
			SELECT 1 FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock' AND query LIKE '%' || $1 || '%')`, queryPart).Scan(&waiting); err != nil {
			t.Fatalf("watch for locked query: %v", err)
		}
		if waiting {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no query containing %q was waiting for a lock", queryPart)
}

func TestRecoveryDoesNotDeadlockAConcurrentWrite(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	clearPendingWork(t, pool)
	suffix := uuid.NewString()[:8]
	tag := "entry:recovery-write-" + suffix
	recordPublicChange(t, pool, tag, Change{Kind: KindPublish, Summary: "Published 'Recovery " + suffix + "'"})
	jobID := time.Now().UnixNano()
	worker := NewWorker(pool, Settings{Debounce: time.Millisecond})
	if _, err := worker.startRun(ctx, staticJob(jobID, "content_changed"), false); err != nil {
		t.Fatalf("start interrupted run: %v", err)
	}
	// The open write has already bumped the purge generation, so recovery
	// waits behind it instead of passing before it.
	recordPublicChange(t, pool, tag, Change{Kind: KindPublish, Summary: "Updated 'Recovery " + suffix + "'"})
	writer := beginPublicChange(t, pool, tag, "Updated again '"+suffix+"'")
	defer func() { _ = writer.Rollback(context.Background()) }()

	recoveryErr := make(chan error, 1)
	go func() {
		run, err := worker.startRun(ctx, staticJob(jobID, "content_changed"), false)
		if err == nil {
			err = worker.finishRun(ctx, run, nil, &runReport{})
		}
		recoveryErr <- err
	}()
	waitForQueryLock(t, pool, "SELECT 1 FROM purge_generation_state")
	if err := writer.Commit(ctx); err != nil {
		t.Fatalf("commit concurrent write: %v", err)
	}
	select {
	case err := <-recoveryErr:
		if err != nil {
			t.Fatalf("recover with concurrent write: %v", err)
		}
		if state := db.SQLState(err); state == "40P01" {
			t.Fatalf("recovery deadlocked: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("recovery did not finish after the concurrent write committed")
	}
}

func TestFailedRunRestoreDoesNotDeadlockAConcurrentWrite(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	clearPendingWork(t, pool)
	suffix := uuid.NewString()[:8]
	tag := "entry:restore-write-" + suffix
	recordPublicChange(t, pool, tag, Change{Kind: KindPublish, Summary: "Published 'Restore " + suffix + "'"})
	worker := NewWorker(pool, Settings{Debounce: time.Millisecond})
	run, err := worker.startRun(ctx, staticJob(time.Now().UnixNano(), "content_changed"), false)
	if err != nil {
		t.Fatalf("start run: %v", err)
	}
	recordPublicChange(t, pool, tag, Change{Kind: KindPublish, Summary: "Updated 'Restore " + suffix + "'"})
	writer := beginPublicChange(t, pool, tag, "Updated again '"+suffix+"'")
	defer func() { _ = writer.Rollback(context.Background()) }()

	restoreErr := make(chan error, 1)
	go func() {
		restoreErr <- worker.finishRun(ctx, run, errors.New("publish failed"), &runReport{})
	}()
	waitForQueryLock(t, pool, "SELECT 1 FROM purge_generation_state")
	if err := writer.Commit(ctx); err != nil {
		t.Fatalf("commit concurrent write: %v", err)
	}
	select {
	case err := <-restoreErr:
		if err != nil {
			t.Fatalf("restore with concurrent write: %v", err)
		}
		if state := db.SQLState(err); state == "40P01" {
			t.Fatalf("restore deadlocked: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("restore did not finish after the concurrent write committed")
	}
	var status string
	if err := pool.QueryRow(ctx, `SELECT status FROM deploys WHERE id = $1`, run.id).Scan(&status); err != nil {
		t.Fatalf("read restored run: %v", err)
	}
	if status != "failed" {
		t.Fatalf("restored run status = %q, want failed", status)
	}
}

func TestWorkerRecoversInterruptedRunWithOriginalSummary(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	clearPendingWork(t, pool)
	actor := createEditor(t, pool, "Recovery Editor")
	suffix := uuid.NewString()[:8]
	tag := "entry:crash-recovery-" + suffix
	summary := "Published 'Crash recovery " + suffix + "'"
	recordPublicChange(t, pool, tag, Change{Kind: KindPublish, ActorID: &actor.ID, Summary: summary})
	jobID := time.Now().UnixNano()
	first := NewWorker(pool, Settings{Debounce: time.Millisecond})
	if _, err := first.startRun(ctx, staticJob(jobID, "content_changed"), false); err != nil {
		t.Fatalf("start abandoned run: %v", err)
	}

	var events []PublishEvent
	second := NewWorker(pool, Settings{Debounce: time.Millisecond}, PublisherFunc(func(_ context.Context, event PublishEvent) error {
		events = append(events, event)
		return nil
	}))
	if err := second.Work(ctx, staticJob(jobID, "content_changed")); err != nil {
		t.Fatalf("recover abandoned run: %v", err)
	}
	if len(events) != 1 || !slices.Contains(events[0].Tags, tag) {
		t.Fatalf("recovery publish events = %+v, want one event with %q", events, tag)
	}
	rows, err := pool.Query(ctx, `SELECT status, summary, failure_reason FROM deploys WHERE job_id = $1 ORDER BY id`, jobID)
	if err != nil {
		t.Fatalf("read recovery runs: %v", err)
	}
	defer rows.Close()
	var outcomes []struct {
		status, summary, reason string
	}
	for rows.Next() {
		var outcome struct {
			status, summary, reason string
		}
		if err := rows.Scan(&outcome.status, &outcome.summary, &outcome.reason); err != nil {
			t.Fatalf("scan recovery run: %v", err)
		}
		outcomes = append(outcomes, outcome)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read recovery runs: %v", err)
	}
	if len(outcomes) != 2 || outcomes[0].status != "failed" || outcomes[0].summary != summary ||
		outcomes[0].reason != interruptedReason || outcomes[1].status != "succeeded" || outcomes[1].summary != summary {
		t.Fatalf("recovery outcomes = %+v, want the abandoned row failed and the retry succeeded with %q", outcomes, summary)
	}
}

func TestRecoveryHandsBatchToRetryAndClearsFailedPayload(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	clearPendingWork(t, pool)
	actor := createEditor(t, pool, "Payload Editor")
	entry := uuid.NewString()
	tag := "entry:" + entry
	summary := "Published 'Payload clear'"
	recordPublicChange(t, pool, tag, Change{Kind: KindPublish, ActorID: &actor.ID, Summary: summary})
	jobID := time.Now().UnixNano()
	w := NewWorker(pool, Settings{Debounce: time.Millisecond})
	abandoned, err := w.startRun(ctx, staticJob(jobID, "content_changed"), false)
	if err != nil {
		t.Fatalf("start abandoned run: %v", err)
	}
	retry, err := w.startRun(ctx, staticJob(jobID, "content_changed"), false)
	if err != nil {
		t.Fatalf("start retry: %v", err)
	}
	if !slices.ContainsFunc(retry.tags, func(p payloadTag) bool { return p.Tag == tag }) ||
		len(retry.changes) != 1 || retry.changes[0].Summary != summary {
		t.Fatalf("retry tags = %+v, changes = %+v, want the abandoned batch", retry.tags, retry.changes)
	}
	var failedPayload string
	var retryPayloadSet bool
	if err := pool.QueryRow(ctx, `SELECT
		(SELECT payload::text FROM deploys WHERE id = $1 AND status = 'failed'),
		(SELECT payload IS NOT NULL FROM deploys WHERE id = $2 AND status = 'running')`,
		abandoned.id, retry.id).Scan(&failedPayload, &retryPayloadSet); err != nil {
		t.Fatalf("read payloads: %v", err)
	}
	if want := `{"entry_ids": ["` + entry + `"]}`; failedPayload != want || !retryPayloadSet {
		t.Fatalf("failed row payload = %s, retry payload set = %v, want only the entry id %s and true", failedPayload, retryPayloadSet, want)
	}

	if err := w.finishRun(ctx, retry, nil, &runReport{}); err != nil {
		t.Fatalf("finish retry: %v", err)
	}
	var finished string
	if err := pool.QueryRow(ctx, `SELECT payload::text FROM deploys WHERE id = $1`, retry.id).Scan(&finished); err != nil {
		t.Fatalf("read finished payload: %v", err)
	}
	if finished != failedPayload {
		t.Fatalf("finished row payload = %s, want only the entry id", finished)
	}
}

func TestRecoveryCreditsAbandonedRowWhoseActorWasNeverRecorded(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	clearPendingWork(t, pool)
	actor := createEditor(t, pool, "Uncredited Editor")
	tag := "entry:uncredited-" + uuid.NewString()[:8]
	recordPublicChange(t, pool, tag, Change{Kind: KindPublish, ActorID: &actor.ID, Summary: "Published 'Uncredited'"})
	jobID := time.Now().UnixNano()
	w := NewWorker(pool, Settings{Debounce: time.Millisecond})
	abandoned, err := w.startRun(ctx, staticJob(jobID, "content_changed"), false)
	if err != nil {
		t.Fatalf("start abandoned run: %v", err)
	}
	// The worker stopped before creditRunActor ran.
	if _, err := pool.Exec(ctx, `UPDATE deploys SET actor_id = NULL WHERE id = $1`, abandoned.id); err != nil {
		t.Fatalf("clear actor: %v", err)
	}
	retry, err := w.startRun(ctx, staticJob(jobID, "content_changed"), false)
	if err != nil {
		t.Fatalf("start retry: %v", err)
	}
	var failedActor, retryActor *uuid.UUID
	var failedPayloadNull bool
	if err := pool.QueryRow(ctx, `SELECT
		(SELECT actor_id FROM deploys WHERE id = $1), (SELECT actor_id FROM deploys WHERE id = $2),
		(SELECT payload IS NULL FROM deploys WHERE id = $1)`,
		abandoned.id, retry.id).Scan(&failedActor, &retryActor, &failedPayloadNull); err != nil {
		t.Fatalf("read actors: %v", err)
	}
	if failedActor == nil || *failedActor != actor.ID || retryActor == nil || *retryActor != actor.ID || !failedPayloadNull {
		t.Fatalf("failed actor = %v, retry actor = %v, failed payload null = %v, want both %v and true",
			failedActor, retryActor, failedPayloadNull, actor.ID)
	}
}

func TestWorkerRecoversManualRepublishAsFullPublish(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	clearPendingWork(t, pool)
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		return RecordChangeTx(ctx, tx, Change{Kind: KindRepublish, Summary: "Republished the site"})
	}); err != nil {
		t.Fatalf("record manual republish: %v", err)
	}
	firstJob := staticJob(time.Now().UnixNano(), "manual")
	first := NewWorker(pool, Settings{Debounce: time.Millisecond})
	if _, err := first.startRun(ctx, firstJob, false); err != nil {
		t.Fatalf("start abandoned manual republish: %v", err)
	}
	recordPublicChange(t, pool, PathTag("/recovered-manual"), Change{Kind: KindPublish})

	var calls atomic.Int32
	second := NewWorker(pool, Settings{Debounce: time.Millisecond}, fullPublishCounter(&calls))
	if err := second.Work(ctx, addressPurgeJob(firstJob.ID+1)); err != nil {
		t.Fatalf("recover manual republish from an address purge: %v", err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("full publish seen %d times for a recovered manual republish, want 1", got)
	}
}

func TestWorkerRecoversFullRunOfPathTagsAsFullPublish(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	clearPendingWork(t, pool)
	seedTags(t, pool, PathTag("/full-recovery"))
	firstJob := staticJob(time.Now().UnixNano(), "manual")
	first := NewWorker(pool, Settings{Debounce: time.Millisecond})
	if _, err := first.startRun(ctx, firstJob, false); err != nil {
		t.Fatalf("start abandoned full publish: %v", err)
	}

	var calls atomic.Int32
	second := NewWorker(pool, Settings{Debounce: time.Millisecond}, fullPublishCounter(&calls))
	if err := second.Work(ctx, addressPurgeJob(firstJob.ID+1)); err != nil {
		t.Fatalf("recover full publish from an address purge: %v", err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("full publish seen %d times for a recovered full publish, want 1", got)
	}
}

func TestWorkerTreatsUnclassifiedRecoveredPayloadAsFullPublish(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	clearPendingWork(t, pool)
	recordPublicChange(t, pool, PathTag("/legacy-recovery"), Change{Kind: KindPublish})
	firstJob := addressPurgeJob(time.Now().UnixNano())
	first := NewWorker(pool, Settings{Debounce: time.Millisecond})
	run, err := first.startRun(ctx, firstJob, false)
	if err != nil {
		t.Fatalf("start abandoned unclassified payload: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE deploys SET payload = payload - 'address_purge' WHERE id = $1`, run.id); err != nil {
		t.Fatalf("remove payload classification: %v", err)
	}

	var calls atomic.Int32
	second := NewWorker(pool, Settings{Debounce: time.Millisecond}, fullPublishCounter(&calls))
	if err := second.Work(ctx, addressPurgeJob(firstJob.ID+1)); err != nil {
		t.Fatalf("recover unclassified payload: %v", err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("full publish seen %d times for an unclassified recovered payload, want 1", got)
	}
}

func TestWorkerRestoredManualRepublishStaysFullPublish(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	clearPendingWork(t, pool)
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		return RecordChangeTx(ctx, tx, Change{Kind: KindRepublish, Summary: "Republished the site"})
	}); err != nil {
		t.Fatalf("record manual republish: %v", err)
	}
	firstJob := staticJob(time.Now().UnixNano(), "manual")
	first := NewWorker(pool, Settings{Debounce: time.Millisecond})
	run, err := first.startRun(ctx, firstJob, false)
	if err != nil {
		t.Fatalf("start manual republish: %v", err)
	}
	if err := first.finishRun(ctx, run, errors.New("publish failed"), &runReport{}); err != nil {
		t.Fatalf("restore failed manual republish: %v", err)
	}
	recordPublicChange(t, pool, PathTag("/restored-manual"), Change{Kind: KindPublish})

	var calls atomic.Int32
	second := NewWorker(pool, Settings{Debounce: time.Millisecond}, fullPublishCounter(&calls))
	if err := second.Work(ctx, addressPurgeJob(firstJob.ID+1)); err != nil {
		t.Fatalf("drain restored manual republish from an address purge: %v", err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("full publish seen %d times for a restored manual republish, want 1", got)
	}
}

func TestWorkerAddressPurgeStaysCheap(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	clearPendingWork(t, pool)
	settleInterruptedRuns(t, pool)
	recordPublicChange(t, pool, PathTag("/cheap-purge"), Change{Kind: KindPublish})

	var calls atomic.Int32
	worker := NewWorker(pool, Settings{Debounce: time.Millisecond}, fullPublishCounter(&calls))
	if err := worker.Work(ctx, addressPurgeJob(time.Now().UnixNano())); err != nil {
		t.Fatalf("address purge: %v", err)
	}
	if got := calls.Load(); got != 0 {
		t.Fatalf("full publish seen %d times for a genuine address purge, want 0", got)
	}
}

func TestRecoveredFullRunKeepsStaticBuild(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	clearPendingWork(t, pool)
	seedTags(t, pool, PathTag("/static-recovery"))
	firstJob := staticJob(time.Now().UnixNano(), "manual")
	worker := NewWorker(pool, Settings{Debounce: time.Millisecond}, &StaticPublisher{})
	if _, err := worker.startRun(ctx, firstJob, true); err != nil {
		t.Fatalf("start abandoned static publish: %v", err)
	}
	run, err := worker.startRun(ctx, addressPurgeJob(firstJob.ID+1), true)
	if err != nil {
		t.Fatalf("recover static publish: %v", err)
	}
	var buildsStatic bool
	if err := pool.QueryRow(ctx, `SELECT static_build FROM deploys WHERE id = $1`, run.id).Scan(&buildsStatic); err != nil {
		t.Fatalf("read recovered static build: %v", err)
	}
	if err := worker.finishRun(ctx, run, nil, &runReport{}); err != nil {
		t.Fatalf("finish recovered static run: %v", err)
	}
	if !buildsStatic {
		t.Fatal("recovered full publish is recorded as not building the static site")
	}
}

func TestRetriedAddressPurgeStaysCheap(t *testing.T) {
	for _, tc := range []struct {
		name    string
		restore bool
	}{
		{name: "recovered"},
		{name: "restored", restore: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool := testPool(t)
			ctx := context.Background()
			clearPendingWork(t, pool)
			settleInterruptedRuns(t, pool)
			recordPublicChange(t, pool, PathTag("/cheap-retry"), Change{Kind: KindPublish})
			firstJob := addressPurgeJob(time.Now().UnixNano())
			worker := NewWorker(pool, Settings{Debounce: time.Millisecond})
			run, err := worker.startRun(ctx, firstJob, false)
			if err != nil {
				t.Fatalf("start address purge: %v", err)
			}
			if tc.restore {
				if err := worker.finishRun(ctx, run, errors.New("publish failed"), &runReport{}); err != nil {
					t.Fatalf("restore address purge: %v", err)
				}
			}

			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1) }))
			defer server.Close()
			worker = NewWorker(pool, Settings{Debounce: time.Millisecond}, fullPublishCounter(&calls))
			if err := worker.Work(ctx, addressPurgeJob(firstJob.ID+1)); err != nil {
				t.Fatalf("retry address purge: %v", err)
			}
			if got := calls.Load(); got != 0 {
				t.Fatalf("full publish seen %d times for a retried address purge, want 0", got)
			}
		})
	}
}

func TestDeletedActorRestoresAsNullAndLeavesRunning(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	clearPendingWork(t, pool)
	actor := createEditor(t, pool, "Deleted Editor")
	suffix := uuid.NewString()[:8]
	summary := "Published 'Deleted actor " + suffix + "'"
	recordPublicChange(t, pool, "entry:deleted-actor-"+suffix, Change{Kind: KindPublish, ActorID: &actor.ID, Summary: summary})
	worker := NewWorker(pool, Settings{Debounce: time.Millisecond})
	run, err := worker.startRun(ctx, staticJob(time.Now().UnixNano(), "content_changed"), false)
	if err != nil {
		t.Fatalf("start run: %v", err)
	}
	if _, err := auth.NewStore(pool).DeleteUser(ctx, actor.ID); err != nil {
		t.Fatalf("delete actor: %v", err)
	}
	if err := worker.finishRun(ctx, run, errors.New("publish failed"), &runReport{}); err != nil {
		t.Fatalf("restore failed run: %v", err)
	}
	var status string
	if err := pool.QueryRow(ctx, `SELECT status FROM deploys WHERE id = $1`, run.id).Scan(&status); err != nil {
		t.Fatalf("read run: %v", err)
	}
	if status == "running" {
		t.Fatal("failed run stayed running")
	}
	var restoredActor *uuid.UUID
	var restored bool
	if err := pool.QueryRow(ctx, `SELECT actor_id, true FROM pending_publish_changes WHERE summary = $1`, summary).Scan(&restoredActor, &restored); err != nil {
		t.Fatalf("read restored change: %v", err)
	}
	if !restored || restoredActor != nil {
		t.Fatalf("restored actor = %v (present %v), want NULL", restoredActor, restored)
	}
	if listed := runBySummary(t, pool, summary); listed.Actor != nil {
		t.Fatalf("listed deleted actor = %+v, want null", listed.Actor)
	}
}

func TestWorkerPendingLockWaitIsBoundedAndRetriable(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	clearPendingWork(t, pool)
	oldTimeout := pendingLockTimeout
	pendingLockTimeout = 100 * time.Millisecond
	defer func() { pendingLockTimeout = oldTimeout }()
	tag := "entry:locked-" + uuid.NewString()[:8]
	recordPublicChange(t, pool, tag, Change{Kind: KindPublish, Summary: "Published 'Locked'"})
	holder := beginPublicChange(t, pool, tag, "Updated 'Locked'")
	defer func() { _ = holder.Rollback(context.Background()) }()

	worker := NewWorker(pool, Settings{Debounce: time.Millisecond}, PublisherFunc(func(context.Context, PublishEvent) error { return nil }))
	err := worker.Work(ctx, &river.Job[StaticDeployArgs]{Args: StaticDeployArgs{Reason: "content_changed"}})
	if state := db.SQLState(err); state != "55P03" {
		t.Fatalf("locked worker SQLSTATE = %q (err %v), want 55P03", state, err)
	}
	if err := holder.Commit(ctx); err != nil {
		t.Fatalf("commit lock holder: %v", err)
	}
	if err := worker.Work(ctx, &river.Job[StaticDeployArgs]{Args: StaticDeployArgs{Reason: "content_changed"}}); err != nil {
		t.Fatalf("retry after the lock was released: %v", err)
	}
}

// fullPublishCounter counts the events a deploy hook would act on: the hook
// store skips an address purge, which names paths only.
func fullPublishCounter(calls *atomic.Int32) Publisher {
	return PublisherFunc(func(_ context.Context, event PublishEvent) error {
		if !event.PathsOnly() {
			calls.Add(1)
		}
		return nil
	})
}

func TestRecoveredRetryRowKeepsItsCallerWhenWorkerStopsAfterRowCreated(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	clearPendingWork(t, pool)
	actor := createEditor(t, pool, "Retry Caller")
	summary := "Retried run " + uuid.NewString()[:8]
	jobID := time.Now().UnixNano()
	retryJob := func() *river.Job[StaticDeployArgs] {
		job := staticJob(jobID, "manual")
		job.Args.Retry = &RetryRun{ID: uuid.New(), Kind: KindRepublish, ActorID: &actor.ID, Summary: summary}
		return job
	}
	first := NewWorker(pool, Settings{Debounce: time.Millisecond})
	first.retryStartedHook = func(context.Context, int64) error { return errors.New("worker stopped") }
	if _, err := first.startRun(ctx, retryJob(), true); err == nil {
		t.Fatal("startRun succeeded, want the simulated stop")
	}
	second := NewWorker(pool, Settings{Debounce: time.Millisecond})
	if _, err := second.startRun(ctx, retryJob(), true); err != nil {
		t.Fatalf("start the retried attempt: %v", err)
	}
	var status string
	var callerID *uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT status, actor_id FROM deploys WHERE job_id = $1 ORDER BY id LIMIT 1`, jobID).Scan(&status, &callerID); err != nil {
		t.Fatalf("read the interrupted row: %v", err)
	}
	if status != "failed" || callerID == nil || *callerID != actor.ID {
		t.Fatalf("interrupted row status = %q, caller = %v, want failed and %v", status, callerID, actor.ID)
	}
}

func TestEntryIDSurvivesAFailedRun(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	clearPendingWork(t, pool)
	entry := uuid.New()
	recordPublicChange(t, pool, "entry:"+entry.String(), Change{Kind: KindPublish, Summary: "Published 'Entry id'", EntryID: &entry})
	worker := NewWorker(pool, Settings{Debounce: time.Millisecond})
	run, err := worker.startRun(ctx, staticJob(time.Now().UnixNano(), "content_changed"), false)
	if err != nil {
		t.Fatalf("start run: %v", err)
	}
	if err := worker.finishRun(ctx, run, errors.New("publish failed"), &runReport{}); err != nil {
		t.Fatalf("restore failed run: %v", err)
	}
	var restored *uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT entry_id FROM pending_publish_changes WHERE summary = 'Published ''Entry id'''`).Scan(&restored); err != nil {
		t.Fatalf("read restored entry id: %v", err)
	}
	if restored == nil || *restored != entry {
		t.Fatalf("restored entry id = %v, want %s", restored, entry)
	}
}

func finishChangeRun(t *testing.T, pool *pgxpool.Pool, worker *Worker, tag string, change Change, publishErr error, report *runReport) int64 {
	t.Helper()
	ctx := context.Background()
	recordPublicChange(t, pool, tag, change)
	run, err := worker.startRun(ctx, staticJob(time.Now().UnixNano(), "content_changed"), false)
	if err != nil {
		t.Fatalf("start run: %v", err)
	}
	if err := worker.finishRun(ctx, run, publishErr, report); err != nil {
		t.Fatalf("finish run: %v", err)
	}
	return run.id
}

func finishedPayload(t *testing.T, pool *pgxpool.Pool, id int64) map[string]any {
	t.Helper()
	var raw []byte
	if err := pool.QueryRow(context.Background(), `SELECT payload FROM deploys WHERE id = $1`, id).Scan(&raw); err != nil {
		t.Fatalf("read finished payload: %v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("decode finished payload: %v", err)
	}
	return payload
}

func TestSuccessfulUploadClearsHeldChangesOfEarlierRuns(t *testing.T) {
	pool := testPool(t)
	clearPendingWork(t, pool)
	entry := uuid.New()
	actor := createEditor(t, pool, "Holder")
	worker := NewWorker(pool, Settings{Debounce: time.Millisecond})
	finish := func(summary string, uploadSkipped bool) int64 {
		t.Helper()
		return finishChangeRun(t, pool, worker, "entry:"+entry.String(), Change{Kind: KindPublish, ActorID: &actor.ID, Summary: summary, EntryID: &entry}, nil, &runReport{uploadSkipped: uploadSkipped})
	}
	first := finish("Published 'First held'", true)
	second := finish("Published 'Second held'", true)
	upload := finish("Published 'Uploaded'", false)

	for _, id := range []int64{first, second} {
		payload := finishedPayload(t, pool, id)
		if _, ok := payload["held"]; ok {
			t.Fatalf("cleared payload = %#v, want no held key", payload)
		}
		if payload["changes_count"] != float64(1) || payload["upload_skipped"] != true {
			t.Fatalf("cleared payload = %#v, want its count and upload_skipped", payload)
		}
		if ids, _ := payload["entry_ids"].([]any); len(ids) != 1 || ids[0] != entry.String() {
			t.Fatalf("cleared payload = %#v, want its entry id", payload)
		}
	}
	if payload := finishedPayload(t, pool, upload); payload["held"] != nil {
		t.Fatalf("upload payload = %#v, want no held key", payload)
	}
}

func TestUploadDoesNotWaitForALockedEarlierRun(t *testing.T) {
	pool := testPool(t)
	clearPendingWork(t, pool)
	ctx := t.Context()
	actor := createEditor(t, pool, "Holder")
	worker := NewWorker(pool, Settings{Debounce: time.Millisecond})
	finish := func(summary string, uploadSkipped bool) int64 {
		t.Helper()
		return finishChangeRun(t, pool, worker, "site", Change{Kind: KindPublish, ActorID: &actor.ID, Summary: summary}, nil, &runReport{uploadSkipped: uploadSkipped})
	}
	holds := func(id int64) bool {
		t.Helper()
		_, ok := finishedPayload(t, pool, id)["held"]
		return ok
	}
	locked := finish("Published 'Locked'", true)
	free := finish("Published 'Free'", true)

	// Deleting a user locks their earlier runs before the one that is finishing.
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if _, err := tx.Exec(ctx, `SELECT 1 FROM deploys WHERE id = $1 FOR UPDATE`, locked); err != nil {
		t.Fatalf("lock the earlier run: %v", err)
	}
	finish("Published 'Uploaded'", false)
	if !holds(locked) || holds(free) {
		t.Fatalf("held: locked run %v, free run %v; want only the locked run to keep it", holds(locked), holds(free))
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatalf("unlock the earlier run: %v", err)
	}
	finish("Published 'Next upload'", false)
	if holds(locked) {
		t.Fatal("the next upload left the held changes of the run that was locked")
	}
}

func TestFailedUploadClearsNoHeldChanges(t *testing.T) {
	pool := testPool(t)
	clearPendingWork(t, pool)
	entry := uuid.New()
	actor := createEditor(t, pool, "Holder")
	worker := NewWorker(pool, Settings{Debounce: time.Millisecond})
	change := func(summary string) Change {
		return Change{Kind: KindPublish, ActorID: &actor.ID, Summary: summary, EntryID: &entry}
	}
	skipped := finishChangeRun(t, pool, worker, "entry:"+entry.String(), change("Published 'Still held'"), nil, &runReport{uploadSkipped: true})
	finishChangeRun(t, pool, worker, "entry:"+entry.String(), change("Published 'Failed upload'"), errors.New("upload failed"), &runReport{})

	payload := finishedPayload(t, pool, skipped)
	held, _ := payload["held"].([]any)
	if len(held) != 1 || payload["changes_count"] != float64(1) {
		t.Fatalf("payload after failed upload = %#v, want its held change and count", payload)
	}
}

func TestSkippedUploadClearsNoHeldChanges(t *testing.T) {
	pool := testPool(t)
	clearPendingWork(t, pool)
	entry := uuid.New()
	actor := createEditor(t, pool, "Holder")
	worker := NewWorker(pool, Settings{Debounce: time.Millisecond})
	change := func(summary string) Change {
		return Change{Kind: KindPublish, ActorID: &actor.ID, Summary: summary, EntryID: &entry}
	}
	first := finishChangeRun(t, pool, worker, "entry:"+entry.String(), change("Published 'First held'"), nil, &runReport{uploadSkipped: true})
	finishChangeRun(t, pool, worker, "entry:"+entry.String(), change("Published 'Second held'"), nil, &runReport{uploadSkipped: true})

	payload := finishedPayload(t, pool, first)
	held, _ := payload["held"].([]any)
	if len(held) != 1 || payload["changes_count"] != float64(1) {
		t.Fatalf("payload after another skipped upload = %#v, want its held change and count", payload)
	}
}

func TestRunOfAnotherKindClearsNoHeldChanges(t *testing.T) {
	pool := testPool(t)
	clearPendingWork(t, pool)
	entry := uuid.New()
	actor := createEditor(t, pool, "Holder")
	worker := NewWorker(pool, Settings{Debounce: time.Millisecond})
	skipped := finishChangeRun(t, pool, worker, "entry:"+entry.String(), Change{Kind: KindPublish, ActorID: &actor.ID, Summary: "Published 'Still held'", EntryID: &entry}, nil, &runReport{uploadSkipped: true})
	purge := finishChangeRun(t, pool, worker, "site", Change{Kind: KindRepurge}, nil, &runReport{})
	var kind string
	if err := pool.QueryRow(context.Background(), `SELECT kind FROM deploys WHERE id = $1`, purge).Scan(&kind); err != nil {
		t.Fatalf("read purge kind: %v", err)
	}
	if kind != KindCachePurge {
		t.Fatalf("purge kind = %q, want %q", kind, KindCachePurge)
	}

	payload := finishedPayload(t, pool, skipped)
	held, _ := payload["held"].([]any)
	if len(held) != 1 || payload["changes_count"] != float64(1) {
		t.Fatalf("payload after a cache purge = %#v, want its held change and count", payload)
	}
}

func TestSkippedUploadKeepsItsUpdates(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	clearPendingWork(t, pool)
	entry := uuid.New()
	actor := createEditor(t, pool, "Holder")
	for _, change := range []Change{
		{Kind: KindPublish, ActorID: &actor.ID, Summary: "Published 'Held'", EntryID: &entry},
		{Kind: KindRepublish, Summary: "Republished the site"},
		{Kind: KindTagsOnly},
		{Kind: KindRepurge},
	} {
		recordPublicChange(t, pool, "entry:"+entry.String(), change)
	}
	worker := NewWorker(pool, Settings{Debounce: time.Millisecond})
	run, err := worker.startRun(ctx, staticJob(time.Now().UnixNano(), "content_changed"), false)
	if err != nil {
		t.Fatalf("start run: %v", err)
	}
	if err := worker.finishRun(ctx, run, nil, &runReport{uploadSkipped: true}); err != nil {
		t.Fatalf("finish skipped upload: %v", err)
	}
	var raw []byte
	if err := pool.QueryRow(ctx, `SELECT payload FROM deploys WHERE id = $1`, run.id).Scan(&raw); err != nil {
		t.Fatalf("read finished payload: %v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("decode finished payload: %v", err)
	}
	held, _ := payload["held"].([]any)
	if len(held) != 1 {
		t.Fatalf("held = %#v, want the one update", payload["held"])
	}
	kept, _ := held[0].(map[string]any)
	if kept["summary"] != "Published 'Held'" || kept["actor_id"] != actor.ID.String() || kept["entry_id"] != entry.String() {
		t.Fatalf("held update = %#v, want its summary, actor and entry", kept)
	}
	delete(payload, "held")
	want := map[string]any{
		"entry_ids":      []any{entry.String()},
		"upload_skipped": true,
		"changes_count":  float64(1),
	}
	if !reflect.DeepEqual(payload, want) {
		t.Fatalf("finished payload = %#v, want exactly %#v", payload, want)
	}
}

func TestSkippedUploadKeepsEveryUpdate(t *testing.T) {
	changes := make([]pendingChange, 60)
	for i := range changes {
		changes[i] = pendingChange{Change: Change{Kind: KindPublish, Summary: "Updated"}, id: int64(i + 1)}
	}
	raw, err := finishedRunPayload(nil, changes, true)
	if err != nil {
		t.Fatalf("payload: %v", err)
	}
	var kept struct {
		Held []payloadChange `json:"held"`
	}
	if err := json.Unmarshal(raw.([]byte), &kept); err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	if len(kept.Held) != 60 {
		t.Fatalf("held %d updates, want 60", len(kept.Held))
	}
}
