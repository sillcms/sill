package httpapi_test

import (
	"archive/zip"
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/auth"
	"gocms/api/internal/deploy"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/testdb"
)

func newSiteZipApp(t *testing.T, webDir, outputDir string) (*fiber.App, *pgxpool.Pool, *deploy.SiteZipStore) {
	t.Helper()
	pool := testdb.Open(t)
	app, store := newSiteZipAppAt(t, pool, webDir, outputDir, "https://site.example")
	return app, pool, store
}

// newSiteZipAppAt is a server start over an existing database and output folder.
func newSiteZipAppAt(t *testing.T, pool *pgxpool.Pool, webDir, outputDir, siteURL string) (*fiber.App, *deploy.SiteZipStore) {
	t.Helper()
	var store *deploy.SiteZipStore
	app, _ := newAppWithPool(t, pool, func(d *httpapi.Deps) {
		jobs, err := river.NewClient[pgx.Tx](riverpgxv5.New(pool), &river.Config{})
		if err != nil {
			t.Fatalf("river client: %v", err)
		}
		publisher := &deploy.StaticPublisher{
			Pool: pool, OutputDir: outputDir, WebDir: webDir,
			BuildCmd: "./build.sh", Timeout: 5 * time.Second, APIURL: "http://api.test",
		}
		store = deploy.NewSiteZipStore(pool, jobs, publisher, siteURL)
		d.SiteZips = store
	})
	return app, store
}

