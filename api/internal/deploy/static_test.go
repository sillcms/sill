package deploy_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/db"
	"gocms/api/internal/deploy"
	"gocms/api/internal/storage"
	"gocms/api/internal/testdb"
)

type staticErrorDriver struct{ err error }

func (d staticErrorDriver) Put(context.Context, string, io.Reader, int64, string) error { return d.err }
func (d staticErrorDriver) Open(context.Context, string) (io.ReadCloser, error)         { return nil, d.err }
func (d staticErrorDriver) Delete(context.Context, string) error                        { return d.err }

type staticRecordingDriver struct {
	storage.Driver
	keys []string
}

func (d *staticRecordingDriver) Open(ctx context.Context, key string) (io.ReadCloser, error) {
	d.keys = append(d.keys, key)
	return d.Driver.Open(ctx, key)
}

type staticBlockingReadDriver struct{ opened bool }

func (d *staticBlockingReadDriver) Put(context.Context, string, io.Reader, int64, string) error {
	return nil
}
func (d *staticBlockingReadDriver) Open(ctx context.Context, _ string) (io.ReadCloser, error) {
	d.opened = true
	return &staticBlockingReader{ctx: ctx}, nil
}
func (d *staticBlockingReadDriver) Delete(context.Context, string) error { return nil }

type staticBlockingReader struct{ ctx context.Context }

func (r *staticBlockingReader) Read([]byte) (int, error) {
	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	select {
	case <-r.ctx.Done():
		return 0, r.ctx.Err()
	case <-timer.C:
		return 0, errors.New("storage read ignored the build deadline")
	}
}
func (r *staticBlockingReader) Close() error { return nil }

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
printf '%s|%s|%s|%s' "$OUTPUT" "$CMS_API_URL" "$ASTRO_CACHE_DIR" "$RENDER_ORIGIN_URL" > "$ASTRO_OUT_DIR/env.txt"
printf '<h1>ok</h1>' > "$ASTRO_OUT_DIR/index.html"
echo build-ok
`)

	publisher := staticTestPublisher(pool, outputDir, webDir, script)
	publisher.RendererOrigin = "http://renderer.test"
	if err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual", Tags: []string{"entry:ignored"}}); err != nil {
		t.Fatalf("Publish: %v", err)
	}

	current := currentStaticBuild(t, outputDir)
	env, err := os.ReadFile(filepath.Join(current, "env.txt"))
	if err != nil {
		t.Fatalf("read env output: %v", err)
	}
	// The image cache sits outside builds/, so the next build reuses it.
	if got, want := string(env), "static|http://api.test|"+filepath.Join(outputDir, "astro-cache")+"|http://renderer.test"; got != want {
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

func TestStaticPublisherCopiesMediaReferencedByTheBuild(t *testing.T) {
	t.Setenv("SITE_URL", "https://site.example")
	pool := testdb.Open(t)
	webDir := t.TempDir()
	outputDir := t.TempDir()
	driver, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	imageKey := "2026/12/00000000-0000-4000-8000-000000000001.png"
	fileKey := "2026/12/00000000-0000-4000-8000-000000000002.pdf"
	unusedKey := "2026/12/00000000-0000-4000-8000-000000000003.png"
	for key, body := range map[string]string{imageKey: "image bytes", fileKey: "file bytes", unusedKey: "draft bytes"} {
		if err := driver.Put(t.Context(), key, bytes.NewReader([]byte(body)), int64(len(body)), "application/octet-stream"); err != nil {
			t.Fatalf("store %s: %v", key, err)
		}
	}
	script := writeStaticBuildScript(t, webDir, `
