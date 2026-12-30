package httpapi_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"gocms/api/internal/analytics"
	"gocms/api/internal/auth"
	"gocms/api/internal/botauth"
	"gocms/api/internal/content"
	"gocms/api/internal/deploy"
	"gocms/api/internal/emailsettings"
	"gocms/api/internal/globals"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/integrations"
	"gocms/api/internal/menus"
	"gocms/api/internal/model/types"
	"gocms/api/internal/previews"
	"gocms/api/internal/redirects"
	"gocms/api/internal/releases"
	"gocms/api/internal/settings"
	"gocms/api/internal/sitecache"
	"gocms/api/internal/terms"
	"gocms/api/internal/testdb"
	"gocms/api/internal/webhooks"
)

const publicToken = "cms_public_token_for_tests"

// adminToken is an administrator's API token, created per app in newApp.
var adminToken string

func mustHostConnectionStore(t *testing.T, pool *pgxpool.Pool) *deploy.HostConnectionStore {
	t.Helper()
	store, err := deploy.NewHostConnectionStore(pool, "test session encryption key")
	if err != nil {
		t.Fatal(err)
	}
	return store
}

func newApp(t *testing.T, opts ...func(*httpapi.Deps)) (*fiber.App, *pgxpool.Pool) {
	t.Helper()
	return newAppWithPool(t, testdb.Open(t), opts...)
}

func newAppWithPool(t *testing.T, pool *pgxpool.Pool, opts ...func(*httpapi.Deps)) (*fiber.App, *pgxpool.Pool) {
	t.Helper()
	jobs, err := river.NewClient[pgx.Tx](riverpgxv5.New(pool), &river.Config{})
	if err != nil {
		t.Fatalf("river client: %v", err)
	}
	deploys := deploy.NewNotifier(jobs, deploy.Settings{})
	store := content.NewStore(pool, &testdb.Notifier{})
	settingsStore := settings.NewStore(pool, &testdb.Notifier{})
	authStore := auth.NewStore(pool)
	authStore.SetEmailJobs(jobs)
	plaintext, _, err := authStore.CreateToken(t.Context(), testdb.User(t, pool, "administrator"), "test", nil)
	if err != nil {
		t.Fatalf("create admin token: %v", err)
	}
	adminToken = plaintext
	webhookSecrets, err := webhooks.NewSecrets("test session encryption key")
	if err != nil {
		t.Fatalf("webhook secrets: %v", err)
	}
	contentModel, err := types.Model()
	if err != nil {
		t.Fatalf("content model: %v", err)
	}
	deps := httpapi.Deps{
		ContentModel:                contentModel,
		Pool:                        pool,
		Store:                       store,
		Releases:                    releases.NewStore(pool, store),
		Deploys:                     deploys,
		DeployHooks:                 deploy.NewHookStore(pool, jobs, nil),
		Auth:                        authStore,
		Redirects:                   redirects.NewStore(pool, &testdb.Notifier{}),
		Menus:                       menus.NewStore(pool, &testdb.Notifier{}),
		Globals:                     globals.NewStore(pool, &testdb.Notifier{}),
		Terms:                       terms.NewStore(pool, &testdb.Notifier{}),
		Webhooks:                    webhooks.NewStore(pool, jobs, webhookSecrets, false),
		Previews:                    previews.NewStore(pool),
		Integrations:                integrations.NewStore(pool),
		Email:                       emailsettings.NewStore(pool, emailsettings.Config{}, nil),
		Settings:                    settingsStore,
		Analytics:                   analytics.NewStore(pool),
		HostConnections:             mustHostConnectionStore(t, pool),
		PublishingHosts:             map[string]deploy.Host{"cloudflare": testPublishingHost{}},
		PublishingUploadsConfigured: true,
		SiteSettings:                settingsStore,
		SignedBots:                  botauth.NewSeenStore(pool),
		CacheHits:                   sitecache.NewHitCounter(pool),
	}
	for _, opt := range opts {
		opt(&deps)
	}
	return httpapi.New(deps), pool
}

func request(t *testing.T, app *fiber.App, method, path, token, body string) (int, []byte) {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, reader)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response body: %v", err)
	}
	return resp.StatusCode, out
}

func TestAdminRequiresAUserTokenAndLegacyPublicRouteIsGone(t *testing.T) {
	app, _ := newApp(t)

	if status, _ := request(t, app, http.MethodGet, "/api/v1/public/languages", "", ""); status != http.StatusNotFound {
		t.Fatalf("legacy public route status = %d, want 404", status)
	}
	if status, _ := request(t, app, http.MethodGet, "/api/v1/admin/entries", "", ""); status != http.StatusUnauthorized {
		t.Fatalf("admin route without token status = %d, want 401", status)
	}
	if status, _ := request(t, app, http.MethodGet, "/api/v1/admin/entries", publicToken, ""); status != http.StatusUnauthorized {
		t.Fatalf("admin route with public token status = %d, want 401", status)
	}
}

