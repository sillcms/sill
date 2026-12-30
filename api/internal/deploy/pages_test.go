package deploy_test

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/riverqueue/river"

	"gocms/api/internal/deploy"
	"gocms/api/internal/testdb"
)

func writeFakeWrangler(t *testing.T, dir, body string) string {
	t.Helper()
	path := filepath.Join(dir, "wrangler")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nset -eu\n"+body), 0o755); err != nil {
		t.Fatalf("write fake wrangler: %v", err)
	}
	return path
}

func writeCurrentBuild(t *testing.T, outputDir string, files map[string]string) string {
	t.Helper()
	buildDir := filepath.Join(outputDir, "builds", "20261229T120000.000000000Z-publish01")
	if err := os.MkdirAll(buildDir, 0o755); err != nil {
		t.Fatalf("make build: %v", err)
	}
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(buildDir, name), []byte(text), 0o644); err != nil {
			t.Fatalf("write build file %s: %v", name, err)
		}
	}
	if err := os.Symlink(buildDir, filepath.Join(outputDir, "current")); err != nil {
		t.Fatalf("link current: %v", err)
	}
	return buildDir
}

func pagesTestPublisher(outputDir, webDir, command string) *deploy.PagesPublisher {
	return &deploy.PagesPublisher{
		OutputDir: outputDir, WebDir: webDir, Command: command,
		AccountID: "account-1", Token: "token-1", Project: "site-one", Branch: "main",
		SiteURL: "https://site-one.pages.dev", Timeout: 5 * time.Second,
		Active: func(context.Context, deploy.RowQuerier) (bool, error) { return true, nil },
	}
}

func TestPagesPublisherUploadsCurrentBuildWithWrangler(t *testing.T) {
	outputDir := t.TempDir()
	webDir := t.TempDir()
	logDir := t.TempDir()
	buildDir := writeCurrentBuild(t, outputDir, map[string]string{
		"index.html": "<h1>ok</h1>", "_headers": "/*\n  X-Test: yes\n", "_redirects": "/old /new 301\n",
	})
	argsLog := filepath.Join(logDir, "args")
	envLog := filepath.Join(logDir, "env")
	command := writeFakeWrangler(t, logDir, `
printf '%s\n' "$*" > `+argsLog+`
env | sort > `+envLog+`
printf '%s\n' '{"type":"pages-deploy","version":1,"pages_project":"site-one","deployment_id":"d1","url":"https://site-one.pages.dev"}' >> "$WRANGLER_OUTPUT_FILE_PATH"
`)

	publisher := pagesTestPublisher(outputDir, webDir, command)
	if err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"}); err != nil {
		t.Fatalf("Publish: %v", err)
	}

	args, err := os.ReadFile(argsLog)
	if err != nil {
		t.Fatalf("read args: %v", err)
	}
	current, err := filepath.EvalSymlinks(filepath.Join(outputDir, "current"))
	if err != nil {
		t.Fatalf("resolve current: %v", err)
	}
	if current != buildDir && !strings.HasSuffix(current, buildDir) {
		t.Fatalf("test setup current = %q, want %q", current, buildDir)
	}
	wantArgs := "pages deploy " + current + " --project-name site-one --branch main\n"
	if string(args) != wantArgs {
		t.Fatalf("wrangler args = %q, want %q", args, wantArgs)
	}
	envText, err := os.ReadFile(envLog)
	if err != nil {
		t.Fatalf("read env: %v", err)
	}
	env := string(envText)
	for _, want := range []string{"CLOUDFLARE_ACCOUNT_ID=account-1", "CLOUDFLARE_API_TOKEN=token-1", "WRANGLER_SEND_METRICS=false", "CI=true"} {
		if !strings.Contains(env, want+"\n") {
			t.Errorf("upload environment misses %s; environment:\n%s", want, env)
		}
	}
	for _, unwanted := range []string{"DATABASE_URL=", "DEPLOY_HOOK_SECRET=", "CLOUDFLARE_PAGES_PROJECT="} {
		if strings.Contains(env, unwanted) {
			t.Errorf("upload environment contains %s; environment:\n%s", unwanted, env)
		}
	}
	if !strings.Contains(env, "WRANGLER_OUTPUT_FILE_PATH=") {
		t.Errorf("upload environment misses WRANGLER_OUTPUT_FILE_PATH; environment:\n%s", env)
	}
}

func TestPagesPublisherRecordsASuccessfulUpload(t *testing.T) {
	outputDir := t.TempDir()
	webDir := t.TempDir()
	logDir := t.TempDir()
	writeCurrentBuild(t, outputDir, map[string]string{"index.html": "<h1>ok</h1>"})
	command := writeFakeWrangler(t, logDir, `
printf '%s\n' '{"type":"pages-deploy","version":1,"pages_project":"site-one","deployment_id":"d1","url":"https://abc123.site-one.pages.dev"}' >> "$WRANGLER_OUTPUT_FILE_PATH"
printf '%s\n' '{"type":"pages-deploy-detailed","version":1,"pages_project":"site-one","deployment_id":"d1","url":"https://abc123.site-one.pages.dev","alias":"https://site-one.pages.dev"}' >> "$WRANGLER_OUTPUT_FILE_PATH"
`)

	publisher := pagesTestPublisher(outputDir, webDir, command)
	if err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"}); err != nil {
		t.Fatalf("Publish: %v", err)
	}

	state, err := deploy.ReadPagesState(outputDir, "site-one")
	if err != nil {
		t.Fatalf("ReadPagesState: %v", err)
	}
	if state.URL != "https://site-one.pages.dev" {
		t.Fatalf("state URL = %q, want https://site-one.pages.dev", state.URL)
	}
	if state.UploadedAt == nil {
		t.Fatal("state UploadedAt = nil, want the upload time")
	}
	if state.Failure != "" {
		t.Fatalf("state Failure = %q, want empty", state.Failure)
	}
}