mkdir -p "$ASTRO_OUT_DIR"
cat > "$ASTRO_OUT_DIR/index.html" <<'EOF'
<img src="/media/2026/12/00000000-0000-4000-8000-000000000001.png">
<a href="https://site.example/media/2026/12/00000000-0000-4000-8000-000000000002.pdf?download=1">file</a>
<a href="/media/2026/12/00000000-0000-4000-8000-000000000009.png">missing</a>
EOF
`)
	publisher := staticTestPublisher(pool, outputDir, webDir, script)
	publisher.Media = driver

	if err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"}); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	current := currentStaticBuild(t, outputDir)
	for key, want := range map[string]string{imageKey: "image bytes", fileKey: "file bytes"} {
		got, err := os.ReadFile(filepath.Join(current, "media", filepath.FromSlash(key)))
		if err != nil {
			t.Fatalf("read copied %s: %v", key, err)
		}
		if string(got) != want {
			t.Fatalf("copied %s = %q, want %q", key, got, want)
		}
	}
	if _, err := os.Stat(filepath.Join(current, "media", filepath.FromSlash(unusedKey))); !os.IsNotExist(err) {
		t.Fatalf("unused upload reached the build: %v", err)
	}
	if _, err := os.Stat(filepath.Join(current, "media/2026/12/00000000-0000-4000-8000-000000000009.png")); !os.IsNotExist(err) {
		t.Fatalf("missing upload has a file in the build: %v", err)
	}
}

func TestStaticPublisherCopiedMediaHasPublicPermissions(t *testing.T) {
	oldUmask := syscall.Umask(0o077)
	t.Cleanup(func() { syscall.Umask(oldUmask) })

	pool := testdb.Open(t)
	webDir := t.TempDir()
	outputDir := t.TempDir()
	driver, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	key := "2026/12/deep/00000000-0000-4000-8000-000000000001.png"
	body := "image bytes"
	if err := driver.Put(t.Context(), key, bytes.NewReader([]byte(body)), int64(len(body)), "image/png"); err != nil {
		t.Fatal(err)
	}
	script := writeStaticBuildScript(t, webDir, `
mkdir -p "$ASTRO_OUT_DIR"
printf '<img src="/media/2026/12/deep/00000000-0000-4000-8000-000000000001.png">' > "$ASTRO_OUT_DIR/index.html"
`)
	publisher := staticTestPublisher(pool, outputDir, webDir, script)
	publisher.Media = driver

	if err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"}); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	current := currentStaticBuild(t, outputDir)
	for _, dir := range []string{
		filepath.Join(current, "media"),
		filepath.Join(current, "media", "2026"),
		filepath.Join(current, "media", "2026", "12"),
		filepath.Join(current, "media", "2026", "12", "deep"),
	} {
		info, err := os.Stat(dir)
		if err != nil {
			t.Fatalf("stat copied media directory %s: %v", dir, err)
		}
		if got := info.Mode().Perm(); got != 0o755 {
			t.Fatalf("copied media directory %s mode = %o, want 755", dir, got)
		}
	}
	info, err := os.Stat(filepath.Join(current, "media", filepath.FromSlash(key)))
	if err != nil {
		t.Fatalf("stat copied media file: %v", err)
	}
	if got := info.Mode().Perm(); got != 0o644 {
		t.Fatalf("copied media file mode = %o, want 644", got)
	}
}

func TestStaticPublisherScansMediaAddressesStrictly(t *testing.T) {
	pool := testdb.Open(t)
	webDir := t.TempDir()
	outputDir := t.TempDir()
	local, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	driver := &staticRecordingDriver{Driver: local}
	key := "plain.png"
	doubleEncodedKey := "%2e%2e/secret.png"
	for key, body := range map[string]string{key: "plain bytes", doubleEncodedKey: "double-encoded bytes"} {
		if err := local.Put(t.Context(), key, bytes.NewReader([]byte(body)), int64(len(body)), "image/png"); err != nil {
			t.Fatal(err)
		}
	}
	body := "plain bytes"
	script := writeStaticBuildScript(t, webDir, `