func TestSiteZipAccessAndMissingSetup(t *testing.T) {
	outputDir := t.TempDir()
	missingWeb := filepath.Join(t.TempDir(), "missing-web")
	app, pool, _ := newSiteZipApp(t, missingWeb, outputDir)

	authorID := testdb.User(t, pool, "author")
	authorTok, _, err := auth.NewStore(pool).CreateToken(t.Context(), authorID, "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	wrongScope := scopedToken(t, pool, testdb.User(t, pool, "administrator"), auth.CapEntriesRead)
	for _, methodPath := range [][2]string{
		{http.MethodGet, "/api/v1/admin/site-zip"},
		{http.MethodPost, "/api/v1/admin/site-zip"},
		{http.MethodGet, "/api/v1/admin/site-zip/download"},
	} {
		status, _ := request(t, app, methodPath[0], methodPath[1], authorTok, "")
		if status != http.StatusForbidden {
			t.Fatalf("author %s %s = %d, want 403", methodPath[0], methodPath[1], status)
		}
		status, _ = request(t, app, methodPath[0], methodPath[1], wrongScope, "")
		if status != http.StatusForbidden {
			t.Fatalf("wrong-scope %s %s = %d, want 403", methodPath[0], methodPath[1], status)
		}
	}

	adminID := testdb.User(t, pool, "administrator")
	scoped := scopedToken(t, pool, adminID, auth.CapDeploysRun)
	status, raw := request(t, app, http.MethodGet, "/api/v1/admin/site-zip", scoped, "")
	if status != http.StatusOK {
		t.Fatalf("scoped GET /site-zip = %d %s, want 200", status, raw)
	}
	if !bytes.Contains(raw, []byte(`"status":"unavailable"`)) || !bytes.Contains(raw, []byte(`"web_dir"`)) {
		t.Fatalf("missing setup status = %s, want unavailable web_dir", raw)
	}
}

func writeSiteZipBuild(t *testing.T, webDir, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(webDir, "build.sh"), []byte("#!/bin/sh\nset -eu\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
}

func runSiteZipJobResult(t *testing.T, store *deploy.SiteZipStore, pool *pgxpool.Pool) (string, error) {
	t.Helper()
	var id int64
	var token string
	if err := pool.QueryRow(t.Context(), `SELECT id, args->>'token' FROM river_job WHERE kind = 'site_zip' ORDER BY id DESC`).Scan(&id, &token); err != nil {
		t.Fatalf("read site ZIP job: %v", err)
	}
	worker := deploy.NewSiteZipWorker(store)
	workErr := worker.Work(t.Context(), &river.Job[deploy.SiteZipArgs]{
		JobRow: &rivertype.JobRow{ID: id, Attempt: 1, MaxAttempts: 3},
		Args:   deploy.SiteZipArgs{Token: token},
	})
	if _, err := pool.Exec(t.Context(), `UPDATE river_job SET state = 'completed', finalized_at = now() WHERE kind = 'site_zip'`); err != nil {
		t.Fatal(err)
	}
	return token, workErr
}

func runSiteZipJob(t *testing.T, store *deploy.SiteZipStore, pool *pgxpool.Pool) string {
	t.Helper()
	token, err := runSiteZipJobResult(t, store, pool)
	if err != nil {
		t.Fatalf("site ZIP worker: %v", err)
	}
	return token
}

func downloadSiteZip(t *testing.T, app *fiber.App, token string) (*http.Response, []byte) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/site-zip/download", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, body
}

func TestSiteZipUnavailableKeepsLastZipDownloadable(t *testing.T) {
	webDir := t.TempDir()
	outputDir := t.TempDir()
	writeSiteZipBuild(t, webDir, `
mkdir -p "$ASTRO_OUT_DIR"
printf 'good' > "$ASTRO_OUT_DIR/index.html"
`)
	app, pool, store := newSiteZipApp(t, webDir, outputDir)

	status, raw := request(t, app, http.MethodPost, "/api/v1/admin/site-zip", adminToken, "")
	if status != http.StatusAccepted {
		t.Fatalf("create = %d %s, want 202", status, raw)
	}
	runSiteZipJob(t, store, pool)
	_, goodZip := downloadSiteZip(t, app, adminToken)
	if err := os.RemoveAll(webDir); err != nil {
		t.Fatal(err)
	}

	status, raw = request(t, app, http.MethodGet, "/api/v1/admin/site-zip", adminToken, "")
	for _, want := range [][]byte{
		[]byte(`"status":"unavailable"`),
		[]byte(`"web_dir"`),
		[]byte(`"files":1`),
		[]byte(`"created_at"`),
	} {
		if status != http.StatusOK || !bytes.Contains(raw, want) {
			t.Fatalf("unavailable status = %d %s, want the last ZIP details including %s", status, raw, want)
		}
	}
	resp, body := downloadSiteZip(t, app, adminToken)
	if resp.StatusCode != http.StatusOK || !bytes.Equal(body, goodZip) {
		t.Fatalf("download with a missing web directory = %d, want the unchanged last good ZIP", resp.StatusCode)
	}
}

func TestSiteZipCreateDownloadAndAudit(t *testing.T) {
	webDir := t.TempDir()
	outputDir := t.TempDir()
	writeSiteZipBuild(t, webDir, `
mkdir -p "$ASTRO_OUT_DIR/_astro"
printf '<h1>Home</h1>' > "$ASTRO_OUT_DIR/index.html"
printf '/* headers */\n' > "$ASTRO_OUT_DIR/_headers"
printf 'body{}\n' > "$ASTRO_OUT_DIR/_astro/app.css"
`)
	app, pool, store := newSiteZipApp(t, webDir, outputDir)
	scoped := scopedToken(t, pool, testdb.User(t, pool, "administrator"), auth.CapDeploysRun)

	status, raw := request(t, app, http.MethodPost, "/api/v1/admin/site-zip", scoped, "")
	if status != http.StatusAccepted || !bytes.Contains(raw, []byte(`"status":"running"`)) || !bytes.Contains(raw, []byte(`"site_url":"https://site.example"`)) {
		t.Fatalf("POST /site-zip = %d %s, want 202 running for the site", status, raw)
	}
	runSiteZipJob(t, store, pool)

	if _, err := os.Lstat(filepath.Join(outputDir, "current")); !os.IsNotExist(err) {
		t.Fatalf("creating the ZIP changed the live current build: %v", err)
	}
	status, raw = request(t, app, http.MethodGet, "/api/v1/admin/site-zip", scoped, "")
	if status != http.StatusOK || !bytes.Contains(raw, []byte(`"status":"ready"`)) || !bytes.Contains(raw, []byte(`"files":3`)) || !bytes.Contains(raw, []byte(`"created_at"`)) {
		t.Fatalf("ready status = %d %s, want ready with 3 files and a creation time", status, raw)
	}

	resp, body := downloadSiteZip(t, app, scoped)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("download = %d %s, want 200", resp.StatusCode, body)
	}
	for header, want := range map[string]string{
		"Content-Type":           "application/zip",
		"Content-Disposition":    `attachment; filename="site.zip"`,
		"Cache-Control":          "no-store",
		"X-Content-Type-Options": "nosniff",
	} {
		if got := resp.Header.Get(header); got != want {
			t.Errorf("%s = %q, want %q", header, got, want)
		}
	}
	zr, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		t.Fatalf("downloaded file is not a ZIP: %v", err)
	}
	got := map[string]string{}
	for _, f := range zr.File {
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(r)
		_ = r.Close()
		if err != nil {
			t.Fatal(err)
		}
		got[f.Name] = string(b)
	}
	want := map[string]string{"index.html": "<h1>Home</h1>", "_headers": "/* headers */\n", "_astro/app.css": "body{}\n"}
	if len(got) != len(want) {
		t.Fatalf("ZIP entries = %#v, want %#v", got, want)
	}
	for name, text := range want {
		if got[name] != text {
			t.Errorf("ZIP %s = %q, want %q", name, got[name], text)
		}
	}

	var rows int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM audit_log WHERE action = 'site_zip.create' AND object_kind = 'site_zip' AND object_id = 'site.zip'`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 1 {
		t.Fatalf("site ZIP audit rows = %d, want 1", rows)
	}
}

func TestSiteZipBusyAndFailedBuildKeepsLastZip(t *testing.T) {
	webDir := t.TempDir()
	outputDir := t.TempDir()
	writeSiteZipBuild(t, webDir, `