func TestPagesPublisherRefusesAFileOverThePagesLimit(t *testing.T) {
	outputDir := t.TempDir()
	webDir := t.TempDir()
	logDir := t.TempDir()
	buildDir := writeCurrentBuild(t, outputDir, map[string]string{"index.html": "<h1>ok</h1>"})
	big := filepath.Join(buildDir, "big.bin")
	file, err := os.Create(big)
	if err != nil {
		t.Fatalf("create big file: %v", err)
	}
	if err := file.Truncate(25*1024*1024 + 1); err != nil {
		_ = file.Close()
		t.Fatalf("size big file: %v", err)
	}
	if err := file.Close(); err != nil {
		t.Fatalf("close big file: %v", err)
	}
	argsLog := filepath.Join(logDir, "args")
	command := writeFakeWrangler(t, logDir, `printf '%s\n' "$*" > `+argsLog+`
printf '%s\n' '{"type":"pages-deploy","version":1,"url":"https://d.site-one.pages.dev"}' >> "$WRANGLER_OUTPUT_FILE_PATH"
`)

	publisher := pagesTestPublisher(outputDir, webDir, command)
	err = publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"})
	if err == nil || !strings.Contains(err.Error(), "big.bin") || !strings.Contains(err.Error(), "25 MiB") {
		t.Fatalf("Publish error = %v, want big.bin named with the 25 MiB limit", err)
	}
	if _, statErr := os.Stat(argsLog); !os.IsNotExist(statErr) {
		t.Fatalf("wrangler ran for an oversized file; stat error = %v", statErr)
	}
}

func TestPagesPublisherRefusesABuildOverThePagesFileLimit(t *testing.T) {
	outputDir := t.TempDir()
	webDir := t.TempDir()
	logDir := t.TempDir()
	buildDir := writeCurrentBuild(t, outputDir, map[string]string{"index.html": "<h1>ok</h1>"})
	manyDir := filepath.Join(buildDir, "many")
	if err := os.Mkdir(manyDir, 0o755); err != nil {
		t.Fatalf("make many dir: %v", err)
	}
	for i := 0; i < 20000; i++ {
		name := filepath.Join(manyDir, fmt.Sprintf("%05d.txt", i))
		if err := os.WriteFile(name, []byte("x"), 0o644); err != nil {
			t.Fatalf("write file %d: %v", i, err)
		}
	}
	argsLog := filepath.Join(logDir, "args")
	command := writeFakeWrangler(t, logDir, `printf '%s\n' "$*" > `+argsLog+`
printf '%s\n' '{"type":"pages-deploy","version":1,"url":"https://d.site-one.pages.dev"}' >> "$WRANGLER_OUTPUT_FILE_PATH"
`)

	publisher := pagesTestPublisher(outputDir, webDir, command)
	err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"})
	if err == nil || !strings.Contains(err.Error(), filepath.Join("many", "19999.txt")) || !strings.Contains(err.Error(), "20,000 file limit") {
		t.Fatalf("Publish error = %v, want many/19999.txt named with the 20,000 file limit", err)
	}
	if _, statErr := os.Stat(argsLog); !os.IsNotExist(statErr) {
		t.Fatalf("wrangler ran for a build over the file limit; stat error = %v", statErr)
	}
}

func TestPagesPublisherRecordsAMissingProjectFailure(t *testing.T) {
	outputDir := t.TempDir()
	webDir := t.TempDir()
	logDir := t.TempDir()
	writeCurrentBuild(t, outputDir, map[string]string{"index.html": "<h1>ok</h1>"})
	command := writeFakeWrangler(t, logDir, `
printf '%s\n' '{"type":"command-failed","version":1,"message":"The Pages project \"site-one\" does not exist. token-1 account-1"}' >> "$WRANGLER_OUTPUT_FILE_PATH"
exit 1
`)

	publisher := pagesTestPublisher(outputDir, webDir, command)
	err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"})
	if err == nil {
		t.Fatal("Publish error = nil, want the missing project failure")
	}
	if strings.Contains(err.Error(), "token-1") || strings.Contains(err.Error(), "account-1") {
		t.Fatalf("Publish error carries raw upload output: %v", err)
	}
	state, stateErr := deploy.ReadPagesState(outputDir, "site-one")
	if stateErr != nil {
		t.Fatalf("ReadPagesState: %v", stateErr)
	}
	want := "The Cloudflare Pages project does not exist; create it with `wrangler pages project create`."
	if state.Failure != want {
		t.Fatalf("state Failure = %q, want %q", state.Failure, want)
	}
}

