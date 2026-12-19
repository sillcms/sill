package httpapi_test

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/httpapi"
	"gocms/api/internal/sitecache"
)

// searchCall sends a public search as client, a forwarded address.
func searchCall(t *testing.T, app *fiber.App, path, client string) (int, http.Header) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if client != "" {
		req.Header.Set("X-Forwarded-For", client)
	}
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode, resp.Header
}

func searchPath(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	code := "x" + strings.ReplaceAll(uuid.NewString(), "-", "")[:8]
	if _, err := pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix, is_default) VALUES ($1, $1, false)`, code); err != nil {
		t.Fatalf("insert language: %v", err)
	}
	return "/api/public/v1/search?lang=" + code + "&q=" + url.QueryEscape("zebra")
}

func TestPublicSearchIsLimitedPerClient(t *testing.T) {
	trusted, err := sitecache.ParseTrustedProxies([]string{"0.0.0.0/32"}) // app.Test connects from 0.0.0.0
	if err != nil {
		t.Fatal(err)
	}
	app, pool := newApp(t, func(d *httpapi.Deps) { d.PublicSearchRate = 60; d.TrustedProxies = trusted })
	path := searchPath(t, pool)
	send := func(client string) (int, http.Header) { return searchCall(t, app, path, client) }
	for i := range 60 {
		status, header := send("203.0.113.1")
		if status != http.StatusOK || header.Get("RateLimit-Remaining") != strconv.Itoa(59-i) {
			t.Fatalf("search %d = %d, RateLimit-Remaining %q, want 200 and %d", i+1, status, header.Get("RateLimit-Remaining"), 59-i)
		}
	}
	if status, header := send("203.0.113.1"); status != http.StatusTooManyRequests || header.Get("Retry-After") == "" {
		t.Fatalf("61st search = %d, Retry-After %q, want 429", status, header.Get("Retry-After"))
	}
	if status, _ := send("203.0.113.2"); status != http.StatusOK {
		t.Fatalf("second client = %d, want 200", status)
	}
}

func TestPublicSearchLimitZeroIsOff(t *testing.T) {
	app, pool := newApp(t)
	path := searchPath(t, pool)
	for i := range 70 {
		status, header := searchCall(t, app, path, "")
		if status != http.StatusOK || header.Get("RateLimit-Limit") != "" {
			t.Fatalf("search %d = %d headers %v, want 200 with the limit off", i+1, status, header)
		}
	}
}

func TestAdminSearchAndEntrySavesAreLimitedPerUser(t *testing.T) {
	app, _ := newApp(t, func(d *httpapi.Deps) { d.AdminSearchRate = 2; d.EntrySaveRate = 3 })
	// A search without q is a 422 after the limiter, so the test needs no media store.
	for i := range 2 {
		if status, _ := request(t, app, http.MethodGet, "/api/v1/admin/search", adminToken, ""); status != http.StatusUnprocessableEntity {
			t.Fatalf("admin search %d = %d, want 422", i+1, status)
		}
	}
	if status, _ := request(t, app, http.MethodGet, "/api/v1/admin/search", adminToken, ""); status != http.StatusTooManyRequests {
		t.Fatalf("third admin search = %d, want 429", status)
	}
	// Create, update and autosave share one count; an invalid body still counts.
	id := "00000000-0000-0000-0000-000000000001"
	calls := []struct{ method, path string }{
		{http.MethodPost, "/api/v1/admin/entries"},
		{http.MethodPut, "/api/v1/admin/entries/" + id},
		{http.MethodPut, "/api/v1/admin/entries/" + id + "?autosave=1"},
	}
	for _, call := range calls {
		if status, _ := request(t, app, call.method, call.path, adminToken, `{}`); status == http.StatusTooManyRequests {
			t.Fatalf("%s %s refused before the limit", call.method, call.path)
		}
	}
	for _, call := range calls {
		if status, _ := request(t, app, call.method, call.path, adminToken, `{}`); status != http.StatusTooManyRequests {
			t.Fatalf("%s %s past the limit = %d, want 429", call.method, call.path, status)
		}
	}
}
