package deploy_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/auth"
	"gocms/api/internal/deploy"
	"gocms/api/internal/logging"
	"gocms/api/internal/testdb"
)

func hookJobsClient(t *testing.T, pool *pgxpool.Pool) *river.Client[pgx.Tx] {
	t.Helper()
	jobs, err := river.NewClient[pgx.Tx](riverpgxv5.New(pool), &river.Config{})
	if err != nil {
		t.Fatalf("river client: %v", err)
	}
	return jobs
}

func hookConfigs(backupURL string) []deploy.HookConfig {
	return []deploy.HookConfig{
		{Name: "netlify", URL: "https://api.netlify.com/build_hooks/abc1234"},
		{Name: "backup", URL: logging.Secret(backupURL)},
	}
}

func hookJob(runID int64, name string, attempt int) *river.Job[deploy.HookArgs] {
	return &river.Job[deploy.HookArgs]{
		JobRow: &rivertype.JobRow{Attempt: attempt, MaxAttempts: 3},
		Args:   deploy.HookArgs{RunID: runID, Name: name, Reason: "manual", ChangedAt: time.Now()},
	}
}

func queuedHookRunID(t *testing.T, pool *pgxpool.Pool, name string) int64 {
	t.Helper()
	var id int64
	if err := pool.QueryRow(t.Context(), `SELECT id FROM deploys WHERE hook_name = $1 ORDER BY id DESC LIMIT 1`, name).Scan(&id); err != nil {
		t.Fatalf("read hook run: %v", err)
	}
	return id
}

func TestHookStoreListsMaskedURLsAndSettings(t *testing.T) {
	pool := testdb.Open(t)
	store := deploy.NewHookStore(pool, hookJobsClient(t, pool), hookConfigs("http://localhost:49999/hook?token=secret-token"))

	list, err := store.List(t.Context())
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(list) != 2 || list[0].Name != "netlify" || list[1].Name != "backup" {
		t.Fatalf("list = %+v", list)
	}
	if list[0].URL != "https://api.netlify.com/build_hooks/••••1234" {
		t.Fatalf("masked netlify URL = %q", list[0].URL)
	}
	if strings.Contains(list[0].URL, "abc1234") || strings.Contains(list[1].URL, "secret-token") || strings.Contains(list[1].URL, "token=") {
		t.Fatalf("list leaks hook URL parts: %+v", list)
	}
	if !list[0].Enabled || list[0].Runs != deploy.HookRunsPublish || list[0].LastRun != nil {
		t.Fatalf("default hook = %+v", list[0])
	}

	off := false
	if _, err := store.Update(t.Context(), "netlify", deploy.HookInput{Enabled: &off}); err != nil {
		t.Fatalf("disable netlify: %v", err)
	}
	manual := deploy.HookRunsManual
	if _, err := store.Update(t.Context(), "backup", deploy.HookInput{Runs: &manual}); err != nil {
		t.Fatalf("make backup manual: %v", err)
	}
	list, err = store.List(t.Context())
	if err != nil {
		t.Fatalf("List after updates: %v", err)
	}
	if list[0].Enabled || list[0].Runs != deploy.HookRunsPublish || !list[1].Enabled || list[1].Runs != deploy.HookRunsManual {
		t.Fatalf("updated list = %+v", list)
	}
	if _, err := store.Update(t.Context(), "missing", deploy.HookInput{Enabled: &off}); !errors.Is(err, deploy.ErrHookNotFound) {
		t.Fatalf("update missing = %v, want ErrHookNotFound", err)
	}
	bad := "always"
	if _, err := store.Update(t.Context(), "backup", deploy.HookInput{Runs: &bad}); err == nil {
		t.Fatal("update accepted an unknown runs value")
	}
}

