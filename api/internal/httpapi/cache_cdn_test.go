package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"gocms/api/internal/auth"
	"gocms/api/internal/deploy"
	"gocms/api/internal/logging"
	"gocms/api/internal/settings"
	"gocms/api/internal/testdb"
)

func TestCacheCDNAPI(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()

	const token = "Bearer cdn-secret-token-1234"
	var hits atomic.Int32
	var reply atomic.Int32
	reply.Store(http.StatusOK)
	cdnServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get("Authorization") != token {
			t.Errorf("test request auth = %q, want the configured token", r.Header.Get("Authorization"))
		}
		w.WriteHeader(int(reply.Load()))
		_, _ = w.Write([]byte(`{"errors":["raw-cdn-body-marker"]}`))
	}))
	defer cdnServer.Close()
	purgeURL := cdnServer.URL + "/zones/zone-secret-id/purge_cache?key=url-secret"
	cdn := deploy.NewCDNPurgePublisher(deploy.CDNPurgeSettings{
		URL: logging.Secret(purgeURL), Method: http.MethodPost,
		AuthHeader: "Authorization", Auth: logging.Secret(token), Field: "tags",
	})

	jobs, err := river.NewClient[pgx.Tx](riverpgxv5.New(pool), &river.Config{})
	if err != nil {
		t.Fatalf("river client: %v", err)
	}
	notifier := deploy.NewNotifier(jobs, deploy.Settings{Debounce: 5 * time.Second})
	store := settings.NewStore(pool, notifier)
	store.CDNTest = func(ctx context.Context) error { return cdn.Test(ctx, "sill-connection-test") }
	authStore := auth.NewStore(pool)
	app := New(Deps{Pool: pool, Auth: authStore, Settings: store, Deploys: notifier})

	tokenFor := func(role auth.Role) string {
		t.Helper()
		u, err := authStore.CreateUser(ctx, uuid.NewString()+"@example.test", "User", role)
		if err != nil {
			t.Fatalf("create %s: %v", role, err)
		}
		tok, _, err := authStore.CreateToken(ctx, u.ID, "test", nil)
		if err != nil {
			t.Fatalf("create token: %v", err)
		}
		return tok
	}
	adminTok := tokenFor(auth.RoleAdministrator)
	editorTok := tokenFor(auth.RoleEditor)

	off := map[string]any{"enabled": false}
	for _, tc := range []struct {
		method, path string
		body         any
	}{
		{http.MethodPut, "/api/v1/admin/cache/cdn", off},
		{http.MethodPost, "/api/v1/admin/cache/cdn/test", nil},
	} {
		if status, raw := apiRequest(t, app, tc.method, tc.path, editorTok, tc.body); status != fiber.StatusForbidden {
			t.Fatalf("editor %s %s = %d %s, want 403", tc.method, tc.path, status, raw)
		}
	}
	if hits.Load() != 0 {
		t.Fatalf("CDN hits after refused calls = %d, want 0", hits.Load())
	}

	// Purging starts on and configured.
	status, raw := apiRequest(t, app, http.MethodGet, "/api/v1/admin/cache", adminTok, nil)
	if status != fiber.StatusOK {
		t.Fatalf("GET /cache = %d %s", status, raw)
	}
	if got := decodeData[settings.CacheStatus](t, raw).CDN; !got.Configured || !got.Enabled || got.LastPurge != nil {
		t.Fatalf("initial cdn status = %+v, want configured, enabled, no purge yet", got)
	}

	status, raw = apiRequest(t, app, http.MethodPut, "/api/v1/admin/cache/cdn", adminTok, off)
	if status != fiber.StatusOK {
		t.Fatalf("PUT /cache/cdn off = %d %s", status, raw)
	}
	if got := decodeData[settings.CacheStatus](t, raw).CDN; got.Enabled {
		t.Fatalf("cdn status after off = %+v, want disabled", got)
	}
	if on, err := settings.CDNPurgeEnabled(ctx, pool); err != nil || on {
		t.Fatalf("CDNPurgeEnabled = %v, %v; want false", on, err)
	}
	var jobs0 int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM river_job`).Scan(&jobs0); err != nil {
		t.Fatal(err)
	}
	if jobs0 != 0 {
		t.Fatalf("toggling queued %d deploy jobs, want 0", jobs0)
	}
	if status, raw := apiRequest(t, app, http.MethodPut, "/api/v1/admin/cache/cdn", adminTok, map[string]any{}); status != fiber.StatusUnprocessableEntity {
		t.Fatalf("PUT /cache/cdn without enabled = %d %s, want 422", status, raw)
	}

	// The test reports the error class only: no token, URL or CDN response.
	reply.Store(http.StatusForbidden)
	status, raw = apiRequest(t, app, http.MethodPost, "/api/v1/admin/cache/cdn/test", adminTok, nil)
	if status != fiber.StatusOK {
		t.Fatalf("POST /cache/cdn/test = %d %s", status, raw)
	}
	if got := decodeData[settings.CDNTestResult](t, raw); got.OK || got.Error != "unauthorized" {
		t.Fatalf("test result = %+v, want unauthorized", got)
	}
	for _, secret := range []string{"cdn-secret-token-1234", "zone-secret-id", "url-secret", cdnServer.URL, "raw-cdn-body-marker"} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("test response %s echoes %q", raw, secret)
		}
	}
	if hits.Load() != 1 {
		t.Fatalf("CDN hits = %d, want 1", hits.Load())
	}

	// A second test within the minute is refused before the CDN is called.
	status, raw, headers := apiRequestHeader(t, app, http.MethodPost, "/api/v1/admin/cache/cdn/test", adminTok, nil, nil)
	if status != fiber.StatusTooManyRequests || headers.Get(fiber.HeaderRetryAfter) == "" {
		t.Fatalf("second test = %d %s %v, want 429 with Retry-After", status, raw, headers)
	}
	if hits.Load() != 1 {
		t.Fatalf("CDN hits after rate-limited test = %d, want 1", hits.Load())
	}

	// After the cooldown a passing test reports ok.
	if _, err := pool.Exec(ctx, `UPDATE cache_clear_state SET cdn_tested_at = now() - interval '61 seconds'`); err != nil {
		t.Fatal(err)
	}
	reply.Store(http.StatusOK)
	status, raw = apiRequest(t, app, http.MethodPost, "/api/v1/admin/cache/cdn/test", adminTok, nil)
	if got := decodeData[settings.CDNTestResult](t, raw); status != fiber.StatusOK || !got.OK || got.Error != "" {
		t.Fatalf("test after cooldown = %d %+v, want ok", status, got)
	}

	// The last purge comes from deploys.
	if _, err := pool.Exec(ctx, `INSERT INTO deploys (status, detail, finished_at) VALUES ('failed', 'cdn purge returned 403', now())`); err != nil {
		t.Fatal(err)
	}
	_, raw = apiRequest(t, app, http.MethodGet, "/api/v1/admin/cache", adminTok, nil)
	if got := decodeData[settings.CacheStatus](t, raw).CDN.LastPurge; got == nil || got.Status != "failed" || got.FinishedAt == nil {
		t.Fatalf("last purge = %+v, want the failed deploy", got)
	}

	// A newer hook run never ran the CDN publisher, so it is not a purge.
	if _, err := pool.Exec(ctx, `INSERT INTO deploys (kind, status, hook_name, finished_at) VALUES ('hook', 'succeeded', 'backup', now())`); err != nil {
		t.Fatal(err)
	}
	_, raw = apiRequest(t, app, http.MethodGet, "/api/v1/admin/cache", adminTok, nil)
	if got := decodeData[settings.CacheStatus](t, raw).CDN.LastPurge; got == nil || got.Status != "failed" {
		t.Fatalf("last purge after a hook run = %+v, want the failed publish", got)
	}
}

func TestCacheCDNAPINotConfigured(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	authStore := auth.NewStore(pool)
	app := New(Deps{Pool: pool, Auth: authStore, Settings: settings.NewStore(pool, deploy.NotifierFunc(deploy.RecordTagsTx))})
	u, err := authStore.CreateUser(ctx, uuid.NewString()+"@example.test", "Admin", auth.RoleAdministrator)
	if err != nil {
		t.Fatal(err)
	}
	tok, _, err := authStore.CreateToken(ctx, u.ID, "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	_, raw := apiRequest(t, app, http.MethodGet, "/api/v1/admin/cache", tok, nil)
	if got := decodeData[settings.CacheStatus](t, raw).CDN; got.Configured {
		t.Fatalf("cdn status = %+v, want not configured", got)
	}
	if status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/cache/cdn/test", tok, nil); status != fiber.StatusConflict {
		t.Fatalf("test without a CDN = %d %s, want 409", status, raw)
	}
	if status, raw := apiRequest(t, app, http.MethodPut, "/api/v1/admin/cache/cdn", tok, map[string]any{"enabled": false}); status != fiber.StatusConflict {
		t.Fatalf("toggle without a CDN = %d %s, want 409", status, raw)
	}
}
