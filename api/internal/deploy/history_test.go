package deploy_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"gocms/api/internal/deploy"
	"gocms/api/internal/testdb"
)

func lastRun(t *testing.T, pool *pgxpool.Pool) deploy.Run {
	t.Helper()
	runs, err := deploy.ListRuns(t.Context(), pool, 1, 0)
	if err != nil || len(runs) != 1 {
		t.Fatalf("ListRuns = %+v, %v", runs, err)
	}
	return runs[0]
}

func TestWorkerCountsPagesWhileTheBuildStreams(t *testing.T) {
	pool := testdb.Open(t)
	webDir, outputDir := t.TempDir(), t.TempDir()
	// 3,000 page lines are about 110 KiB, more than the 64 KiB output tail.
	script := writeStaticBuildScript(t, webDir, `
mkdir -p "$ASTRO_OUT_DIR"
printf '<h1>ok</h1>' > "$ASTRO_OUT_DIR/index.html"
echo ' generating static routes '
i=0
while [ $i -lt 3000 ]; do
  printf '12:00:00   ├─ /posts/page-%d/index.html (+1ms) \n' "$i"
  i=$((i + 1))
done
`)
	worker := deploy.NewWorker(pool, deploy.Settings{Debounce: time.Second}, staticTestPublisher(pool, outputDir, webDir, script))
	if err := worker.Work(t.Context(), staticJob("content_changed")); err != nil {
		t.Fatalf("Work: %v", err)
	}
	run := lastRun(t, pool)
	if run.Kind != deploy.KindPublish || run.Status != "succeeded" || run.PagesDone == nil || *run.PagesDone != 3000 ||
		run.PagesTotal == nil || *run.PagesTotal != 3000 || run.DurationMS == nil || run.FailureReason != "" {
		t.Fatalf("run = %+v, want a succeeded publish with 3000 of 3000 pages", run)
	}
}

func TestWorkerRecordsTheFailedPageAndAFixedReason(t *testing.T) {
	for _, tc := range []struct {
		name     string
		reason   string
		page     string
		timeout  time.Duration
		failLine string
	}{
		{"failed page", deploy.ReasonBuildFailed, "/broken/index.html", 5 * time.Second, `printf '12:00:00   ├─ /broken/index.html'`},
		// Astro writes the error's log line straight after the unfinished page line.
		{"error on the page line", deploy.ReasonBuildFailed, "/broken/index.html", 5 * time.Second,
			`printf '12:00:00   ├─ /broken/index.html12:00:01 [ERROR] TypeError: Cannot read x'`},
		{"dotted clock", deploy.ReasonBuildFailed, "", 5 * time.Second,
			`printf '12.00.00   ├─ /broken/index.html12.00.01 [ERROR] TypeError: Cannot read x'`},
		{"arabic-indic clock", deploy.ReasonBuildFailed, "", 5 * time.Second,
			`printf '١٢:٠٠:٠٠   ├─ /broken/index.html١٢:٠٠:٠١ [ERROR] TypeError: Cannot read x'`},
		{"unknown text after the path", deploy.ReasonBuildFailed, "", 5 * time.Second,
			`printf '12:00:00   ├─ /broken/index.html17h04 [ERROR] TypeError: Cannot read x'`},
		{"no page file name", deploy.ReasonBuildFailed, "", 5 * time.Second, `printf '12:00:00   ├─ /broken/'`},
		{"coloured page", deploy.ReasonBuildFailed, "", 5 * time.Second, `printf '12:00:00   ├─ \033[2m/broken/index.html\033[22m'`},
		{"relative page", deploy.ReasonBuildFailed, "", 5 * time.Second, `printf '12:00:00   ├─ //evil.test/index.html'`},
		{"backslash page", deploy.ReasonBuildFailed, "", 5 * time.Second, `printf '12:00:00   ├─ /\\\\evil.test/index.html'`},
		{"bidi override", deploy.ReasonBuildFailed, "", 5 * time.Second, `printf '12:00:00   ├─ /a\342\200\256lmth.x/index.html'`},
		// Tree-shaped output that is not Astro's route log has no clock before the marker.
		{"file tree", deploy.ReasonBuildFailed, "", 5 * time.Second, `printf '│  ├─ /home/site/web/index.html'`},
		{"timed out", deploy.ReasonBuildTimedOut, "/slow/index.html", 2 * time.Second, `printf '12:00:00   ├─ /slow/index.html'; sleep 30`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool := testdb.Open(t)
			webDir, outputDir := t.TempDir(), t.TempDir()
			script := writeStaticBuildScript(t, webDir, `
mkdir -p "$ASTRO_OUT_DIR"
echo ' generating static routes '
printf '  ├─ /ok/index.html (+2ms) \n'
`+tc.failLine+`
printf '\n[ERROR] Cannot read x in /home/site/web/src/pages/[...slug].astro (CMS_API_URL=%s)\n' "$CMS_API_URL" >&2
exit 1
`)
			publisher := staticTestPublisher(pool, outputDir, webDir, script)
			publisher.Timeout = tc.timeout
			worker := deploy.NewWorker(pool, deploy.Settings{Debounce: time.Second}, publisher)
			var be *deploy.BuildError
			if err := worker.Work(t.Context(), staticJob("manual")); !errors.As(err, &be) {
				t.Fatalf("Work = %v, want a BuildError", err)
			}
			run := lastRun(t, pool)
			if run.Kind != deploy.KindRepublish || run.Status != "failed" || run.FailureReason != tc.reason ||
				run.FailedPage != tc.page || run.PagesDone == nil || *run.PagesDone != 1 || run.PagesTotal != nil {
				t.Fatalf("run = %+v, want failed republish on %q with %q", run, tc.page, tc.reason)
			}
			_, detail := onlyDeploy(t, pool)
			if detail == "" || strings.Contains(detail, "/home/site") || strings.Contains(detail, "CMS_API_URL") || strings.Contains(detail, "├─") {
				t.Fatalf("detail = %q, want the error without build output", detail)
			}
		})
	}
}