mkdir -p "$ASTRO_OUT_DIR"
cat > "$ASTRO_OUT_DIR/index.html" <<'EOF'
<img src="/media/%70lain.png">
<img src="/media/../secret.png">
<img src="/media//empty.png">
<img src="/media/%2e%2e/secret.png">
<img src="/media/2026%2f..%2fsecret.png">
<img src="/media/%252e%252e/secret.png">
EOF
`)
	publisher := staticTestPublisher(pool, outputDir, webDir, script)
	publisher.Media = driver

	if err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"}); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	current := currentStaticBuild(t, outputDir)
	got, err := os.ReadFile(filepath.Join(current, "media", key))
	if err != nil {
		t.Fatalf("read encoded copy: %v", err)
	}
	if string(got) != body {
		t.Fatalf("encoded copy = %q, want %q", got, body)
	}
	doubleEncoded, err := os.ReadFile(filepath.Join(current, "media", filepath.FromSlash(doubleEncodedKey)))
	if err != nil {
		t.Fatalf("read double-encoded copy: %v", err)
	}
	if string(doubleEncoded) != "double-encoded bytes" {
		t.Fatalf("double-encoded copy = %q, want %q", doubleEncoded, "double-encoded bytes")
	}
	wantKeys := []string{"%2e%2e/secret.png", "plain.png"}
	if !slices.Equal(driver.keys, wantKeys) {
		t.Fatalf("storage keys = %#v, want %#v", driver.keys, wantKeys)
	}
	for _, path := range []string{
		filepath.Join(current, "secret.png"),
		filepath.Join(current, "media", "secret.png"),
		filepath.Join(current, "media", "empty.png"),
	} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("strict scan wrote %s: %v", path, err)
		}
	}
}

func TestStaticPublisherCopiesOnlyMediaAddressesAtURLStarts(t *testing.T) {
	pool := testdb.Open(t)
	webDir := t.TempDir()
	outputDir := t.TempDir()
	t.Setenv("SITE_URL", "https://SITE.example:443")
	t.Setenv("CMS_MEDIA_URL", "http://media-internal.test:8080")
	local, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	validKeys := []string{
		"api.png", "comma.png", "css.png", "equals.png", "first.png", "markdown.pdf", "media.png",
		"plain.png", "renderer.png", "second.png", "site.png", "text.png",
	}
	for _, key := range validKeys {
		if err := local.Put(t.Context(), key, bytes.NewReader([]byte(key)), int64(len(key)), "application/octet-stream"); err != nil {
			t.Fatalf("store %s: %v", key, err)
		}
	}
	driver := &staticRecordingDriver{Driver: local}
	script := writeStaticBuildScript(t, webDir, `
mkdir -p "$ASTRO_OUT_DIR"
cat > "$ASTRO_OUT_DIR/index.html" <<'EOF'
<img src="/media/plain.png">
<img src=/media/equals.png>
<img srcset="/media/first.png 1x, /media/second.png 2x,/media/comma.png 3x">
<br>/media/text.png
<a href="https://site.example/media/site.png">site</a>
<a href="http://api.test:8795/media/api.png">api</a>
<a href="http://renderer.test:4321/media/renderer.png">renderer</a>
<a href="http://media-internal.test:8080/media/media.png">media</a>
<a href="https://external.example/media/external.png">external</a>
<a href="/assets/media/middle.png">middle</a>
<a href="//site.example/media/protocol.png">protocol</a>
EOF
printf '[file](/media/markdown.pdf)' > "$ASTRO_OUT_DIR/index.md"
printf 'a{background:url(/media/css.png)}' > "$ASTRO_OUT_DIR/style.css"
`)
	publisher := staticTestPublisher(pool, outputDir, webDir, script)
	publisher.APIURL = "http://api.test:8795"
	publisher.RendererOrigin = "http://renderer.test:4321"
	publisher.Media = driver

	if err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"}); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	want := []string{
		"api.png", "comma.png", "css.png", "equals.png", "first.png", "markdown.pdf", "media.png",
		"plain.png", "renderer.png", "second.png", "site.png", "text.png",
	}
	if !slices.Equal(driver.keys, want) {
		t.Fatalf("storage keys = %#v, want %#v", driver.keys, want)
	}
}

func TestStaticPublisherMediaReadErrorKeepsTheLastBuildCurrent(t *testing.T) {
	pool := testdb.Open(t)
	webDir := t.TempDir()
	outputDir := t.TempDir()
	key := "2026/12/00000000-0000-4000-8000-000000000001.png"
	driver, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	body := "image bytes"
	if err := driver.Put(t.Context(), key, bytes.NewReader([]byte(body)), int64(len(body)), "image/png"); err != nil {
		t.Fatal(err)
	}
	script := writeStaticBuildScript(t, webDir, `