func TestHookRunQueuesOneJobAndWorkerRecordsSuccess(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	var hits atomic.Int32
	var payload struct {
		Event  string   `json:"event"`
		Reason string   `json:"reason"`
		Tags   []string `json:"tags"`
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		body, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Errorf("hook body is not JSON: %v", err)
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	defer server.Close()

	configs := hookConfigs(server.URL + "/hook")
	store := deploy.NewHookStore(pool, hookJobsClient(t, pool), configs)
	if err := store.Run(ctx, "backup", nil); err != nil {
		t.Fatalf("Run: %v", err)
	}
	runID := queuedHookRunID(t, pool, "backup")
	var queued int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM river_job WHERE kind = 'deploy_hook'`).Scan(&queued); err != nil {
		t.Fatalf("count hook jobs: %v", err)
	}
	if queued != 1 {
		t.Fatalf("queued hook jobs = %d, want 1", queued)
	}
	var status, kind string
	if err := pool.QueryRow(ctx, `SELECT status, kind FROM deploys WHERE id = $1`, runID).Scan(&status, &kind); err != nil {
		t.Fatalf("read queued run: %v", err)
	}
	if status != "running" || kind != deploy.KindHook {
		t.Fatalf("queued run status/kind = %q %q", status, kind)
	}

	worker := deploy.NewHookWorker(pool, configs, "", nil)
	if err := worker.Work(ctx, hookJob(runID, "backup", 1)); err != nil {
		t.Fatalf("Work: %v", err)
	}
	if hits.Load() != 1 || payload.Event != "site.content_changed" || payload.Reason != "manual" {
		t.Fatalf("hook hits = %d payload = %+v", hits.Load(), payload)
	}
	run, err := deploy.GetRun(ctx, pool, runID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if run.Status != "succeeded" || run.Kind != deploy.KindHook || run.HookName != "backup" || run.HTTPStatus == nil || *run.HTTPStatus != http.StatusAccepted || run.DurationMS == nil {
		t.Fatalf("run = %+v, want succeeded backup hook with HTTP 202 and a duration", run)
	}

	list, err := store.List(ctx)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if list[1].LastRun == nil || list[1].LastRun.ID != runID || list[1].LastRun.Status != "succeeded" {
		t.Fatalf("backup last run = %+v", list[1].LastRun)
	}
}

func TestAddressPurgeSkipsHookAndManualDeployQueuesIt(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	configs := hookConfigs("http://localhost:49999/hook")
	store := deploy.NewHookStore(pool, hookJobsClient(t, pool), configs)
	purge := deploy.PublishEvent{AddressPurge: true, Tags: []string{deploy.PathTag("/about")}, ChangedAt: time.Now()}
	if err := store.Publish(ctx, purge); err != nil {
		t.Fatalf("Publish address purge: %v", err)
	}
	if n := deployCount(t, pool); n != 0 {
		t.Fatalf("deploy rows after an address purge = %d, want 0", n)
	}

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin tags: %v", err)
	}
	if err := deploy.RecordTagsTx(ctx, tx, []string{deploy.PathTag("/about")}); err != nil {
		t.Fatalf("record path tag: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit path tag: %v", err)
	}
	worker := deploy.NewWorker(pool, deploy.Settings{Debounce: time.Millisecond}, store)
	if err := worker.Work(ctx, staticJob("manual")); err != nil {
		t.Fatalf("manual deploy Work: %v", err)
	}
	var hookRows int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM deploys WHERE kind = 'hook' AND hook_name = 'backup'`).Scan(&hookRows); err != nil {
		t.Fatalf("count manual hook rows: %v", err)
	}
	if hookRows != 1 {
		t.Fatalf("hook rows after manual deploy = %d, want 1", hookRows)
	}
}