func TestPagesPublisherUploadsOnlyInStaticMode(t *testing.T) {
	outputDir := t.TempDir()
	webDir := t.TempDir()
	logDir := t.TempDir()
	writeCurrentBuild(t, outputDir, map[string]string{"index.html": "<h1>ok</h1>"})
	argsLog := filepath.Join(logDir, "args")
	command := writeFakeWrangler(t, logDir, `printf '%s\n' "$*" > `+argsLog+`
printf '%s\n' '{"type":"pages-deploy","version":1,"url":"https://d.site-one.pages.dev"}' >> "$WRANGLER_OUTPUT_FILE_PATH"
`)

	publisher := pagesTestPublisher(outputDir, webDir, command)
	publisher.Active = func(context.Context, deploy.RowQuerier) (bool, error) { return false, nil }
	if err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"}); err != nil {
		t.Fatalf("Publish in live mode: %v", err)
	}
	if _, err := os.Stat(argsLog); !os.IsNotExist(err) {
		t.Fatalf("wrangler ran in live mode; stat error = %v", err)
	}
}

func TestWorkerDoesNotUploadToPagesWhenTheStaticBuildFails(t *testing.T) {
	pool := testdb.Open(t)
	outputDir := t.TempDir()
	webDir := t.TempDir()
	logDir := t.TempDir()
	writeCurrentBuild(t, outputDir, map[string]string{"index.html": "<h1>old</h1>"})
	buildScript := writeStaticBuildScript(t, webDir, `exit 1`)
	argsLog := filepath.Join(logDir, "args")
	wrangler := writeFakeWrangler(t, logDir, `printf '%s\n' "$*" > `+argsLog+`
printf '%s\n' '{"type":"pages-deploy","version":1,"url":"https://d.site-one.pages.dev"}' >> "$WRANGLER_OUTPUT_FILE_PATH"
`)
	staticPublisher := staticTestPublisher(pool, outputDir, webDir, buildScript)
	pagesPublisher := pagesTestPublisher(outputDir, webDir, wrangler)
	worker := deploy.NewWorker(pool, deploy.Settings{Debounce: time.Millisecond}, staticPublisher, pagesPublisher)

	if err := worker.Work(t.Context(), staticJob("manual")); err == nil {
		t.Fatal("Work error = nil, want the static build failure")
	}
	if _, err := os.Stat(argsLog); !os.IsNotExist(err) {
		t.Fatalf("wrangler ran after the static build failed; stat error = %v", err)
	}
}

func TestWorkerRetriesAPagesUploadWithoutBuildingAgain(t *testing.T) {
	pool := testdb.Open(t)
	outputDir := t.TempDir()
	webDir := t.TempDir()
	logDir := t.TempDir()
	buildCountFile := filepath.Join(logDir, "build-count")
	buildScript := writeStaticBuildScript(t, webDir, `
count=0
if [ -f `+staticShellQuote(buildCountFile)+` ]; then count=$(cat `+staticShellQuote(buildCountFile)+`); fi
count=$((count + 1))
printf '%s' "$count" > `+staticShellQuote(buildCountFile)+`
mkdir -p "$ASTRO_OUT_DIR"
printf '<h1>build %s</h1>' "$count" > "$ASTRO_OUT_DIR/index.html"
`)
	failFlag := filepath.Join(logDir, "fail-once")
	argsLog := filepath.Join(logDir, "args")
	wrangler := writeFakeWrangler(t, logDir, `
printf '%s\n' "$*" >> `+argsLog+`
if [ ! -f `+staticShellQuote(failFlag)+` ]; then
  touch `+staticShellQuote(failFlag)+`
  printf '%s\n' '{"type":"command-failed","version":1,"message":"network unreachable token-1"}' >> "$WRANGLER_OUTPUT_FILE_PATH"
  exit 1
fi
printf '%s\n' '{"type":"pages-deploy","version":1,"pages_project":"site-one","deployment_id":"d1","url":"https://d.site-one.pages.dev"}' >> "$WRANGLER_OUTPUT_FILE_PATH"
`)
	staticPublisher := staticTestPublisher(pool, outputDir, webDir, buildScript)
	pagesPublisher := pagesTestPublisher(outputDir, webDir, wrangler)
	worker := deploy.NewWorker(pool, deploy.Settings{Debounce: time.Millisecond}, staticPublisher, pagesPublisher)

	if err := worker.Work(t.Context(), staticJob("manual")); err == nil {
		t.Fatal("first Work error = nil, want the upload failure")
	}
	first := lastRun(t, pool)
	if first.Status != "failed" || first.FailureReason != "The Cloudflare Pages upload failed; the server log has the details." {
		t.Fatalf("first run = %+v, want the fixed Pages upload failure", first)
	}
	if first.PagesDone == nil {
		t.Fatalf("first run PagesDone = nil, want the completed static build count")
	}

	retryJob := staticJob("manual")
	retryJob.Args.Retry = &deploy.RetryRun{ID: uuid.New(), Of: first.ID, Kind: deploy.KindRepublish, Summary: "Retried run"}
	if err := worker.Work(t.Context(), retryJob); err != nil {
		t.Fatalf("retry Work: %v", err)
	}
	buildCount, err := os.ReadFile(buildCountFile)
	if err != nil {
		t.Fatalf("read build count: %v", err)
	}
	if string(buildCount) != "1" {
		t.Fatalf("static builds after the retry = %s, want 1", buildCount)
	}
	args, err := os.ReadFile(argsLog)
	if err != nil {
		t.Fatalf("read wrangler args: %v", err)
	}
	if lines := strings.Count(string(args), "\n"); lines != 2 {
		t.Fatalf("wrangler invocations = %d, want the first failure and the retry", lines)
	}
	second := lastRun(t, pool)
	if second.Status != "succeeded" || second.Kind != deploy.KindRepublish {
		t.Fatalf("retry run = %+v, want a succeeded republish", second)
	}
}

