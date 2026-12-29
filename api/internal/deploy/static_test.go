package deploy_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/db"
	"gocms/api/internal/deploy"
	"gocms/api/internal/testdb"
)

func writeStaticBuildScript(t *testing.T, webDir, body string) string {
	t.Helper()
	path := filepath.Join(webDir, "build.sh")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nset -eu\n"+body), 0o755); err != nil {
		t.Fatalf("write build script: %v", err)
	}
	return path
}

func staticShellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}

func staticTestPublisher(pool *pgxpool.Pool, outputDir, webDir, script string) *deploy.StaticPublisher {
	return &deploy.StaticPublisher{
		Pool: pool, OutputDir: outputDir, WebDir: webDir,
		BuildCmd: staticShellQuote(script), Timeout: 5 * time.Second,
		APIURL: "http://api.test",
	}
}

func staticBuildDirNames(t *testing.T, outputDir string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(outputDir, "builds"))
	if err != nil {
		t.Fatalf("read builds: %v", err)
	}
	names := []string{}
	for _, entry := range entries {
		if entry.IsDir() {
			names = append(names, entry.Name())
		}
	}
	return names
}

func currentStaticBuild(t *testing.T, outputDir string) string {
	t.Helper()
	current, err := filepath.EvalSymlinks(filepath.Join(outputDir, "current"))
	if err != nil {
		t.Fatalf("resolve current: %v", err)
	}
	return current
}

func TestStaticPublisherSuccessSetsEnvironmentAndSwitchesCurrent(t *testing.T) {
	pool := testdb.Open(t)
	webDir := t.TempDir()
	outputDir := t.TempDir()
	script := writeStaticBuildScript(t, webDir, `
mkdir -p "$ASTRO_OUT_DIR"
printf '%s|%s|%s' "$OUTPUT" "$CMS_API_URL" "$ASTRO_CACHE_DIR" > "$ASTRO_OUT_DIR/env.txt"
printf '<h1>ok</h1>' > "$ASTRO_OUT_DIR/index.html"
echo build-ok
`)

	publisher := staticTestPublisher(pool, outputDir, webDir, script)
	if err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual", Tags: []string{"entry:ignored"}}); err != nil {
		t.Fatalf("Publish: %v", err)
	}

	current := currentStaticBuild(t, outputDir)
	env, err := os.ReadFile(filepath.Join(current, "env.txt"))
	if err != nil {
		t.Fatalf("read env output: %v", err)
	}
	// The image cache sits outside builds/, so the next build reuses it.
	if got, want := string(env), "static|http://api.test|"+filepath.Join(outputDir, "astro-cache"); got != want {
		t.Fatalf("build environment = %q, want %q", got, want)
	}
	if names := staticBuildDirNames(t, outputDir); len(names) != 1 {
		t.Fatalf("build dirs = %#v, want one", names)
	}
}

func TestStaticPublisherBuildsOnlyInStaticMode(t *testing.T) {
	pool := testdb.Open(t)
	webDir := t.TempDir()
	outputDir := t.TempDir()
	script := writeStaticBuildScript(t, webDir, `
mkdir -p "$ASTRO_OUT_DIR"
printf '<h1>ok</h1>' > "$ASTRO_OUT_DIR/index.html"
`)
	static := false
	publisher := staticTestPublisher(pool, outputDir, webDir, script)
	publisher.Active = func(context.Context, deploy.RowQuerier) (bool, error) { return static, nil }

	if err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"}); err != nil {
		t.Fatalf("Publish in live mode: %v", err)
	}
	if _, err := os.Stat(filepath.Join(outputDir, "current")); !os.IsNotExist(err) {
		t.Fatalf("live mode publish built the site (current: %v)", err)
	}

	static = true
	if err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "comments", Tags: []string{"comments:00000000-0000-4000-8000-000000000001"}}); err != nil {
		t.Fatalf("Publish in static mode: %v", err)
	}
	currentStaticBuild(t, outputDir)
}

// A page that was unpublished while the site was live is still in the build
// from before the switch.
func TestStaticPublisherRetiresTheBuildInLiveMode(t *testing.T) {
	pool := testdb.Open(t)
	webDir := t.TempDir()
	outputDir := t.TempDir()
	script := writeStaticBuildScript(t, webDir, `
mkdir -p "$ASTRO_OUT_DIR"
printf '<h1>ok</h1>' > "$ASTRO_OUT_DIR/index.html"
`)
	static := true
	publisher := staticTestPublisher(pool, outputDir, webDir, script)
	publisher.Active = func(context.Context, deploy.RowQuerier) (bool, error) { return static, nil }
	publish := func() {
		t.Helper()
		if err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"}); err != nil {
			t.Fatal(err)
		}
	}
	noCurrent := func(when string) {
		t.Helper()
		if _, err := os.Lstat(filepath.Join(outputDir, "current")); !os.IsNotExist(err) {
			t.Fatalf("%s: a build is still served (current: %v)", when, err)
		}
	}

	publish()
	old := currentStaticBuild(t, outputDir)
	static = false
	publish()
	noCurrent("after a publish in live mode")
	publish()

	static = true
	publish()
	if current := currentStaticBuild(t, outputDir); current == old {
		t.Fatalf("current = %q, want a build made after the switch back", current)
	}

	// The site goes live while a build runs.
	static = false
	publish()
	reads := 0
	publisher.Active = func(context.Context, deploy.RowQuerier) (bool, error) { reads++; return reads == 1, nil }
	publish()
	noCurrent("after a build that ended in live mode")
}