func TestHookWorkerRetriesFailureAndFinishesOneRowWithHTTPStatus(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	configs := hookConfigs(server.URL + "/hook")
	store := deploy.NewHookStore(pool, hookJobsClient(t, pool), configs)
	if err := store.Run(ctx, "backup", nil); err != nil {
		t.Fatalf("Run: %v", err)
	}
	runID := queuedHookRunID(t, pool, "backup")
	worker := deploy.NewHookWorker(pool, configs, "", nil)
	for attempt := 1; attempt <= 3; attempt++ {
		err := worker.Work(ctx, hookJob(runID, "backup", attempt))
		if err == nil || !strings.Contains(err.Error(), "500") {
			t.Fatalf("attempt %d error = %v, want HTTP 500", attempt, err)
		}
		run, err := deploy.GetRun(ctx, pool, runID)
		if err != nil {
			t.Fatalf("GetRun after attempt %d: %v", attempt, err)
		}
		if attempt < 3 && run.Status != "running" {
			t.Fatalf("after attempt %d status = %q, want running", attempt, run.Status)
		}
	}
	if hits.Load() != 3 {
		t.Fatalf("hook hits = %d, want 3", hits.Load())
	}
	if n := deployCount(t, pool); n != 1 {
		t.Fatalf("deploy rows = %d, want one row across retries", n)
	}
	run, err := deploy.GetRun(ctx, pool, runID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if run.Status != "failed" || run.FailureReason != deploy.ReasonHookFailed || run.HTTPStatus == nil || *run.HTTPStatus != http.StatusInternalServerError || run.DurationMS == nil {
		t.Fatalf("final run = %+v, want failed with HTTP 500 and a duration", run)
	}
}

func TestHookWorkerErrorOmitsHookURL(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	hookURL := server.URL + "/secret-hook-path?token=secret-token"
	server.Close()

	configs := []deploy.HookConfig{{Name: "backup", URL: logging.Secret(hookURL)}}
	store := deploy.NewHookStore(pool, hookJobsClient(t, pool), configs)
	if err := store.Run(ctx, "backup", nil); err != nil {
		t.Fatalf("Run: %v", err)
	}
	runID := queuedHookRunID(t, pool, "backup")
	worker := deploy.NewHookWorker(pool, configs, "", nil)
	err := worker.Work(ctx, hookJob(runID, "backup", 3))
	if err == nil {
		t.Fatal("Work error = nil, want a connection error")
	}
	if strings.Contains(err.Error(), hookURL) || strings.Contains(err.Error(), "secret-hook-path") || strings.Contains(err.Error(), "secret-token") {
		t.Fatalf("hook error leaks its URL: %v", err)
	}
	run, err := deploy.GetRun(ctx, pool, runID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if strings.Contains(run.FailureReason, "secret-hook-path") || strings.Contains(run.FailureReason, "secret-token") || run.HTTPStatus != nil {
		t.Fatalf("failed run leaks the URL or invented an HTTP status: %+v", run)
	}
}

func TestHookWorkerMalformedURLErrorOmitsHookURL(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	hookURL := "http://example.com/%zz/secret-hook-path?token=secret-token"
	configs := []deploy.HookConfig{{Name: "backup", URL: logging.Secret(hookURL)}}
	store := deploy.NewHookStore(pool, hookJobsClient(t, pool), configs)
	if err := store.Run(ctx, "backup", nil); err != nil {
		t.Fatalf("Run: %v", err)
	}
	runID := queuedHookRunID(t, pool, "backup")
	worker := deploy.NewHookWorker(pool, configs, "", nil)
	err := worker.Work(ctx, hookJob(runID, "backup", 3))
	if err == nil {
		t.Fatal("Work error = nil, want an invalid URL error")
	}
	if strings.Contains(err.Error(), hookURL) || strings.Contains(err.Error(), "secret-hook-path") || strings.Contains(err.Error(), "secret-token") {
		t.Fatalf("malformed URL error leaks its URL: %v", err)
	}
}

func TestHookWorkerDoesNotFollowRedirects(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	var elsewhere atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		elsewhere.Add(1)
	}))
	defer other.Close()
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Redirect(w, r, other.URL+"/landing", http.StatusFound)
	}))
	defer server.Close()

	configs := []deploy.HookConfig{{Name: "backup", URL: logging.Secret(server.URL + "/secret-hook-path?token=secret-token")}}
	store := deploy.NewHookStore(pool, hookJobsClient(t, pool), configs)
	if err := store.Run(ctx, "backup", nil); err != nil {
		t.Fatalf("Run: %v", err)
	}
	runID := queuedHookRunID(t, pool, "backup")
	worker := deploy.NewHookWorker(pool, configs, "signing-secret", nil)
	if err := worker.Work(ctx, hookJob(runID, "backup", 3)); err == nil {
		t.Fatal("Work error = nil, want the redirect to count as a failed delivery")
	}
	if elsewhere.Load() != 0 || hits.Load() != 1 {
		t.Fatalf("redirect target hits = %d, hook hits = %d; want 0 and 1", elsewhere.Load(), hits.Load())
	}
	run, err := deploy.GetRun(ctx, pool, runID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if run.Status != "failed" || run.HTTPStatus == nil || *run.HTTPStatus != http.StatusFound {
		t.Fatalf("run = %+v, want failed with status 302", run)
	}
}