func TestWorkerRebuildsARetryForAnotherPagesProject(t *testing.T) {
	pool := testdb.Open(t)
	outputDir := t.TempDir()
	webDir := t.TempDir()
	logDir := t.TempDir()
	buildCountFile := filepath.Join(logDir, "build-count")
	buildScript := writeStaticBuildScript(t, webDir, `
count=0
if [ -f `+staticShellQuote(buildCountFile)+` ]; then count=$(cat `+staticShellQuote(buildCountFile)+`); fi
count=$((count + 1))
printf '%s' "$count" > `+staticShellQuote(buildCountFile)+`
mkdir -p "$ASTRO_OUT_DIR"
printf '<h1>build %s</h1>' "$count" > "$ASTRO_OUT_DIR/index.html"
`)
	wrangler := writeFakeWrangler(t, logDir, `
printf '%s\n' '{"type":"command-failed","version":1,"message":"network unreachable"}' >> "$WRANGLER_OUTPUT_FILE_PATH"
exit 1
`)
	staticPublisher := staticTestPublisher(pool, outputDir, webDir, buildScript)
	pagesPublisher := pagesTestPublisher(outputDir, webDir, wrangler)
	worker := deploy.NewWorker(pool, deploy.Settings{Debounce: time.Millisecond}, staticPublisher, pagesPublisher)

	if err := worker.Work(t.Context(), staticJob("manual")); err == nil {
		t.Fatal("first Work error = nil, want the upload failure")
	}
	first := lastRun(t, pool)
	pagesPublisher.Project = "site-two"
	retryJob := staticJob("manual")
	retryJob.Args.Retry = &deploy.RetryRun{ID: uuid.New(), Of: first.ID, Kind: deploy.KindRepublish, Summary: "Retried run"}
	if err := worker.Work(t.Context(), retryJob); err == nil {
		t.Fatal("retry Work error = nil, want the upload failure")
	}

	buildCount, err := os.ReadFile(buildCountFile)
	if err != nil {
		t.Fatalf("read build count: %v", err)
	}
	if string(buildCount) != "2" {
		t.Fatalf("static builds after the project changed = %s, want 2", buildCount)
	}
}

func TestWorkerRebuildsARetryForAnotherSiteURL(t *testing.T) {
	pool := testdb.Open(t)
	outputDir := t.TempDir()
	webDir := t.TempDir()
	logDir := t.TempDir()
	buildCountFile := filepath.Join(logDir, "build-count")
	buildScript := writeStaticBuildScript(t, webDir, `
count=0
if [ -f `+staticShellQuote(buildCountFile)+` ]; then count=$(cat `+staticShellQuote(buildCountFile)+`); fi
count=$((count + 1))
printf '%s' "$count" > `+staticShellQuote(buildCountFile)+`
mkdir -p "$ASTRO_OUT_DIR"
printf '<h1>build %s</h1>' "$count" > "$ASTRO_OUT_DIR/index.html"
`)
	wrangler := writeFakeWrangler(t, logDir, `
printf '%s\n' '{"type":"command-failed","version":1,"message":"network unreachable"}' >> "$WRANGLER_OUTPUT_FILE_PATH"
exit 1
`)
	staticPublisher := staticTestPublisher(pool, outputDir, webDir, buildScript)
	pagesPublisher := pagesTestPublisher(outputDir, webDir, wrangler)
	worker := deploy.NewWorker(pool, deploy.Settings{Debounce: time.Millisecond}, staticPublisher, pagesPublisher)

	if err := worker.Work(t.Context(), staticJob("manual")); err == nil {
		t.Fatal("first Work error = nil, want the upload failure")
	}
	first := lastRun(t, pool)
	pagesPublisher.SiteURL = "https://site-two.pages.dev"
	retryJob := staticJob("manual")
	retryJob.Args.Retry = &deploy.RetryRun{ID: uuid.New(), Of: first.ID, Kind: deploy.KindRepublish, Summary: "Retried run"}
	if err := worker.Work(t.Context(), retryJob); err == nil {
		t.Fatal("retry Work error = nil, want the upload failure")
	}

	buildCount, err := os.ReadFile(buildCountFile)
	if err != nil {
		t.Fatalf("read build count: %v", err)
	}
	if string(buildCount) != "2" {
		t.Fatalf("static builds after SITE_URL changed = %s, want 2", buildCount)
	}
}

func TestPagesPublisherLogsUploadOutputWithoutCredentials(t *testing.T) {
	outputDir := t.TempDir()
	webDir := t.TempDir()
	logDir := t.TempDir()
	writeCurrentBuild(t, outputDir, map[string]string{"index.html": "<h1>ok</h1>"})
	command := writeFakeWrangler(t, logDir, `
printf '%s\n' 'upload failed for token-1 in account-1' >&2
printf '%s\n' '{"type":"command-failed","version":1,"message":"upload failed"}' >> "$WRANGLER_OUTPUT_FILE_PATH"
exit 1
`)
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	publisher := pagesTestPublisher(outputDir, webDir, command)
	if err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"}); err == nil {
		t.Fatal("Publish error = nil, want the upload failure")
	}
	text := logs.String()
	if !strings.Contains(text, "upload failed for") {
		t.Fatalf("server log misses the scrubbed upload output:\n%s", text)
	}
	if strings.Contains(text, "token-1") || strings.Contains(text, "account-1") {
		t.Fatalf("server log carries upload credentials:\n%s", text)
	}
}