mkdir -p "$ASTRO_OUT_DIR"
printf '<img src="/media/2026/12/00000000-0000-4000-8000-000000000001.png">' > "$ASTRO_OUT_DIR/index.html"
`)
	publisher := staticTestPublisher(pool, outputDir, webDir, script)
	publisher.Media = driver
	if err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"}); err != nil {
		t.Fatalf("first Publish: %v", err)
	}
	before := currentStaticBuild(t, outputDir)

	publisher.Media = staticErrorDriver{err: errors.New("storage offline")}
	err = publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"})
	if err == nil {
		t.Fatal("second Publish error = nil, want the media read error")
	}
	for _, want := range []string{"copy media upload " + key, "storage offline"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("second Publish error = %q, want %q", err.Error(), want)
		}
	}
	if after := currentStaticBuild(t, outputDir); after != before {
		t.Fatalf("current = %q after failure, want unchanged %q", after, before)
	}
}

func TestStaticPublisherMediaCopyHonorsBuildTimeout(t *testing.T) {
	pool := testdb.Open(t)
	webDir := t.TempDir()
	outputDir := t.TempDir()
	key := "2026/12/00000000-0000-4000-8000-000000000001.png"
	local, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	body := "image bytes"
	if err := local.Put(t.Context(), key, bytes.NewReader([]byte(body)), int64(len(body)), "image/png"); err != nil {
		t.Fatal(err)
	}
	script := writeStaticBuildScript(t, webDir, `
mkdir -p "$ASTRO_OUT_DIR"
printf '<img src="/media/2026/12/00000000-0000-4000-8000-000000000001.png">' > "$ASTRO_OUT_DIR/index.html"
`)
	publisher := staticTestPublisher(pool, outputDir, webDir, script)
	publisher.Media = local
	if err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"}); err != nil {
		t.Fatalf("first Publish: %v", err)
	}
	before := currentStaticBuild(t, outputDir)

	blocking := &staticBlockingReadDriver{}
	publisher.Media = blocking
	publisher.Timeout = 150 * time.Millisecond
	started := time.Now()
	err = publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"})
	if err == nil {
		t.Fatal("second Publish error = nil, want timeout")
	}
	if !blocking.opened {
		t.Fatal("the media copy did not start before the build deadline")
	}
	if !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("second Publish error = %q, want timeout", err.Error())
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("media copy stopped after %s, want promptly after the build deadline", elapsed)
	}
	if after := currentStaticBuild(t, outputDir); after != before {
		t.Fatalf("current = %q after timeout, want unchanged %q", after, before)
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

func TestStaticPublisherNeverCopiesPendingUploads(t *testing.T) {
	pool := testdb.Open(t)
	webDir := t.TempDir()
	outputDir := t.TempDir()
	local, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{
		"pending/2026/12/lower.png", "Pending/2026/12/upper.png", "pending/2026/12/escaped.png",
		"pending/replace/old.png", "2026/pending/inner.png",
	} {
		if err := local.Put(t.Context(), key, strings.NewReader("unchecked"), 9, "image/png"); err != nil {
			t.Fatalf("store %s: %v", key, err)
		}
	}
	driver := &staticRecordingDriver{Driver: local}
	script := writeStaticBuildScript(t, webDir, `
