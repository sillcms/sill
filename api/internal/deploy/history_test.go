package deploy_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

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
		{"failed page", deploy.ReasonBuildFailed, "/broken/", 5 * time.Second, `printf '  ├─ /broken/'`},
		// Astro writes the error's log line straight after the unfinished page line.
		{"error on the page line", deploy.ReasonBuildFailed, "/broken/index.html", 5 * time.Second,
			`printf '12:00:00   ├─ /broken/index.html12:00:01 [ERROR] TypeError: Cannot read x'`},
		{"coloured page", deploy.ReasonBuildFailed, "", 5 * time.Second, `printf '  ├─ \033[2m/broken/\033[22m'`},
		{"relative page", deploy.ReasonBuildFailed, "", 5 * time.Second, `printf '  ├─ //evil.test/x'`},
		{"timed out", deploy.ReasonBuildTimedOut, "/slow/", 2 * time.Second, `printf '  ├─ /slow/'; sleep 30`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool := testdb.Open(t)
			webDir, outputDir := t.TempDir(), t.TempDir()
			script := writeStaticBuildScript(t, webDir, `
mkdir -p "$ASTRO_OUT_DIR"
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
			if _, detail := onlyDeploy(t, pool); detail == "" {
				t.Fatal("detail is empty, want the raw error kept for the log")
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
		deploy.NewWebhookPublisher(deploy.Settings{}))
	if err := worker.Work(t.Context(), staticJob("content_changed")); err == nil {
		t.Fatal("Work succeeded, want the publishers' errors")
	}
	// The hook failure is the first classed failure; the other has no class.
	if run := lastRun(t, pool); run.FailureReason != deploy.ReasonHookFailed || run.FailedPage != "" || run.PagesDone != nil {
		t.Fatalf("run = %+v, want the hook reason", run)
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