// Another server builds for the switch back while a publish that read live mode
// is still under way.
func TestStaticPublisherKeepsABuildNewerThanTheModeItRead(t *testing.T) {
	pool := testdb.Open(t)
	webDir := t.TempDir()
	outputDir := t.TempDir()
	script := writeStaticBuildScript(t, webDir, `
mkdir -p "$ASTRO_OUT_DIR"
printf '<h1>ok</h1>' > "$ASTRO_OUT_DIR/index.html"
`)
	publisher := staticTestPublisher(pool, outputDir, webDir, script)
	if err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"}); err != nil {
		t.Fatal(err)
	}
	before := currentStaticBuild(t, outputDir)

	reads := 0
	publisher.Active = func(context.Context, deploy.RowQuerier) (bool, error) { reads++; return reads > 1, nil }
	if err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"}); err != nil {
		t.Fatal(err)
	}
	if after := currentStaticBuild(t, outputDir); after != before {
		t.Errorf("current = %q, want %q", after, before)
	}
}

// A build can put its result in service after a switch to live, when it read the
// mode just before the switch.
func TestStaticPublisherRetiresTheBuildThatWasFinishingDuringTheSwitchToLive(t *testing.T) {
	pool := testdb.Open(t)
	outputDir := t.TempDir()
	building, err := db.LockSession(t.Context(), pool, deploy.StaticBuildLockKey)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if building != nil {
			db.CloseSession(building)
		}
	}()
	publisher := staticTestPublisher(pool, outputDir, t.TempDir(), "")
	publisher.Active = func(context.Context, deploy.RowQuerier) (bool, error) { return false, nil }
	published := make(chan error, 1)
	go func() { published <- publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"}) }()
	for waiting := false; !waiting; {
		select {
		case err := <-published:
			t.Fatalf("the publish did not wait for the build: %v", err)
		case <-time.After(10 * time.Millisecond):
		}
		if err := pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT FROM pg_locks WHERE locktype = 'advisory' AND NOT granted
			AND database = (SELECT oid FROM pg_database WHERE datname = current_database()))`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
	}
	current := filepath.Join(outputDir, "current")
	if err := os.Symlink(t.TempDir(), current); err != nil {
		t.Fatal(err)
	}
	db.CloseSession(building)
	building = nil
	if err := <-published; err != nil {
		t.Fatal(err)
	}
	if target, err := os.Readlink(current); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("current = %q, %v, want none", target, err)
	}
}

func TestStaticPublisherFailureKeepsCurrentAndRemovesPartialBuild(t *testing.T) {
	pool := testdb.Open(t)
	webDir := t.TempDir()
	outputDir := t.TempDir()
	script := writeStaticBuildScript(t, webDir, `
mkdir -p "$ASTRO_OUT_DIR"
printf '<h1>old</h1>' > "$ASTRO_OUT_DIR/index.html"
`)
	publisher := staticTestPublisher(pool, outputDir, webDir, script)
	if err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"}); err != nil {
		t.Fatalf("first Publish: %v", err)
	}
	before := currentStaticBuild(t, outputDir)

	writeStaticBuildScript(t, webDir, `
mkdir -p "$ASTRO_OUT_DIR"
echo partial > "$ASTRO_OUT_DIR/partial.txt"
echo broken-build-output
exit 1
`)
	err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "content_changed"})
	if err == nil {
		t.Fatal("second Publish error = nil, want build failure")
	}
	// Raw build output is discarded, never put into the error.
	if strings.Contains(err.Error(), "broken-build-output") {
		t.Fatalf("Publish error includes build output: %q", err.Error())
	}
	if after := currentStaticBuild(t, outputDir); after != before {
		t.Fatalf("current = %q after failure, want unchanged %q", after, before)
	}
	if names := staticBuildDirNames(t, outputDir); len(names) != 1 {
		t.Fatalf("build dirs after failure = %#v, want only the successful build", names)
	}
}

func TestStaticPublisherTimeoutKeepsCurrentUnset(t *testing.T) {
	pool := testdb.Open(t)
	webDir := t.TempDir()
	outputDir := t.TempDir()
	script := writeStaticBuildScript(t, webDir, `
mkdir -p "$ASTRO_OUT_DIR"
echo partial > "$ASTRO_OUT_DIR/partial.txt"
sleep 5
`)
	publisher := staticTestPublisher(pool, outputDir, webDir, script)
	publisher.Timeout = 100 * time.Millisecond

	started := time.Now()
	err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"})
	if err == nil {
		t.Fatal("Publish error = nil, want timeout")
	}
	if !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("Publish error = %q, want timeout", err.Error())
	}
	if elapsed := time.Since(started); elapsed > 3*time.Second {
		t.Fatalf("timed-out build took %s, want the process tree killed", elapsed)
	}
	if _, statErr := os.Lstat(filepath.Join(outputDir, "current")); !os.IsNotExist(statErr) {
		t.Fatalf("current exists after timeout: %v", statErr)
	}
	if names := staticBuildDirNames(t, outputDir); len(names) != 0 {
		t.Fatalf("partial builds after timeout = %#v, want none", names)
	}
}

func TestStaticPublisherPrunesToThreeBuilds(t *testing.T) {
	pool := testdb.Open(t)
	webDir := t.TempDir()
	outputDir := t.TempDir()
	script := writeStaticBuildScript(t, webDir, `
mkdir -p "$ASTRO_OUT_DIR"
date +%s%N > "$ASTRO_OUT_DIR/index.html"
`)
	publisher := staticTestPublisher(pool, outputDir, webDir, script)
	for i := 0; i < 5; i++ {
		if err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"}); err != nil {
			t.Fatalf("Publish %d: %v", i, err)
		}
	}

	names := staticBuildDirNames(t, outputDir)
	if len(names) != 3 {
		t.Fatalf("build dirs = %#v, want exactly 3", names)
	}
	currentBase := filepath.Base(currentStaticBuild(t, outputDir))
	kept := false
	for _, name := range names {
		if name == currentBase {
			kept = true
		}
	}
	if !kept {
		t.Fatalf("current build %q was pruned; kept %#v", currentBase, names)
	}
}

func TestWorkerTimeoutCoversStaticBuild(t *testing.T) {
	w := deploy.NewWorker(nil, deploy.Settings{}, &deploy.StaticPublisher{Timeout: 10 * time.Minute})
	if got := w.Timeout(nil); got <= 10*time.Minute {
		t.Fatalf("worker timeout = %v, want longer than the 10m build timeout", got)
	}
	if got := deploy.NewWorker(nil, deploy.Settings{}).Timeout(nil); got != 0 {
		t.Fatalf("worker timeout without a static publisher = %v, want 0 (River default)", got)
	}
}

func TestWorkerTimeoutIncludesThePagesUpload(t *testing.T) {
	w := deploy.NewWorker(nil, deploy.Settings{}, &deploy.StaticPublisher{Timeout: 10 * time.Minute}, &deploy.PagesPublisher{Timeout: 3 * time.Minute})
	if got, want := w.Timeout(nil), 24*time.Minute; got != want {
		t.Fatalf("worker timeout = %v, want %v (two builds, one minute and the upload)", got, want)
	}
}

func TestStaticPublisherLeavesNoRunMarkerForABuildDiscardedInLiveMode(t *testing.T) {
	pool := testdb.Open(t)
	webDir := t.TempDir()
	outputDir := t.TempDir()
	script := writeStaticBuildScript(t, webDir, `
mkdir -p "$ASTRO_OUT_DIR"
printf '<h1>ok</h1>' > "$ASTRO_OUT_DIR/index.html"
`)
	publisher := staticTestPublisher(pool, outputDir, webDir, script)
	reads := 0
	publisher.Active = func(context.Context, deploy.RowQuerier) (bool, error) { reads++; return reads <= 2, nil }

	worker := deploy.NewWorker(pool, deploy.Settings{Debounce: time.Millisecond}, publisher)
	if err := worker.Work(t.Context(), staticJob("manual")); err != nil {
		t.Fatalf("Work: %v", err)
	}
	entries, err := os.ReadDir(filepath.Join(outputDir, "builds"))
	if err != nil {
		t.Fatalf("read builds: %v", err)
	}
	for _, entry := range entries {
		t.Fatalf("builds contains leftover %s after the discarded build", entry.Name())
	}
}

func TestWorkerRetriesASuccessfulStaticOnlyPublishWithANewBuild(t *testing.T) {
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
	staticPublisher := staticTestPublisher(pool, outputDir, webDir, buildScript)
	worker := deploy.NewWorker(pool, deploy.Settings{Debounce: time.Millisecond}, staticPublisher)

	if err := worker.Work(t.Context(), staticJob("manual")); err != nil {
		t.Fatalf("first Work: %v", err)
	}
	first := lastRun(t, pool)
	if first.Status != "succeeded" {
		t.Fatalf("first run = %+v, want succeeded", first)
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
	if string(buildCount) != "2" {
		t.Fatalf("static builds after retrying a successful static-only publish = %s, want 2", buildCount)
	}
}