mkdir -p "$ASTRO_OUT_DIR"
cat > "$ASTRO_OUT_DIR/index.html" <<'EOF'
<img src="/media/pending/2026/12/lower.png">
<img src="/media/Pending/2026/12/upper.png">
<img src="/media/%70ending/2026/12/escaped.png">
<img src="/media/pending/replace/old.png">
<img src="/media/2026/pending/inner.png">
EOF
`)
	publisher := staticTestPublisher(pool, outputDir, webDir, script)
	publisher.Media = driver

	if err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"}); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	current := currentStaticBuild(t, outputDir)
	if _, err := os.Stat(filepath.Join(current, "media")); !os.IsNotExist(err) {
		t.Fatalf("build has a media folder (stat error %v), want no pending copies", err)
	}
	if len(driver.keys) != 0 {
		t.Fatalf("storage was asked for %#v, want nothing", driver.keys)
	}
	page, err := os.ReadFile(filepath.Join(current, "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(page), `<img src="/media/pending/2026/12/lower.png">`) {
		t.Fatalf("page = %q, want the link kept", page)
	}
}

func TestStaticPublisherSkipsAddressesThatCannotNameAnUpload(t *testing.T) {
	pool := testdb.Open(t)
	webDir := t.TempDir()
	outputDir := t.TempDir()
	local, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := local.Put(t.Context(), "photo.png", strings.NewReader("photo"), 5, "image/png"); err != nil {
		t.Fatal(err)
	}
	script := writeStaticBuildScript(t, webDir, `
mkdir -p "$ASTRO_OUT_DIR"
cat > "$ASTRO_OUT_DIR/index.html" <<'EOF'
<img src="/media/photo.png">
<a href="/media/photo.png/x">a file used as a folder</a>
<a href="/media/`+strings.Repeat("a", 300)+`">a name too long</a>
EOF
`)
	publisher := staticTestPublisher(pool, outputDir, webDir, script)
	publisher.Media = local

	if err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"}); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(currentStaticBuild(t, outputDir), "media", "photo.png"))
	if err != nil || string(got) != "photo" {
		t.Fatalf("copied upload = %q, %v, want photo", got, err)
	}
}

// staticS3Publish publishes one page from a bucket that answers every request with status.
func staticS3Publish(t *testing.T, status int, address string) error {
	t.Helper()
	pool := testdb.Open(t)
	webDir := t.TempDir()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
	}))
	t.Cleanup(server.Close)
	driver, err := storage.NewS3(storage.S3Config{
		Endpoint: server.URL, Bucket: "media-test", AccessKeyID: "test", SecretAccessKey: "test", PathStyle: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	script := writeStaticBuildScript(t, webDir, `
mkdir -p "$ASTRO_OUT_DIR"
printf '<a href="`+address+`">file</a>' > "$ASTRO_OUT_DIR/index.html"
`)
	publisher := staticTestPublisher(pool, t.TempDir(), webDir, script)
	publisher.Media = driver
	return publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"})
}

func TestStaticPublisherSkipsAnAddressTooLongForABucket(t *testing.T) {
	address := "/media/" + strings.Repeat("abcdefgh/", 120) + "x.png"
	if err := staticS3Publish(t, http.StatusNotFound, address); err != nil {
		t.Fatalf("Publish: %v", err)
	}
}

func TestStaticPublisherNamesTheMissingListPermission(t *testing.T) {
	err := staticS3Publish(t, http.StatusForbidden, "/media/2026/12/missing.png")
	if err == nil {
		t.Fatal("Publish error = nil, want the refused read")
	}
	for _, want := range []string{"copy media upload 2026/12/missing.png", "may not list the bucket", "s3:ListBucket"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("Publish error = %q, want %q", err.Error(), want)
		}
	}
}

func TestStaticPublisherTellsTheBuildWhetherItCopiesUploads(t *testing.T) {
	t.Setenv("STATIC_MEDIA_COPIED", "1")
	pool := testdb.Open(t)
	local, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		media storage.Driver
		want  string
	}{
		{"with storage", local, "1"},
		{"without storage", nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			webDir, outputDir := t.TempDir(), t.TempDir()
			script := writeStaticBuildScript(t, webDir, `
mkdir -p "$ASTRO_OUT_DIR"
printf '%s' "${STATIC_MEDIA_COPIED:-}" > "$ASTRO_OUT_DIR/env.txt"
`)
			publisher := staticTestPublisher(pool, outputDir, webDir, script)
			publisher.Media = tc.media
			if err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"}); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(filepath.Join(currentStaticBuild(t, outputDir), "env.txt"))
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tc.want {
				t.Errorf("STATIC_MEDIA_COPIED = %q, want %q", got, tc.want)
			}
		})
	}
}