func TestWorkerReasonForOtherPublishers(t *testing.T) {
	pool := testdb.Open(t)
	worker := deploy.NewWorker(pool, deploy.Settings{Debounce: time.Second},
		deploy.PublisherFunc(func(context.Context, deploy.PublishEvent) error {
			return errors.New("dial tcp 10.0.0.5:5432: connection refused")
		}),
		deploy.NewCDNPurgePublisher(deploy.CDNPurgeSettings{Method: http.MethodPost, Field: "tags"}))
	job := staticJob("content_changed")
	job.Args.Tags = []string{"entry:1"}
	if err := worker.Work(t.Context(), job); err == nil {
		t.Fatal("Work succeeded, want the publishers' errors")
	}
	// The CDN failure is the first classed failure; the other has no class.
	if run := lastRun(t, pool); run.FailureReason != deploy.ReasonCDNFailed || run.FailedPage != "" || run.PagesDone != nil {
		t.Fatalf("run = %+v, want the CDN reason", run)
	}

	worker = deploy.NewWorker(pool, deploy.Settings{Debounce: time.Second},
		deploy.PublisherFunc(func(context.Context, deploy.PublishEvent) error {
			return errors.New("dial tcp 10.0.0.5:5432: connection refused")
		}))
	if err := worker.Work(t.Context(), staticJob("content_changed")); err == nil {
		t.Fatal("Work succeeded, want the publisher's error")
	}
	if run := lastRun(t, pool); run.FailureReason != deploy.ReasonOther {
		t.Fatalf("run = %+v, want the generic reason", run)
	}
}

// PR #403 hid environment values in failure text and spun forever on an
// empty CMS_API_URL host. The reason is a fixed sentence now, and the next
// publish runs.
func TestWorkerFailsOnAnEmptyAPIHostAndRunsTheNextPublish(t *testing.T) {
	pool := testdb.Open(t)
	webDir, outputDir := t.TempDir(), t.TempDir()
	failing := writeStaticBuildScript(t, webDir, `
echo "fetch $CMS_API_URL/api/v1/public/entries failed: connect ECONNREFUSED 127.0.0.1:8795" >&2
exit 1
`)
	publisher := staticTestPublisher(pool, outputDir, webDir, failing)
	publisher.APIURL = "http://:8795"
	worker := deploy.NewWorker(pool, deploy.Settings{Debounce: time.Second}, publisher)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := worker.Work(ctx, staticJob("content_changed")); err == nil {
		t.Fatal("Work succeeded, want the build failure")
	}
	if run := lastRun(t, pool); run.Status != "failed" || run.FailureReason != deploy.ReasonBuildFailed {
		t.Fatalf("run = %+v, want a failed build", run)
	}

	publisher.BuildCmd = staticShellQuote(writeStaticBuildScript(t, webDir, `
mkdir -p "$ASTRO_OUT_DIR"
printf '<h1>ok</h1>' > "$ASTRO_OUT_DIR/index.html"
echo '  ├─ /index.html (+1ms)'
`))
	if err := worker.Work(ctx, staticJob("content_changed")); err != nil {
		t.Fatalf("next Work: %v", err)
	}
	if run := lastRun(t, pool); run.Status != "succeeded" || run.PagesDone == nil || *run.PagesDone != 1 {
		t.Fatalf("next run = %+v, want a succeeded build of 1 page", run)
	}
}