mkdir -p "$ASTRO_OUT_DIR"
printf 'good' > "$ASTRO_OUT_DIR/index.html"
`)
	app, pool, store := newSiteZipApp(t, webDir, outputDir)
	liveBuild := filepath.Join(outputDir, "live-build")
	if err := os.MkdirAll(liveBuild, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(liveBuild, filepath.Join(outputDir, "current")); err != nil {
		t.Fatal(err)
	}

	status, raw := request(t, app, http.MethodPost, "/api/v1/admin/site-zip", adminToken, "")
	if status != http.StatusAccepted {
		t.Fatalf("first create = %d %s, want 202", status, raw)
	}
	status, raw = request(t, app, http.MethodPost, "/api/v1/admin/site-zip", adminToken, "")
	if status != http.StatusConflict || !bytes.Contains(raw, []byte("already being created")) {
		t.Fatalf("second create while queued = %d %s, want 409 already being created", status, raw)
	}
	runSiteZipJob(t, store, pool)
	_, goodZip := downloadSiteZip(t, app, adminToken)

	writeSiteZipBuild(t, webDir, `
mkdir -p "$ASTRO_OUT_DIR"
printf 'partial' > "$ASTRO_OUT_DIR/index.html"
exit 7
`)
	status, raw = request(t, app, http.MethodPost, "/api/v1/admin/site-zip", adminToken, "")
	if status != http.StatusAccepted {
		t.Fatalf("create after success = %d %s, want 202", status, raw)
	}
	resp, runningBody := downloadSiteZip(t, app, adminToken)
	if resp.StatusCode != http.StatusOK || !bytes.Equal(runningBody, goodZip) {
		t.Fatalf("download while the replacement runs = %d, want the unchanged last good ZIP", resp.StatusCode)
	}
	runSiteZipJob(t, store, pool)

	status, raw = request(t, app, http.MethodGet, "/api/v1/admin/site-zip", adminToken, "")
	for _, want := range [][]byte{
		[]byte(`"status":"failed"`),
		[]byte(`"failure_reason":"The site build failed."`),
		[]byte(`"files":1`),
		[]byte(`"created_at"`),
	} {
		if status != http.StatusOK || !bytes.Contains(raw, want) {
			t.Fatalf("failed status = %d %s, want failed reason with the last ZIP details including %s", status, raw, want)
		}
	}
	_, body := downloadSiteZip(t, app, adminToken)
	zr, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		t.Fatalf("last ZIP after failure is not readable: %v", err)
	}
	if len(zr.File) != 1 || zr.File[0].Name != "index.html" {
		t.Fatalf("last ZIP entries = %#v, want index.html", zr.File)
	}
	r, err := zr.File[0].Open()
	if err != nil {
		t.Fatal(err)
	}
	text, err := io.ReadAll(r)
	_ = r.Close()
	if err != nil {
		t.Fatal(err)
	}
	if string(text) != "good" {
		t.Fatalf("last ZIP content = %q, want the last good build", text)
	}
	if !bytes.Equal(body, goodZip) {
		t.Fatalf("the good ZIP download changed after the failed build")
	}
	current, err := os.Readlink(filepath.Join(outputDir, "current"))
	if err != nil || current != liveBuild {
		t.Fatalf("the ZIP build changed the live current build to %q: %v", current, err)
	}
}

func TestSiteZipRetryOfAFinishedJobKeepsItsZip(t *testing.T) {
	webDir := t.TempDir()
	outputDir := t.TempDir()
	writeSiteZipBuild(t, webDir, `