func TestHookWorkerSkipsHookDisabledAfterQueueing(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
	}))
	defer server.Close()

	configs := []deploy.HookConfig{{Name: "backup", URL: logging.Secret(server.URL + "/hook")}}
	store := deploy.NewHookStore(pool, hookJobsClient(t, pool), configs)
	if err := store.Run(ctx, "backup", nil); err != nil {
		t.Fatalf("Run: %v", err)
	}
	runID := queuedHookRunID(t, pool, "backup")
	off := false
	if _, err := store.Update(ctx, "backup", deploy.HookInput{Enabled: &off}); err != nil {
		t.Fatalf("Update: %v", err)
	}
	worker := deploy.NewHookWorker(pool, configs, "", nil)
	if err := worker.Work(ctx, hookJob(runID, "backup", 1)); err != nil {
		t.Fatalf("Work: %v", err)
	}
	if hits.Load() != 0 {
		t.Fatalf("disabled hook was called %d times, want 0", hits.Load())
	}
	run, err := deploy.GetRun(ctx, pool, runID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if run.Status != "failed" || run.FinishedAt == nil || run.FailureReason != "The deploy hook was turned off before it ran." {
		t.Fatalf("run = %+v, want finished as failed because the hook was off", run)
	}
}

func TestHookRunQueuesWhenActorIsDeletedConcurrently(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	editor, err := auth.NewStore(pool).CreateUser(ctx, "hook-actor-"+time.Now().Format("150405.000000000")+"@example.test", "Leaving Editor", auth.RoleEditor)
	if err != nil {
		t.Fatalf("create editor: %v", err)
	}
	store := deploy.NewHookStore(pool, hookJobsClient(t, pool), hookConfigs("http://127.0.0.1:1/hook"))
	var before int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM deploys WHERE kind = 'hook' AND hook_name = 'backup'`).Scan(&before); err != nil {
		t.Fatalf("count hook rows: %v", err)
	}

	del, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin deletion: %v", err)
	}
	defer func() { _ = del.Rollback(ctx) }()
	var deletePID int
	if err := del.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&deletePID); err != nil {
		t.Fatalf("read deletion backend pid: %v", err)
	}
	if _, err := del.Exec(ctx, `DELETE FROM users WHERE id = $1`, editor.ID); err != nil {
		t.Fatalf("delete user: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- store.Run(ctx, "backup", &editor.ID) }()

	blocked := false
	deadline := time.Now().Add(2 * time.Second)
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for !blocked && time.Now().Before(deadline) {
		<-ticker.C
		if err := pool.QueryRow(ctx, `SELECT EXISTS (
			SELECT 1 FROM pg_stat_activity
			WHERE $1 = ANY(pg_blocking_pids(pid)) AND query LIKE '%INSERT INTO deploys%')`, deletePID).Scan(&blocked); err != nil {
			t.Fatalf("watch for blocked enqueue: %v", err)
		}
	}
	if !blocked {
		t.Fatal("deletion did not block the hook enqueue before the deadline")
	}
	if err := del.Commit(ctx); err != nil {
		t.Fatalf("commit deletion: %v", err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run after concurrent user deletion: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not finish after the deletion committed")
	}
	runID := queuedHookRunID(t, pool, "backup")
	var rows, jobs int
	var actorNull bool
	if err := pool.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM deploys WHERE kind = 'hook' AND hook_name = 'backup'),
		(SELECT count(*) FROM river_job WHERE kind = 'deploy_hook' AND (args->>'run_id')::bigint = $1),
		(SELECT actor_id IS NULL FROM deploys WHERE id = $1)`, runID).Scan(&rows, &jobs, &actorNull); err != nil {
		t.Fatalf("count rows and jobs: %v", err)
	}
	if rows-before != 1 || jobs != 1 || !actorNull {
		t.Fatalf("hook rows added = %d, jobs for run = %d, actor NULL = %v, want 1 row, 1 job and true", rows-before, jobs, actorNull)
	}
}