// Output a page writes while it renders, such as a missing-image warning,
// ends Astro's page line early, so the page's completion arrives on a line of
// its own.
func TestWorkerCountsPagesInterruptedByRenderOutput(t *testing.T) {
	pool := testdb.Open(t)
	webDir, outputDir := t.TempDir(), t.TempDir()
	script := writeStaticBuildScript(t, webDir, `
mkdir -p "$ASTRO_OUT_DIR"
echo ' generating static routes '
printf '12:00:00   ├─ /a/index.html'
printf '[cms] image unreachable: /media/x.jpg\n' >&2
printf ' (+3ms) \n'
printf '12:00:00   ├─ /b/index.html'
printf '12:00:01 [WARN] [theme] unknown block "hero"\n'
printf ' (+2ms) \n'
printf '12:00:00   ├─ /c/index.html'
printf '12:00:01 [ERROR] TypeError: Cannot read x\n'
exit 1
`)
	worker := deploy.NewWorker(pool, deploy.Settings{Debounce: time.Second}, staticTestPublisher(pool, outputDir, webDir, script))
	if err := worker.Work(t.Context(), staticJob("content_changed")); err == nil {
		t.Fatal("Work succeeded, want the build failure")
	}
	run := lastRun(t, pool)
	if run.Status != "failed" || run.PagesDone == nil || *run.PagesDone != 2 || run.FailedPage != "/c/index.html" {
		t.Fatalf("run = %+v, want 2 pages done and /c/index.html failed", run)
	}
}

// PostgreSQL text refuses NUL and invalid UTF-8, and a byte-cut output tail can
// start inside a multibyte character. The run must still end failed.
func TestWorkerRecordsAFailureWhoseOutputIsNotText(t *testing.T) {
	for name, body := range map[string]string{
		"nul byte": `printf 'bad\000byte\n'`,
		// 90,000 bytes of 3-byte characters and a 2-byte end: the 64 KiB tail
		// starts one byte into a character.
		"cut rune": `i=0; while [ $i -lt 30000 ]; do printf '€'; i=$((i + 1)); done; printf 'x\n'`,
		"invalid":  `printf 'bad\377\376\n'`,
	} {
		t.Run(name, func(t *testing.T) {
			pool := testdb.Open(t)
			webDir, outputDir := t.TempDir(), t.TempDir()
			script := writeStaticBuildScript(t, webDir, body+"\nexit 1\n")
			worker := deploy.NewWorker(pool, deploy.Settings{Debounce: time.Second}, staticTestPublisher(pool, outputDir, webDir, script))
			var be *deploy.BuildError
			if err := worker.Work(t.Context(), staticJob("content_changed")); !errors.As(err, &be) {
				t.Fatalf("Work = %v, want the BuildError, not a failed update", err)
			}
			if run := lastRun(t, pool); run.Status != "failed" || run.FailureReason != deploy.ReasonBuildFailed {
				t.Fatalf("run = %+v, want a failed build", run)
			}
		})
	}
}

// deploys.detail holds the fixed reason; the server log has the cause.
func TestWorkerDetailHoldsNoServerPath(t *testing.T) {
	pool := testdb.Open(t)
	webDir, outputDir := t.TempDir(), t.TempDir()
	script := writeStaticBuildScript(t, webDir, `echo ' generating static routes '`)
	worker := deploy.NewWorker(pool, deploy.Settings{Debounce: time.Second}, staticTestPublisher(pool, outputDir, webDir, script))
	if err := worker.Work(t.Context(), staticJob("content_changed")); err == nil {
		t.Fatal("Work succeeded, want the missing-output failure")
	}
	if _, detail := onlyDeploy(t, pool); detail != deploy.ReasonBuildFailed {
		t.Fatalf("detail = %q, want %q", detail, deploy.ReasonBuildFailed)
	}
}