func TestPagesPublisherTimesOutTheUploadProcessGroup(t *testing.T) {
	outputDir := t.TempDir()
	webDir := t.TempDir()
	logDir := t.TempDir()
	writeCurrentBuild(t, outputDir, map[string]string{"index.html": "<h1>ok</h1>"})
	command := writeFakeWrangler(t, logDir, "sleep 5\n")

	publisher := pagesTestPublisher(outputDir, webDir, command)
	publisher.Timeout = 50 * time.Millisecond
	started := time.Now()
	err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"})
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("Publish error = %v, want a timeout", err)
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("Publish took %s, want the upload process group killed", elapsed)
	}
	state, stateErr := deploy.ReadPagesState(outputDir, "site-one")
	if stateErr != nil {
		t.Fatalf("ReadPagesState: %v", stateErr)
	}
	want := "The Cloudflare Pages upload took longer than the upload timeout."
	if state.Failure != want {
		t.Fatalf("state Failure = %q, want %q", state.Failure, want)
	}
}

func TestPagesPublisherRecordsANotSignedInFailure(t *testing.T) {
	outputDir := t.TempDir()
	webDir := t.TempDir()
	logDir := t.TempDir()
	writeCurrentBuild(t, outputDir, map[string]string{"index.html": "<h1>ok</h1>"})
	command := writeFakeWrangler(t, logDir, `
printf '%s\n' '{"type":"command-failed","version":1,"message":"In a non-interactive environment, it is necessary to set a CLOUDFLARE_API_TOKEN environment variable"}' >> "$WRANGLER_OUTPUT_FILE_PATH"
exit 1
`)

	publisher := pagesTestPublisher(outputDir, webDir, command)
	if err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"}); err == nil {
		t.Fatal("Publish error = nil, want the sign-in failure")
	}
	state, err := deploy.ReadPagesState(outputDir, "site-one")
	if err != nil {
		t.Fatalf("ReadPagesState: %v", err)
	}
	want := "The Cloudflare Pages upload is not signed in."
	if state.Failure != want {
		t.Fatalf("state Failure = %q, want %q", state.Failure, want)
	}
}

// The failure lines are what Wrangler 4.175.0 wrote for made-up tokens against Cloudflare's API.
func TestPagesPublisherRecordsARefusedToken(t *testing.T) {
	for name, line := range map[string]string{
		"unknown token":   `{"type":"command-failed","version":1,"code":9109,"message":"A request to the Cloudflare API (/accounts) failed.","timestamp":"2026-12-30T04:33:58.354Z"}`,
		"malformed token": `{"type":"command-failed","version":1,"code":6003,"message":"A request to the Cloudflare API (/user/tokens/verify) failed.","timestamp":"2026-12-30T04:33:57.763Z"}`,
	} {
		t.Run(name, func(t *testing.T) {
			outputDir := t.TempDir()
			writeCurrentBuild(t, outputDir, map[string]string{"index.html": "<h1>ok</h1>"})
			command := writeFakeWrangler(t, t.TempDir(), "printf '%s\\n' '"+line+"' >> \"$WRANGLER_OUTPUT_FILE_PATH\"\nexit 1\n")

			publisher := pagesTestPublisher(outputDir, t.TempDir(), command)
			if err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"}); err == nil {
				t.Fatal("Publish error = nil, want the refused token failure")
			}
			state, err := deploy.ReadPagesState(outputDir, "site-one")
			if err != nil {
				t.Fatalf("ReadPagesState: %v", err)
			}
			want := "Cloudflare refused the API token; check the token, its Cloudflare Pages permission and the account ID."
			if state.Failure != want {
				t.Fatalf("state Failure = %q, want %q", state.Failure, want)
			}
		})
	}
}

func TestPagesPublisherResolvesWranglerBeforeEnteringWebDir(t *testing.T) {
	root := t.TempDir()
	webDir := filepath.Join(root, "web")
	binDir := filepath.Join(webDir, "node_modules", ".bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatalf("make wrangler bin dir: %v", err)
	}
	outputDir := t.TempDir()
	writeCurrentBuild(t, outputDir, map[string]string{"index.html": "<h1>ok</h1>"})
	argsLog := filepath.Join(root, "args")
	command := writeFakeWrangler(t, binDir, `
printf '%s\n' "$*" > `+argsLog+`
printf '%s\n' '{"type":"pages-deploy","version":1,"pages_project":"site-one","deployment_id":"d1","url":"https://abc123.site-one.pages.dev"}' >> "$WRANGLER_OUTPUT_FILE_PATH"
`)
	if command != filepath.Join(binDir, "wrangler") {
		t.Fatalf("test wrangler = %q, want the pinned binary path", command)
	}
	t.Chdir(root)

	publisher := pagesTestPublisher(outputDir, "./web", "")
	if err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"}); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	if _, err := os.Stat(argsLog); err != nil {
		t.Fatalf("wrangler did not run: %v", err)
	}
}