func TestHookDeliveriesDoNotShareTheDeployQueue(t *testing.T) {
	if got, deployQueue := (deploy.HookArgs{}).InsertOpts().Queue, (deploy.StaticDeployArgs{}).InsertOpts().Queue; got == "" || got == deployQueue {
		t.Fatalf("hook queue = %q, want one of its own, not the deploy queue %q", got, deployQueue)
	}
}

func TestHookRunWaitsForAnUncommittedDisable(t *testing.T) {
	for name, saved := range map[string]bool{"setting saved before": true, "first setting": false} {
		t.Run(name, func(t *testing.T) { testHookRunWaitsForDisable(t, saved) })
	}
}

func testHookRunWaitsForDisable(t *testing.T, saved bool) {
	pool := testdb.Open(t)
	ctx := t.Context()
	store := deploy.NewHookStore(pool, hookJobsClient(t, pool), hookConfigs("http://127.0.0.1:1/hook"))
	if saved {
		on := true
		if _, err := store.Update(ctx, "backup", deploy.HookInput{Enabled: &on}); err != nil {
			t.Fatalf("enable backup: %v", err)
		}
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var pid int
	if err := tx.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&pid); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO deploy_hook_settings (name, enabled) VALUES ('backup', false)
		ON CONFLICT (name) DO UPDATE SET enabled = false`); err != nil {
		t.Fatalf("disable backup: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- store.Run(ctx, "backup", nil) }()
	deadline := time.Now().Add(5 * time.Second)
	for blocked := false; !blocked; {
		select {
		case err := <-done:
			t.Fatalf("Run = %v before the disable committed, want it to wait", err)
		case <-time.After(10 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			t.Fatal("Run neither finished nor waited for the disable")
		}
		if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE $1 = ANY(pg_blocking_pids(pid)))`, pid).Scan(&blocked); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, deploy.ErrHookDisabled) {
		t.Fatalf("Run after the disable committed = %v, want ErrHookDisabled", err)
	}
	if n := deployCount(t, pool); n != 0 {
		t.Fatalf("hook runs = %d, want 0", n)
	}
}