func TestAdminCreatePublicRead404UntilPublishedThen200(t *testing.T) {
	app, _ := newApp(t)
	createBody := `{"type":"post","slug":"hello-api","lang":"en","title":"Hello API"}`

	status, body := request(t, app, http.MethodPost, "/api/v1/admin/entries", adminToken, createBody)
	if status != http.StatusCreated {
		t.Fatalf("create status = %d body %s, want 201", status, body)
	}
	var created struct {
		Data content.Entry `json:"data"`
	}
	if err := json.Unmarshal(body, &created); err != nil {
		t.Fatalf("decode create response: %v", err)
	}
	if created.Data.ID.String() == "00000000-0000-0000-0000-000000000000" {
		t.Fatal("create returned a nil id")
	}
	if created.Data.Status != "draft" {
		t.Fatalf("create status field = %q, want draft", created.Data.Status)
	}

	path := "/api/public/v1/entries/post/en/hello-api"
	if status, _ := request(t, app, http.MethodGet, path, "", ""); status != http.StatusNotFound {
		t.Fatalf("public read before publish status = %d, want 404", status)
	}

	status, body = request(t, app, http.MethodPost, "/api/v1/admin/entries/"+created.Data.ID.String()+"/status", adminToken, `{"status":"published"}`)
	if status != http.StatusOK {
		t.Fatalf("publish status = %d body %s, want 200", status, body)
	}

	status, body = request(t, app, http.MethodGet, path, "", "")
	if status != http.StatusOK {
		t.Fatalf("public read after publish status = %d body %s, want 200", status, body)
	}
	var publicRead struct {
		Data content.Entry `json:"data"`
	}
	if err := json.Unmarshal(body, &publicRead); err != nil {
		t.Fatalf("decode public response: %v", err)
	}
	if publicRead.Data.ID != created.Data.ID || publicRead.Data.Title != created.Data.Title {
		t.Fatalf("public entry id/title = %s/%q", publicRead.Data.ID, publicRead.Data.Title)
	}
}

func TestErrorBodiesDoNotContainSQLOrInternalDetails(t *testing.T) {
	app, pool := newApp(t)

	createBody := `{"type":"post","slug":"safe-errors","lang":"en","title":"Safe errors"}`
	if status, body := request(t, app, http.MethodPost, "/api/v1/admin/entries", adminToken, createBody); status != http.StatusCreated {
		t.Fatalf("create fixture status = %d body %s", status, body)
	}

	cases := []struct {
		name       string
		method     string
		path       string
		body       string
		wantStatus int
	}{
		{"invalid slug", http.MethodPost, "/api/v1/admin/entries", `{"type":"post","slug":"BAD_SLUG","lang":"en","title":"Bad"}`, http.StatusUnprocessableEntity},
		{"unknown language", http.MethodPost, "/api/v1/admin/entries", `{"type":"post","slug":"unknown-lang","lang":"xx","title":"Unknown"}`, http.StatusUnprocessableEntity},
		{"duplicate slug", http.MethodPost, "/api/v1/admin/entries", createBody, http.StatusConflict},
		{"invalid id", http.MethodGet, "/api/v1/admin/entries/not-a-uuid", "", http.StatusBadRequest},
	}
	for _, tc := range cases {
		status, body := request(t, app, tc.method, tc.path, adminToken, tc.body)
		if status != tc.wantStatus {
			t.Errorf("%s status = %d body %s, want %d", tc.name, status, body, tc.wantStatus)
		}
		assertSafeErrorBody(t, tc.name, body)
	}

	pool.Close()
	status, body := request(t, app, http.MethodGet, "/api/public/v1/languages", publicToken, "")
	if status != http.StatusInternalServerError {
		t.Fatalf("closed database status = %d body %s, want 500", status, body)
	}
	var internal struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(body, &internal); err != nil {
		t.Fatalf("decode internal error response: %v", err)
	}
	if internal.Error != "internal error" {
		t.Fatalf("internal error response = %q, want generic internal error", internal.Error)
	}
	assertSafeErrorBody(t, "internal error", body)

	status, body = request(t, app, http.MethodPost, "/api/v1/admin/deploys", adminToken, "")
	if status != http.StatusInternalServerError {
		t.Fatalf("deploy trigger with closed database status = %d body %s, want 500", status, body)
	}
	if err := json.Unmarshal(body, &internal); err != nil {
		t.Fatalf("decode deploy trigger error response: %v", err)
	}
	if internal.Error != "internal error" {
		t.Fatalf("deploy trigger error response = %q, want generic internal error", internal.Error)
	}
	assertSafeErrorBody(t, "deploy trigger internal error", body)
}

func assertSafeErrorBody(t *testing.T, name string, body []byte) {
	t.Helper()
	lower := strings.ToLower(string(body))
	for _, forbidden := range []string{"sqlstate", "duplicate key", "entries_lang_fkey", "pgconn", "goroutine", "stack trace", "connection refused", "pool is closed"} {
		if strings.Contains(lower, forbidden) {
			t.Errorf("%s error body contains %q: %s", name, forbidden, body)
		}
	}
	var decoded struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(body, &decoded); err != nil {
		t.Errorf("%s error body is not JSON: %v (%s)", name, err, body)
	}
}