func TestPagesPublisherRecordsTheProjectAddressFromWrangler(t *testing.T) {
	for name, tt := range map[string]struct {
		deploymentURL string
		want          string
	}{
		"suffixed project": {deploymentURL: "https://abc123.site-one-x7k.pages.dev", want: "https://site-one-x7k.pages.dev"},
		"outside pages":    {deploymentURL: "https://abc123.example.com", want: ""},
		"plain http":       {deploymentURL: "http://abc123.site-one-x7k.pages.dev", want: ""},
	} {
		t.Run(name, func(t *testing.T) {
			outputDir := t.TempDir()
			webDir := t.TempDir()
			logDir := t.TempDir()
			writeCurrentBuild(t, outputDir, map[string]string{"index.html": "<h1>ok</h1>"})
			command := writeFakeWrangler(t, logDir, fmt.Sprintf(`
printf '%%s\n' '{"type":"pages-deploy","version":1,"pages_project":"site-one","deployment_id":"d1","url":%q}' >> "$WRANGLER_OUTPUT_FILE_PATH"
`, tt.deploymentURL))

			publisher := pagesTestPublisher(outputDir, webDir, command)
			if err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"}); err != nil {
				t.Fatalf("Publish: %v", err)
			}
			state, err := deploy.ReadPagesState(outputDir, "site-one")
			if err != nil {
				t.Fatalf("ReadPagesState: %v", err)
			}
			if state.URL != tt.want {
				t.Fatalf("state URL = %q, want %q", state.URL, tt.want)
			}
			if state.UploadedAt == nil || state.Failure != "" {
				t.Fatalf("state = %+v, want a successful upload", state)
			}
		})
	}
}

func TestPagesPublisherRecordsAFilesystemErrorAsADeployFailure(t *testing.T) {
	outputDir := t.TempDir()
	webDir := t.TempDir()
	logDir := t.TempDir()
	buildDir := writeCurrentBuild(t, outputDir, map[string]string{"index.html": "<h1>ok</h1>"})
	unreadable := filepath.Join(buildDir, "unreadable")
	if err := os.Mkdir(unreadable, 0o755); err != nil {
		t.Fatalf("make unreadable dir: %v", err)
	}
	if err := os.Chmod(unreadable, 0); err != nil {
		t.Fatalf("chmod unreadable dir: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(unreadable, 0o755) })
	if _, err := os.ReadDir(unreadable); err == nil {
		t.Skip("the test user can still read a permissionless directory")
	}
	command := writeFakeWrangler(t, logDir, `
printf '%s\n' '{"type":"pages-deploy","version":1,"url":"https://abc123.site-one.pages.dev"}' >> "$WRANGLER_OUTPUT_FILE_PATH"
`)

	publisher := pagesTestPublisher(outputDir, webDir, command)
	if err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"}); err == nil {
		t.Fatal("Publish error = nil, want the filesystem failure")
	}
	state, err := deploy.ReadPagesState(outputDir, "site-one")
	if err != nil {
		t.Fatalf("ReadPagesState: %v", err)
	}
	want := "The deploy failed; the server log has the details."
	if state.Failure != want {
		t.Fatalf("state Failure = %q, want %q", state.Failure, want)
	}
}

func TestWorkerUpdatesTheFailedPagesRunSoASecondRetryReusesTheBuild(t *testing.T) {
	pool := testdb.Open(t)
	outputDir := t.TempDir()
	webDir := t.TempDir()
	logDir := t.TempDir()
	buildCountFile := filepath.Join(logDir, "build-count")
	buildScript := writeStaticBuildScript(t, webDir, `
count=0
if [ -f `+staticShellQuote(buildCountFile)+` ]; then count=$(cat `+staticShellQuote(buildCountFile)+`); fi
count=$((count + 1))
printf '%s' "$count" > `+staticShellQuote(buildCountFile)+`
mkdir -p "$ASTRO_OUT_DIR"
printf '<h1>build %s</h1>' "$count" > "$ASTRO_OUT_DIR/index.html"
`)
	argsLog := filepath.Join(logDir, "args")
	wrangler := writeFakeWrangler(t, logDir, `
printf '%s\n' "$*" >> `+argsLog+`
printf '%s\n' '{"type":"command-failed","version":1,"message":"network unreachable"}' >> "$WRANGLER_OUTPUT_FILE_PATH"
exit 1
`)
	staticPublisher := staticTestPublisher(pool, outputDir, webDir, buildScript)
	pagesPublisher := pagesTestPublisher(outputDir, webDir, wrangler)
	worker := deploy.NewWorker(pool, deploy.Settings{Debounce: time.Millisecond}, staticPublisher, pagesPublisher)

	if err := worker.Work(t.Context(), staticJob("manual")); err == nil {
		t.Fatal("first Work error = nil, want the upload failure")
	}
	first := lastRun(t, pool)
	retryOf := func(run deploy.Run) *river.Job[deploy.StaticDeployArgs] {
		t.Helper()
		job := staticJob("manual")
		job.Args.Retry = &deploy.RetryRun{ID: uuid.New(), Of: run.ID, Kind: deploy.KindRepublish, Summary: "Retried run"}
		return job
	}
	if err := worker.Work(t.Context(), retryOf(first)); err == nil {
		t.Fatal("first retry Work error = nil, want the upload failure")
	}
	second := lastRun(t, pool)
	if err := worker.Work(t.Context(), retryOf(second)); err == nil {
		t.Fatal("second retry Work error = nil, want the upload failure")
	}

	buildCount, err := os.ReadFile(buildCountFile)
	if err != nil {
		t.Fatalf("read build count: %v", err)
	}
	if string(buildCount) != "1" {
		t.Fatalf("static builds after two failed upload retries = %s, want 1", buildCount)
	}
	args, err := os.ReadFile(argsLog)
	if err != nil {
		t.Fatalf("read wrangler args: %v", err)
	}
	if lines := strings.Count(string(args), "\n"); lines != 3 {
		t.Fatalf("wrangler invocations = %d, want the first failure and both retries", lines)
	}
}

func TestPagesPublisherLeavesNoPartOfTheTokenWhereOutputIsCut(t *testing.T) {
	outputDir := t.TempDir()
	writeCurrentBuild(t, outputDir, map[string]string{"index.html": "<h1>ok</h1>"})
	// 65,500 bytes, then the token over the 64 KiB mark.
	command := writeFakeWrangler(t, t.TempDir(), `
awk 'BEGIN { for (i = 0; i < 655; i++) printf "%099d\n", 0 }' >&2
printf '%s' "$CLOUDFLARE_API_TOKEN" >&2
exit 1
`)
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	publisher := pagesTestPublisher(outputDir, t.TempDir(), command)
	publisher.Token = "QzXv-made-up-token-of-forty-characters-1"
	if err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"}); err == nil {
		t.Fatal("Publish error = nil, want the upload failure")
	}
	text := logs.String()
	if !strings.Contains(text, "000000") {
		t.Fatalf("server log misses the upload output:\n%.500s", text)
	}
	if strings.Contains(text, "QzXv") {
		t.Fatalf("server log carries part of the token: %q", text[strings.Index(text, "QzXv"):])
	}
}