func TestRetriedPublishDoesNotQueueTheSameHookDeliveryAgain(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	configs := []deploy.HookConfig{{Name: "backup", URL: "http://127.0.0.1:1/hook"}}
	store := deploy.NewHookStore(pool, hookJobsClient(t, pool), configs)
	fail := true
	other := deploy.PublisherFunc(func(context.Context, deploy.PublishEvent) error {
		if fail {
			return errors.New("another publisher failed")
		}
		return nil
	})
	worker := deploy.NewWorker(pool, deploy.Settings{Debounce: time.Millisecond}, store, other)
	record := func(tag string) {
		t.Helper()
		if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			return deploy.RecordPublicChangeTx(ctx, tx, []string{tag}, deploy.Change{Kind: deploy.KindPublish, Summary: "Published " + tag})
		}); err != nil {
			t.Fatal(err)
		}
	}
	hookJobs := func() int {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM river_job WHERE kind = 'deploy_hook'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	job := func(id int64) *river.Job[deploy.StaticDeployArgs] {
		return &river.Job[deploy.StaticDeployArgs]{JobRow: &rivertype.JobRow{ID: id}, Args: deploy.StaticDeployArgs{Reason: "content_changed"}}
	}

	record("entry:1")
	for range 2 {
		if err := worker.Work(ctx, job(1001)); err == nil {
			t.Fatal("Work succeeded, want the other publisher's failure")
		}
	}
	if n := hookJobs(); n != 1 {
		t.Fatalf("hook deliveries after a retried publish = %d, want 1", n)
	}

	// The retry also drains a change the first delivery never carried.
	record("entry:2")
	if err := worker.Work(ctx, job(1001)); err == nil {
		t.Fatal("Work succeeded, want the other publisher's failure")
	}
	if n := hookJobs(); n != 2 {
		t.Fatalf("hook deliveries after a new change = %d, want 2", n)
	}

	// A delivery that failed for good is worth another call.
	if _, err := pool.Exec(ctx, `UPDATE river_job SET state = 'discarded', finalized_at = now() WHERE kind = 'deploy_hook'`); err != nil {
		t.Fatal(err)
	}
	fail = false
	if err := worker.Work(ctx, job(1001)); err != nil {
		t.Fatalf("Work: %v", err)
	}
	if n := hookJobs(); n != 3 {
		t.Fatalf("hook deliveries after a discarded one = %d, want 3", n)
	}
}

func TestRetriedPublishDoesNotQueueADeliveredHookAfterJobCleanup(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	configs := []deploy.HookConfig{{Name: "backup", URL: "http://127.0.0.1:1/hook"}}
	store := deploy.NewHookStore(pool, hookJobsClient(t, pool), configs)
	other := deploy.PublisherFunc(func(context.Context, deploy.PublishEvent) error { return errors.New("another publisher failed") })
	worker := deploy.NewWorker(pool, deploy.Settings{Debounce: time.Millisecond}, store, other)
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		return deploy.RecordPublicChangeTx(ctx, tx, []string{"entry:1"}, deploy.Change{Kind: deploy.KindPublish})
	}); err != nil {
		t.Fatal(err)
	}
	publish := func() {
		t.Helper()
		job := &river.Job[deploy.StaticDeployArgs]{JobRow: &rivertype.JobRow{ID: 1001}, Args: deploy.StaticDeployArgs{Reason: "content_changed"}}
		if err := worker.Work(ctx, job); err == nil {
			t.Fatal("Work succeeded, want the other publisher's failure")
		}
	}

	publish()
	if n := deployCountOfHook(t, pool, "backup"); n != 1 {
		t.Fatalf("hook deliveries after the first publish = %d, want 1", n)
	}
	if _, err := pool.Exec(ctx, `UPDATE river_job SET state = 'completed', finalized_at = now() WHERE kind = 'deploy_hook'`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE deploys SET status = 'succeeded', finished_at = now() WHERE kind = 'hook' AND hook_name = 'backup'`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM river_job WHERE kind = 'deploy_hook'`); err != nil {
		t.Fatal(err)
	}

	publish()
	if n := deployCountOfHook(t, pool, "backup"); n != 1 {
		t.Fatalf("hook deliveries after river cleaned the successful job = %d, want 1", n)
	}
}

