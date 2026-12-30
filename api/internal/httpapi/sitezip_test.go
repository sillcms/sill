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
	var store *deploy.SiteZipStore
	pool := testdb.Open(t)
	app, _ := newAppWithPool(t, pool, func(d *httpapi.Deps) {
		jobs, err := river.NewClient[pgx.Tx](riverpgxv5.New(pool), &river.Config{})
		if err != nil {
			t.Fatalf("river client: %v", err)
		}
		publisher := &deploy.StaticPublisher{
			Pool: pool, OutputDir: outputDir, WebDir: webDir,
			BuildCmd: "./build.sh", Timeout: 5 * time.Second, APIURL: "http://api.test",
		}
		store = deploy.NewSiteZipStore(pool, jobs, publisher, "https://site.example")
		d.SiteZips = store
	})
	return app, pool, store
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
	for _, methodPath := range [][2]string{
		{http.MethodGet, "/api/v1/admin/site-zip"},
		{http.MethodPost, "/api/v1/admin/site-zip"},
		{http.MethodGet, "/api/v1/admin/site-zip/download"},
	} {
		status, _ := request(t, app, methodPath[0], methodPath[1], authorTok, "")
		if status != http.StatusForbidden {
			t.Fatalf("author %s %s = %d, want 403", methodPath[0], methodPath[1], status)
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

func runSiteZipJob(t *testing.T, store *deploy.SiteZipStore, pool *pgxpool.Pool) {
	t.Helper()
	var token string
	if err := pool.QueryRow(t.Context(), `SELECT args->>'token' FROM river_job WHERE kind = 'site_zip' ORDER BY id DESC`).Scan(&token); err != nil {
		t.Fatalf("read site ZIP job token: %v", err)
	}
	worker := deploy.NewSiteZipWorker(store)
	if err := worker.Work(t.Context(), &river.Job[deploy.SiteZipArgs]{
		JobRow: &rivertype.JobRow{Attempt: 1, MaxAttempts: 3},
		Args:   deploy.SiteZipArgs{Token: token},
	}); err != nil {
		t.Fatalf("site ZIP worker: %v", err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE river_job SET state = 'completed', finalized_at = now() WHERE kind = 'site_zip'`); err != nil {
		t.Fatal(err)
	}
}

func downloadSiteZip(t *testing.T, app *fiber.App, token string) (*http.Response, []byte) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/site-zip/download", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, body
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

	status, raw := request(t, app, http.MethodPost, "/api/v1/admin/site-zip", adminToken, "")
	if status != http.StatusAccepted || !bytes.Contains(raw, []byte(`"status":"running"`)) || !bytes.Contains(raw, []byte(`"site_url":"https://site.example"`)) {
		t.Fatalf("POST /site-zip = %d %s, want 202 running for the site", status, raw)
	}
	runSiteZipJob(t, store, pool)

	if _, err := os.Lstat(filepath.Join(outputDir, "current")); !os.IsNotExist(err) {
		t.Fatalf("creating the ZIP changed the live current build: %v", err)
	}
	status, raw = request(t, app, http.MethodGet, "/api/v1/admin/site-zip", adminToken, "")
	if status != http.StatusOK || !bytes.Contains(raw, []byte(`"status":"ready"`)) || !bytes.Contains(raw, []byte(`"files":3`)) || !bytes.Contains(raw, []byte(`"created_at"`)) {
		t.Fatalf("ready status = %d %s, want ready with 3 files and a creation time", status, raw)
	}

	resp, body := downloadSiteZip(t, app, adminToken)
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
