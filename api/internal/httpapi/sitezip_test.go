package httpapi_test

import (
	"bytes"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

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
			BuildCmd: "true", Timeout: 5 * time.Second, APIURL: "http://api.test",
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
