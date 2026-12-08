package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/db"
	"gocms/api/internal/media"
	"gocms/api/internal/menus"
	"gocms/api/internal/redirects"
	"gocms/api/internal/settings"
	"gocms/api/internal/terms"
)

var (
	migrateOnce sync.Once
	migrateErr  error
)

type testNotifier struct{}

func (testNotifier) PublicContentChangedTx(ctx context.Context, tx pgx.Tx, tags []string) error {
	for _, tag := range tags {
		if _, err := tx.Exec(ctx, `INSERT INTO pending_publish_tags (tag) VALUES ($1)
			ON CONFLICT (tag) DO UPDATE SET changed_at = now()`, tag); err != nil {
			return err
		}
	}
	return nil
}

func testApp(t *testing.T) (*fiber.App, *pgxpool.Pool) {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	pool, err := db.Open(ctx, url)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	migrateOnce.Do(func() { migrateErr = db.Migrate(ctx, pool) })
	if migrateErr != nil {
		pool.Close()
		t.Fatalf("migrate test database: %v", migrateErr)
	}
	t.Cleanup(pool.Close)

	notifier := testNotifier{}
	redirectStore := redirects.NewStore(pool, notifier)
	settingsStore := settings.NewStore(pool, notifier)
	return New(Deps{
		Settings:     settingsStore,
		SiteSettings: settingsStore,
		Pool:         pool,
		Store:        content.NewStore(pool, notifier),
		Redirects:    redirectStore,
		Menus:        menus.NewStore(pool, notifier),
		Terms:        terms.NewStore(pool, notifier),
		Media:        media.NewStore(pool, nil, notifier),
		Auth:         auth.NewStore(pool),
		PublicToken:  "public-token-123456",
		SiteURL:      "https://example.test",
	}), pool
}

func apiRequest(t *testing.T, app *fiber.App, method, path, token string, body any) (int, []byte) {
	t.Helper()
	status, raw, _ := apiRequestHeader(t, app, method, path, token, body, nil)
	return status, raw
}