func TestPagesPublisherGivesWranglerItsResultFileInAPrivateDirectory(t *testing.T) {
	outputDir := t.TempDir()
	logDir := t.TempDir()
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	writeCurrentBuild(t, outputDir, map[string]string{"index.html": "<h1>ok</h1>"})
	dirLog := filepath.Join(logDir, "dir")
	modeLog := filepath.Join(logDir, "mode")
	command := writeFakeWrangler(t, logDir, `
dir=$(dirname "$WRANGLER_OUTPUT_FILE_PATH")
printf '%s' "$dir" > `+dirLog+`
ls -ld "$dir" | cut -c1-10 > `+modeLog+`
printf '%s\n' '{"type":"pages-deploy","version":1,"url":"https://d.site-one.pages.dev"}' >> "$WRANGLER_OUTPUT_FILE_PATH"
`)

	publisher := pagesTestPublisher(outputDir, t.TempDir(), command)
	if err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"}); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	mode, err := os.ReadFile(modeLog)
	if err != nil {
		t.Fatalf("read mode: %v", err)
	}
	dir, err := os.ReadFile(dirLog)
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	if string(mode) != "drwx------\n" || filepath.Clean(string(dir)) == filepath.Clean(tmp) {
		t.Fatalf("result file directory = %s with mode %q, want a directory of its own with drwx------", dir, mode)
	}
	if left, err := os.ReadDir(tmp); err != nil || len(left) != 0 {
		t.Fatalf("temporary directory after the upload holds %v, %v; want nothing", left, err)
	}
}

func TestPagesPublisherKeepsTheCheckoutsCommitFromWrangler(t *testing.T) {
	outputDir := t.TempDir()
	logDir := t.TempDir()
	webDir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", webDir).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	writeCurrentBuild(t, outputDir, map[string]string{"index.html": "<h1>ok</h1>"})
	gitLog := filepath.Join(logDir, "git")
	command := writeFakeWrangler(t, logDir, `
if git rev-parse --is-inside-work-tree >/dev/null 2>&1; then echo checkout; else echo "no checkout"; fi > `+gitLog+`
printf '%s\n' '{"type":"pages-deploy","version":1,"url":"https://d.site-one.pages.dev"}' >> "$WRANGLER_OUTPUT_FILE_PATH"
`)

	publisher := pagesTestPublisher(outputDir, webDir, command)
	if err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"}); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	got, err := os.ReadFile(gitLog)
	if err != nil {
		t.Fatalf("read git result: %v", err)
	}
	if string(got) != "no checkout\n" {
		t.Fatalf("git in the upload saw %q, want no checkout", got)
	}
}

// Wrangler 4.175.0 writes errors to standard error and, after some of them,
// a report of the signed-in account to standard output.
func TestPagesPublisherLogsOnlyTheErrorsOfAFailedUpload(t *testing.T) {
	outputDir := t.TempDir()
	writeCurrentBuild(t, outputDir, map[string]string{"index.html": "<h1>ok</h1>"})
	command := writeFakeWrangler(t, t.TempDir(), `
printf '%s\n' 'A request to the Cloudflare API failed. Authentication error [code: 10000]' >&2
printf '%s\n' 'Getting User settings...'
printf '%s\n' 'You are logged in with an User API Token, associated with the email owner@example.test.'
printf '%s\n' '| Other Company | 0123456789abcdef |'
exit 1
`)
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	publisher := pagesTestPublisher(outputDir, t.TempDir(), command)
	if err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"}); err == nil {
		t.Fatal("Publish error = nil, want the upload failure")
	}
	text := logs.String()
	if !strings.Contains(text, "Authentication error [code: 10000]") {
		t.Fatalf("server log misses the error:\n%s", text)
	}
	for _, private := range []string{"owner@example.test", "Other Company", "0123456789abcdef"} {
		if strings.Contains(text, private) {
			t.Fatalf("server log carries the account report (%q):\n%s", private, text)
		}
	}
}