mkdir -p "$ASTRO_OUT_DIR"
printf 'good' > "$ASTRO_OUT_DIR/index.html"
`)
	app, pool, store := newSiteZipApp(t, webDir, outputDir)

	status, raw := request(t, app, http.MethodPost, "/api/v1/admin/site-zip", adminToken, "")
	if status != http.StatusAccepted {
		t.Fatalf("create = %d %s, want 202", status, raw)
	}
	runSiteZipJob(t, store, pool)
	_, goodZip := downloadSiteZip(t, app, adminToken)

	// The queue runs the job again when the process ended before it recorded
	// the completion.
	writeSiteZipBuild(t, webDir, "exit 7\n")
	runSiteZipJob(t, store, pool)

	status, raw = request(t, app, http.MethodGet, "/api/v1/admin/site-zip", adminToken, "")
	if status != http.StatusOK || !bytes.Contains(raw, []byte(`"status":"ready"`)) {
		t.Fatalf("status after the retry = %d %s, want ready", status, raw)
	}
	resp, body := downloadSiteZip(t, app, adminToken)
	if resp.StatusCode != http.StatusOK || !bytes.Equal(body, goodZip) {
		t.Fatalf("download after the retry = %d, want the unchanged ZIP", resp.StatusCode)
	}
}

func TestSiteZipReplacementUsesTheFinishedFileNamedInState(t *testing.T) {
	webDir := t.TempDir()
	outputDir := t.TempDir()
	writeSiteZipBuild(t, webDir, `
mkdir -p "$ASTRO_OUT_DIR"
printf 'first' > "$ASTRO_OUT_DIR/index.html"
`)
	app, pool, store := newSiteZipApp(t, webDir, outputDir)

	status, raw := request(t, app, http.MethodPost, "/api/v1/admin/site-zip", adminToken, "")
	if status != http.StatusAccepted {
		t.Fatalf("first create = %d %s, want 202", status, raw)
	}
	firstToken := runSiteZipJob(t, store, pool)
	writeSiteZipBuild(t, webDir, `