func TestRetriedPublishCallsAHookThatWasOffForItsFirstDelivery(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	defer server.Close()
	configs := []deploy.HookConfig{{Name: "backup", URL: logging.Secret(server.URL + "/hook")}}
	store := deploy.NewHookStore(pool, hookJobsClient(t, pool), configs)
	hookWorker := deploy.NewHookWorker(pool, configs, "", nil)
	other := deploy.PublisherFunc(func(context.Context, deploy.PublishEvent) error { return errors.New("another publisher failed") })
	worker := deploy.NewWorker(pool, deploy.Settings{Debounce: time.Millisecond}, store, other)
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		return deploy.RecordPublicChangeTx(ctx, tx, []string{"entry:1"}, deploy.Change{Kind: deploy.KindPublish})
	}); err != nil {
		t.Fatal(err)
	}
	publish := func() {
		t.Helper()
		job := &river.Job[deploy.StaticDeployArgs]{JobRow: &rivertype.JobRow{ID: 1001}, Args: deploy.StaticDeployArgs{Reason: "content_changed"}}
		if err := worker.Work(ctx, job); err == nil {
			t.Fatal("Work succeeded, want the other publisher's failure")
		}
	}
	setEnabled := func(on bool) {
		t.Helper()
		if _, err := store.Update(ctx, "backup", deploy.HookInput{Enabled: &on}); err != nil {
			t.Fatal(err)
		}
	}
	// deliver runs the newest delivery and completes its job as River does
	// when Work returns nil.
	deliver := func() {
		t.Helper()
		if err := hookWorker.Work(ctx, hookJob(queuedHookRunID(t, pool, "backup"), "backup", 1)); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `UPDATE river_job SET state = 'completed', finalized_at = now() WHERE kind = 'deploy_hook'`); err != nil {
			t.Fatal(err)
		}
	}

	publish()
	setEnabled(false)
	deliver()
	setEnabled(true)
	publish()
	if n := deployCountOfHook(t, pool, "backup"); n != 2 {
		t.Fatalf("hook deliveries after the hook was off for the first = %d, want 2", n)
	}
	deliver()
	if hits.Load() != 1 {
		t.Fatalf("hook calls = %d, want 1", hits.Load())
	}
	publish()
	if n := deployCountOfHook(t, pool, "backup"); n != 2 {
		t.Fatalf("hook deliveries after a delivered one = %d, want 2", n)
	}
}

func deployCountOfHook(t *testing.T, pool *pgxpool.Pool, name string) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM deploys WHERE hook_name = $1`, name).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestHookWorkerFinishesTheRunWhenTheLastAttemptCannotReadTheSetting(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	configs := []deploy.HookConfig{{Name: "backup", URL: "http://127.0.0.1:1/hook"}}
	store := deploy.NewHookStore(pool, hookJobsClient(t, pool), configs)
	if err := store.Run(ctx, "backup", nil); err != nil {
		t.Fatalf("Run: %v", err)
	}
	runID := queuedHookRunID(t, pool, "backup")
	if _, err := pool.Exec(ctx, `ALTER TABLE deploy_hook_settings RENAME COLUMN enabled TO enabled_gone`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := pool.Exec(context.Background(), `ALTER TABLE deploy_hook_settings RENAME COLUMN enabled_gone TO enabled`); err != nil {
			t.Errorf("restore the settings column: %v", err)
		}
	})
	worker := deploy.NewHookWorker(pool, configs, "", nil)
	for _, tc := range []struct {
		attempt int
		want    string
	}{{2, "running"}, {3, "failed"}} {
		attempt, want := tc.attempt, tc.want
		if err := worker.Work(ctx, hookJob(runID, "backup", attempt)); err == nil {
			t.Fatalf("attempt %d succeeded, want the settings error", attempt)
		}
		run, err := deploy.GetRun(ctx, pool, runID)
		if err != nil {
			t.Fatal(err)
		}
		if run.Status != want {
			t.Fatalf("run after attempt %d = %q, want %q", attempt, run.Status, want)
		}
	}
}