func apiRequestHeader(t *testing.T, app *fiber.App, method, path, token string, body any, header http.Header) (int, []byte, http.Header) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		reader = bytes.NewReader(data)
	}
	req := httptest.NewRequest(method, path, reader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range header {
		req.Header[k] = v
	}
	resp, err := app.Test(req, fiber.TestConfig{Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	return resp.StatusCode, data, resp.Header
}

func decodeData[T any](t *testing.T, raw []byte) T {
	t.Helper()
	var envelope struct {
		Data  T      `json:"data"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		t.Fatalf("decode response %s: %v", raw, err)
	}
	return envelope.Data
}

func TestRedirectAPI(t *testing.T) {
	app, pool := testApp(t)
	authStore := auth.NewStore(pool)
	editor, err := authStore.CreateUser(context.Background(), uuid.NewString()+"@example.test", "Editor", auth.RoleEditor)
	if err != nil {
		t.Fatalf("create editor: %v", err)
	}
	admin, _, err := authStore.CreateToken(context.Background(), editor.ID, "test", nil)
	if err != nil {
		t.Fatalf("create token: %v", err)
	}
	public := "public-token-123456"
	source := "/api-old-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:16] + "/"

	status, _ := apiRequest(t, app, http.MethodPost, "/api/v1/admin/redirects", admin,
		map[string]any{"source_path": "missing-slash", "target": "/new/", "status": 301})
	if status != fiber.StatusUnprocessableEntity {
		t.Fatalf("invalid create status = %d, want 422", status)
	}

	loopStatus, loopBody := apiRequest(t, app, http.MethodPost, "/api/v1/admin/redirects", admin,
		map[string]any{"source_path": "/*", "target": "/", "status": 301})
	if loopStatus != fiber.StatusUnprocessableEntity || !strings.Contains(string(loopBody), `"field":"target"`) {
		t.Fatalf("self-redirect create = %d %s, want 422 naming target", loopStatus, loopBody)
	}

	status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/redirects", admin,
		map[string]any{"source_path": source, "target": "/api-new/", "status": 301})
	if status != fiber.StatusCreated {
		t.Fatalf("create status = %d body %s, want 201", status, raw)
	}
	created := decodeData[redirects.Redirect](t, raw)
	if created.SourcePath != source {
		t.Fatalf("created source = %q, want %q", created.SourcePath, source)
	}

	status, raw = apiRequest(t, app, http.MethodGet, "/api/v1/public/redirects", public, nil)
	if status != fiber.StatusOK {
		t.Fatalf("public list status = %d, want 200", status)
	}
	list := decodeData[[]redirects.Redirect](t, raw)
	found := false
	for _, r := range list {
		if r.ID == created.ID {
			found = true
		}
	}
	if !found {
		t.Fatal("created redirect missing from public list")
	}

	status, raw = apiRequest(t, app, http.MethodPut, "/api/v1/admin/redirects/"+created.ID.String(), admin,
		map[string]any{"source_path": source, "target": "https://example.com/new", "status": 307})
	if status != fiber.StatusOK {
		t.Fatalf("update status = %d body %s, want 200", status, raw)
	}
	updated := decodeData[redirects.Redirect](t, raw)
	if updated.Status != 307 || updated.Target != "https://example.com/new" {
		t.Fatalf("unexpected update: %+v", updated)
	}

	missing := "/api-missing-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:16] + "/"
	status, raw = apiRequest(t, app, http.MethodPost, "/api/v1/public/not-found", public, map[string]any{"path": missing})
	if status != fiber.StatusCreated {
		t.Fatalf("not-found status = %d body %s, want 201", status, raw)
	}
	hit := decodeData[redirects.NotFound](t, raw)
	if hit.Path != missing || hit.Hits != 1 {
		t.Fatalf("unexpected not-found hit: %+v", hit)
	}
	topPath := "/api-missing-top-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:16] + "/"
	var maxHits int64
	if err := pool.QueryRow(context.Background(), `SELECT coalesce(max(hits), 0) FROM not_found_log`).Scan(&maxHits); err != nil {
		t.Fatalf("read max hits: %v", err)
	}
	if _, err := pool.Exec(context.Background(), `INSERT INTO not_found_log (path, hits) VALUES ($1, $2)`, topPath, maxHits+1); err != nil {
		t.Fatalf("seed top hit: %v", err)
	}
	status, raw = apiRequest(t, app, http.MethodGet, "/api/v1/admin/not-found", admin, nil)
	if status != fiber.StatusOK {
		t.Fatalf("admin not-found status = %d, want 200", status)
	}
	hits := decodeData[[]redirects.NotFound](t, raw)
	if len(hits) == 0 || hits[0].Path != topPath {
		t.Fatalf("top not-found row = %+v, want path %q", hits, topPath)
	}

	status, _ = apiRequest(t, app, http.MethodDelete, "/api/v1/admin/redirects/"+created.ID.String(), admin, nil)
	if status != fiber.StatusNoContent {
		t.Fatalf("delete status = %d, want 204", status)
	}

	status, _ = apiRequest(t, app, http.MethodGet, "/api/v1/public/redirects", "", nil)
	if status != fiber.StatusUnauthorized {
		t.Fatalf("unauthenticated public list status = %d, want 401", status)
	}
}

func TestRedirectSuggestionsAPIClampsLimit(t *testing.T) {
	app, pool := testApp(t)
	authStore := auth.NewStore(pool)
	editor, err := authStore.CreateUser(context.Background(), uuid.NewString()+"@example.test", "Editor", auth.RoleEditor)
	if err != nil {
		t.Fatalf("create editor: %v", err)
	}
	admin, _, err := authStore.CreateToken(context.Background(), editor.ID, "test", nil)
	if err != nil {
		t.Fatalf("create token: %v", err)
	}
	seed := strings.ReplaceAll(uuid.NewString(), "-", "")[:16]
	if _, err := pool.Exec(context.Background(), `INSERT INTO not_found_log (path, hits)
		SELECT '/suggest-'||$1||'-'||gs||'/', 1000000000000-gs FROM generate_series(1, 105) gs`, seed); err != nil {
		t.Fatalf("seed not-found suggestions: %v", err)
	}

	status, raw := apiRequest(t, app, http.MethodGet, "/api/v1/admin/redirects/suggestions?limit=1000", admin, nil)
	if status != fiber.StatusOK {
		t.Fatalf("suggestions status = %d body %s, want 200", status, raw)
	}
	list := decodeData[[]redirects.Suggestion](t, raw)
	if len(list) != 100 {
		t.Fatalf("suggestions len = %d, want clamped limit 100", len(list))
	}
	if list[0].Path != "/suggest-"+seed+"-1/" {
		t.Fatalf("first suggestion path = %q, want most-hit seeded path", list[0].Path)
	}
	if list[0].SuggestedTargets == nil {
		t.Fatal("suggested targets encoded as null, want an array")
	}
}

func TestNotFoundAPIValidation(t *testing.T) {
	app, _ := testApp(t)
	for _, path := range []string{"missing", "/" + strings.Repeat("a", 200), "/bad\npath"} {
		status, _ := apiRequest(t, app, http.MethodPost, "/api/v1/public/not-found", "public-token-123456",
			map[string]any{"path": path})
		if status != fiber.StatusUnprocessableEntity {
			t.Errorf("path %q status = %d, want 422", path, status)
		}
	}
}