mkdir -p "$ASTRO_OUT_DIR"
printf 'replacement' > "$ASTRO_OUT_DIR/index.html"
`)
	status, raw = request(t, app, http.MethodPost, "/api/v1/admin/site-zip", adminToken, "")
	if status != http.StatusAccepted {
		t.Fatalf("replacement create = %d %s, want 202", status, raw)
	}
	secondToken := runSiteZipJob(t, store, pool)

	firstFile := filepath.Join(outputDir, ".site-zip-"+firstToken+".zip")
	secondFile := filepath.Join(outputDir, ".site-zip-"+secondToken+".zip")
	stateBody, err := os.ReadFile(filepath.Join(outputDir, ".site-zip.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(stateBody, []byte(`"file":".site-zip-`+secondToken+`.zip"`)) {
		t.Fatalf("state = %s, want it to name the replacement file", stateBody)
	}
	if _, err := os.Stat(firstFile); !os.IsNotExist(err) {
		t.Fatalf("the replaced ZIP still exists: %v", err)
	}
	secondBody, err := os.ReadFile(secondFile)
	if err != nil {
		t.Fatalf("the finished replacement file: %v", err)
	}
	resp, download := downloadSiteZip(t, app, adminToken)
	if resp.StatusCode != http.StatusOK || !bytes.Equal(download, secondBody) {
		t.Fatalf("download = %d, want the replacement file named in the state", resp.StatusCode)
	}
	if _, err := os.Stat(filepath.Join(outputDir, "site.zip")); !os.IsNotExist(err) {
		t.Fatalf("a shared site.zip exists beside the token-named files: %v", err)
	}
}

func TestSiteZipReplacementProgressDoesNotUseTheLastBuildTotal(t *testing.T) {
	webDir := t.TempDir()
	outputDir := t.TempDir()
	writeSiteZipBuild(t, webDir, `
mkdir -p "$ASTRO_OUT_DIR"
printf 'good' > "$ASTRO_OUT_DIR/index.html"
printf '12:00:00   ├─ /a/index.html (+1ms) \n'
printf '12:00:00   ├─ /b/index.html (+1ms) \n'
`)
	app, pool, store := newSiteZipApp(t, webDir, outputDir)

	status, raw := request(t, app, http.MethodPost, "/api/v1/admin/site-zip", adminToken, "")
	if status != http.StatusAccepted {
		t.Fatalf("first create = %d %s, want 202", status, raw)
	}
	runSiteZipJob(t, store, pool)
	status, raw = request(t, app, http.MethodGet, "/api/v1/admin/site-zip", adminToken, "")
	if status != http.StatusOK || !bytes.Contains(raw, []byte(`"pages_total":2`)) {
		t.Fatalf("finished status = %d %s, want two pages", status, raw)
	}

	status, raw = request(t, app, http.MethodPost, "/api/v1/admin/site-zip", adminToken, "")
	if status != http.StatusAccepted {
		t.Fatalf("replacement create = %d %s, want 202", status, raw)
	}
	if bytes.Contains(raw, []byte(`"pages_total"`)) {
		t.Fatalf("replacement create = %s, want no page total until this build reports one", raw)
	}
}

func TestSiteZipCreateIsRateLimitedLikeADeploy(t *testing.T) {
	webDir := t.TempDir()
	outputDir := t.TempDir()
	writeSiteZipBuild(t, webDir, `
mkdir -p "$ASTRO_OUT_DIR"
printf 'good' > "$ASTRO_OUT_DIR/index.html"
`)
	app, pool, _ := newSiteZipApp(t, webDir, outputDir)
	editorID := testdb.User(t, pool, "editor")
	editorTok, _, err := auth.NewStore(pool).CreateToken(t.Context(), editorID, "test", nil)
	if err != nil {
		t.Fatal(err)
	}

	var lastStatus int
	var lastBody []byte
	for i := 0; i < 11; i++ {
		lastStatus, lastBody = request(t, app, http.MethodPost, "/api/v1/admin/site-zip", editorTok, "")
	}
	if lastStatus != http.StatusTooManyRequests {
		t.Fatalf("eleventh editor create = %d %s, want 429", lastStatus, lastBody)
	}
}

func TestSiteZipStatusKeepsTheAddressTheZipWasMadeFor(t *testing.T) {
	webDir := t.TempDir()
	outputDir := t.TempDir()
	good := `