func TestPagesPublisherKeepsWranglersCacheInThePrivateDirectory(t *testing.T) {
	outputDir := t.TempDir()
	logDir := t.TempDir()
	writeCurrentBuild(t, outputDir, map[string]string{"index.html": "<h1>ok</h1>"})
	cacheLog := filepath.Join(logDir, "cache")
	resultLog := filepath.Join(logDir, "result")
	command := writeFakeWrangler(t, logDir, `
printf '%s' "$WRANGLER_CACHE_DIR" > `+cacheLog+`
dirname "$WRANGLER_OUTPUT_FILE_PATH" | tr -d '\n' > `+resultLog+`
printf '%s\n' '{"type":"pages-deploy","version":1,"url":"https://d.site-one.pages.dev"}' >> "$WRANGLER_OUTPUT_FILE_PATH"
`)

	publisher := pagesTestPublisher(outputDir, t.TempDir(), command)
	if err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"}); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	cache, err := os.ReadFile(cacheLog)
	if err != nil {
		t.Fatalf("read cache directory: %v", err)
	}
	result, err := os.ReadFile(resultLog)
	if err != nil {
		t.Fatalf("read result directory: %v", err)
	}
	if filepath.Dir(string(cache)) != string(result) {
		t.Fatalf("WRANGLER_CACHE_DIR = %q, want a directory inside %s", cache, result)
	}
}

func TestPagesPublisherTellsWranglerToWriteNoLogFile(t *testing.T) {
	outputDir := t.TempDir()
	logDir := t.TempDir()
	writeCurrentBuild(t, outputDir, map[string]string{"index.html": "<h1>ok</h1>"})
	settingLog := filepath.Join(logDir, "write-logs")
	command := writeFakeWrangler(t, logDir, `
printf '%s' "$WRANGLER_WRITE_LOGS" > `+settingLog+`
printf '%s\n' '{"type":"pages-deploy","version":1,"url":"https://d.site-one.pages.dev"}' >> "$WRANGLER_OUTPUT_FILE_PATH"
`)

	publisher := pagesTestPublisher(outputDir, t.TempDir(), command)
	if err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"}); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	got, err := os.ReadFile(settingLog)
	if err != nil {
		t.Fatalf("read setting: %v", err)
	}
	if string(got) != "false" {
		t.Fatalf("WRANGLER_WRITE_LOGS = %q, want false", got)
	}
}

func TestPagesPublisherKeepsTheEndOfFullOutputWithoutASecret(t *testing.T) {
	outputDir := t.TempDir()
	writeCurrentBuild(t, outputDir, map[string]string{"index.html": "<h1>ok</h1>"})
	// 65,500 bytes, then 36 more: exactly 64 KiB.
	command := writeFakeWrangler(t, t.TempDir(), `
awk 'BEGIN { for (i = 0; i < 655; i++) printf "%099d\n", 0 }' >&2
printf '%s' 'last error: Authentication error 101' >&2
exit 1
`)
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	publisher := pagesTestPublisher(outputDir, t.TempDir(), command)
	publisher.Token = "QzXv-made-up-token-of-forty-characters-1"
	if err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"}); err == nil {
		t.Fatal("Publish error = nil, want the upload failure")
	}
	text := logs.String()
	if !strings.Contains(text, "last error: Authentication error 101") {
		t.Fatalf("server log misses the end of the upload output: %q", text[max(0, len(text)-200):])
	}
}

func TestPagesPublisherLeavesNoPartOfTheAccountIDWhereOutputIsCut(t *testing.T) {
	outputDir := t.TempDir()
	writeCurrentBuild(t, outputDir, map[string]string{"index.html": "<h1>ok</h1>"})
	// 65,520 bytes, then the account id over the 64 KiB mark.
	command := writeFakeWrangler(t, t.TempDir(), `
awk 'BEGIN { for (i = 0; i < 655; i++) printf "%099d\n", 0 }' >&2
printf '%020d' 0 >&2
printf '%s' "$CLOUDFLARE_ACCOUNT_ID" >&2
exit 1
`)
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	publisher := pagesTestPublisher(outputDir, t.TempDir(), command)
	publisher.Token = "QzXv-made-up-token-of-forty-characters-1"
	publisher.AccountID = "JkWp-made-up-account-id-of-32-ch"
	if err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"}); err == nil {
		t.Fatal("Publish error = nil, want the upload failure")
	}
	text := logs.String()
	if !strings.Contains(text, "000000") {
		t.Fatalf("server log misses the upload output:\n%.500s", text)
	}
	if strings.Contains(text, "JkWp") {
		t.Fatalf("server log carries part of the account id: %q", text[strings.Index(text, "JkWp"):])
	}
}