// A run that drains only tags a KindRepurge follow-up recorded repeats the
// purge of a change an earlier run lists. History shows it only if it fails.
func TestWorkerRecordsARepurgeRunAsACachePurgeHistoryShowsOnlyOnFailure(t *testing.T) {
	pool := testdb.Open(t)
	record := func(change deploy.Change) {
		t.Helper()
		tx, err := pool.Begin(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(t.Context()) }()
		if err := deploy.RecordPublicChangeTx(t.Context(), tx, []string{"media:x"}, change); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	repurge := func() { t.Helper(); record(deploy.Change{Kind: deploy.KindRepurge}) }
	var fail bool
	var purged [][]string
	worker := deploy.NewWorker(pool, deploy.Settings{Debounce: time.Millisecond}, deploy.PublisherFunc(func(_ context.Context, e deploy.PublishEvent) error {
		purged = append(purged, e.Tags)
		if fail {
			return errors.New("purge failed")
		}
		return nil
	}))

	repurge()
	if err := worker.Work(t.Context(), staticJob("content_changed")); err != nil {
		t.Fatalf("Work: %v", err)
	}
	if len(purged) != 1 || len(purged[0]) != 1 || purged[0][0] != "media:x" {
		t.Fatalf("purged = %v, want media:x once", purged)
	}
	var kind string
	if err := pool.QueryRow(t.Context(), `SELECT kind FROM deploys`).Scan(&kind); err != nil || kind != deploy.KindCachePurge {
		t.Fatalf("run kind = %q, %v; want %q", kind, err, deploy.KindCachePurge)
	}
	if runs, err := deploy.ListRuns(t.Context(), pool, 10, 0); err != nil || len(runs) != 0 {
		t.Fatalf("history = %+v, %v; want a succeeded cache purge left out", runs, err)
	}

	// Drained with the change it follows, the marker is not counted.
	record(deploy.Change{Kind: deploy.KindPublish, Summary: "Deleted file 'x.png'"})
	repurge()
	if err := worker.Work(t.Context(), staticJob("content_changed")); err != nil {
		t.Fatalf("Work: %v", err)
	}
	if run := lastRun(t, pool); run.Kind != deploy.KindPublish || run.Summary != "Deleted file 'x.png'" {
		t.Fatalf("run = %+v, want the named delete alone", run)
	}

	fail = true
	repurge()
	if err := worker.Work(t.Context(), staticJob("content_changed")); err == nil {
		t.Fatal("Work succeeded, want the purge failure")
	}
	if run := lastRun(t, pool); run.Kind != deploy.KindCachePurge || run.Status != "failed" {
		t.Fatalf("run = %+v, want a failed cache purge listed", run)
	}
}

func TestSuccessfulRetryQueuesPendingWorkWhoseJobGaveUp(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	workers := river.NewWorkers()
	river.AddWorker(workers, deploy.NewWorker(pool, deploy.Settings{Debounce: time.Hour}, deploy.PublisherFunc(func(context.Context, deploy.PublishEvent) error { return nil })))
	jobs, err := river.NewClient[pgx.Tx](riverpgxv5.New(pool), &river.Config{
		Queues: map[string]river.QueueConfig{"deploy": {MaxWorkers: 1}}, Workers: workers,
	})
	if err != nil {
		t.Fatalf("river client: %v", err)
	}
	if err := jobs.Start(ctx); err != nil {
		t.Fatalf("start river: %v", err)
	}
	t.Cleanup(func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := jobs.Stop(stopCtx); err != nil {
			t.Errorf("stop river: %v", err)
		}
	})
	retry := func() {
		t.Helper()
		inserted, err := jobs.Insert(ctx, deploy.StaticDeployArgs{Reason: "manual", Retry: &deploy.RetryRun{ID: uuid.New(), Kind: deploy.KindPublish, Summary: "Retried run 1"}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(15 * time.Second)
		for state := ""; state != "completed"; time.Sleep(20 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("retry job is %q after 15 seconds, want completed", state)
			}
			if err := pool.QueryRow(ctx, `SELECT state FROM river_job WHERE id = $1`, inserted.Job.ID).Scan(&state); err != nil {
				t.Fatal(err)
			}
		}
	}
	ordinary := func() (n int) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM river_job WHERE kind = 'static_deploy' AND state = 'scheduled'
			AND args->'retry' IS NULL AND NOT (args->>'address_purge')::boolean`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	retry()
	if n := ordinary(); n != 0 {
		t.Fatalf("ordinary publishes after a retry without pending work = %d, want 0", n)
	}
	// Pending work with no job of its own, as an exhausted job leaves it.
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		return deploy.RecordPublicChangeTx(ctx, tx, []string{"entry:1"}, deploy.Change{Kind: deploy.KindPublish, Summary: "Published A"})
	}); err != nil {
		t.Fatal(err)
	}
	retry()
	retry()
	if n := ordinary(); n != 1 {
		t.Fatalf("ordinary publishes after two retries with pending work = %d, want 1", n)
	}
}