mkdir -p "$ASTRO_OUT_DIR"
printf 'good' > "$ASTRO_OUT_DIR/index.html"
`
	writeSiteZipBuild(t, webDir, good)
	app, pool, store := newSiteZipApp(t, webDir, outputDir)

	wantAddress := func(app *fiber.App, when, address string) {
		t.Helper()
		status, raw := request(t, app, http.MethodGet, "/api/v1/admin/site-zip", adminToken, "")
		if status != http.StatusOK || !bytes.Contains(raw, []byte(`"site_url":"`+address+`"`)) {
			t.Fatalf("%s = %d %s, want site_url %q", when, status, raw, address)
		}
	}
	create := func(app *fiber.App, address string) {
		t.Helper()
		status, raw := request(t, app, http.MethodPost, "/api/v1/admin/site-zip", adminToken, "")
		if status != http.StatusAccepted || !bytes.Contains(raw, []byte(`"site_url":"`+address+`"`)) {
			t.Fatalf("create = %d %s, want 202 with site_url %q", status, raw, address)
		}
	}

	create(app, "https://site.example")
	runSiteZipJob(t, store, pool)

	moved, movedStore := newSiteZipAppAt(t, pool, webDir, outputDir, "https://moved.example")
	wantAddress(moved, "after a restart", "https://site.example")

	writeSiteZipBuild(t, webDir, "exit 7\n")
	create(moved, "https://site.example")
	runSiteZipJob(t, movedStore, pool)
	wantAddress(moved, "after a failed creation", "https://site.example")

	again, againStore := newSiteZipAppAt(t, pool, webDir, outputDir, "https://moved.example")
	wantAddress(again, "after a failed creation and a restart", "https://site.example")

	writeSiteZipBuild(t, webDir, good)
	create(again, "https://site.example")
	runSiteZipJob(t, againStore, pool)
	wantAddress(again, "after a new ZIP", "https://moved.example")
}

func TestSiteZipStatusSaysNoAddressForAZipThatRecordedNone(t *testing.T) {
	outputDir := t.TempDir()
	app, _, _ := newSiteZipApp(t, t.TempDir(), outputDir)
	for name, body := range map[string]string{
		".site-zip-old.zip": "zip",
		".site-zip.json":    `{"token":"old","file":".site-zip-old.zip","status":"ready","site_url":"https://site.example","files":1,"size_bytes":3,"created_at":"2026-01-02T03:04:05Z"}`,
	} {
		if err := os.WriteFile(filepath.Join(outputDir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	status, raw := request(t, app, http.MethodGet, "/api/v1/admin/site-zip", adminToken, "")
	if status != http.StatusOK || !bytes.Contains(raw, []byte(`"status":"ready"`)) || !bytes.Contains(raw, []byte(`"site_url":""`)) {
		t.Fatalf("status = %d %s, want ready with an empty site_url", status, raw)
	}
}

func TestSiteZipHidesTheFailedPageLikeTheDeployHistory(t *testing.T) {
	outputDir := t.TempDir()
	app, pool, _ := newSiteZipApp(t, t.TempDir(), outputDir)
	state := `{"token":"t","status":"failed","site_url":"https://site.example","failure_reason":"The site build failed.","failed_page":"/secret-draft/"}`
	if err := os.WriteFile(filepath.Join(outputDir, ".site-zip.json"), []byte(state), 0o644); err != nil {
		t.Fatal(err)
	}
	admin := testdb.User(t, pool, "administrator")
	for _, tc := range []struct {
		name, token string
		sees        bool
	}{
		{"an administrator", adminToken, true},
		{"a token that may only publish", scopedToken(t, pool, admin, auth.CapDeploysRun), false},
		{"a token that may only manage deploys", scopedToken(t, pool, admin, auth.CapDeploysManage), false},
	} {
		status, raw := request(t, app, http.MethodGet, "/api/v1/admin/site-zip", tc.token, "")
		if status != http.StatusOK || !bytes.Contains(raw, []byte("The site build failed.")) {
			t.Fatalf("%s: status = %d %s, want the failure", tc.name, status, raw)
		}
		if got := bytes.Contains(raw, []byte("/secret-draft/")); got != tc.sees {
			t.Errorf("%s sees the failed page = %v, want %v: %s", tc.name, got, tc.sees, raw)
		}
	}
}
