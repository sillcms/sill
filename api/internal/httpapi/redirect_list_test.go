package httpapi_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/httpapi"
	"gocms/api/internal/sitecache"
)

func buildRedirects(t *testing.T, app *fiber.App, method, client string) (int, http.Header, string) {
	t.Helper()
	req := httptest.NewRequest(method, "/api/public/v1/redirects", nil)
	req.Header.Set("X-Forwarded-For", client)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, resp.Header, string(body)
}

func TestBuildRedirectListIsLimitedPerClient(t *testing.T) {
	trusted, err := sitecache.ParseTrustedProxies([]string{"0.0.0.0/32"}) // app.Test connects from 0.0.0.0
	if err != nil {
		t.Fatal(err)
	}
	app, _ := newApp(t, func(d *httpapi.Deps) { d.TrustedProxies = trusted })
	for i := range httpapi.RedirectListRate {
		method := http.MethodGet
		if i%2 == 1 {
			method = http.MethodHead // counts in the same window
		}
		if status, _, body := buildRedirects(t, app, method, "203.0.113.1"); status != http.StatusOK {
			t.Fatalf("request %d = %d %s, want 200", i+1, status, body)
		}
	}
	status, header, body := buildRedirects(t, app, http.MethodGet, "203.0.113.1")
	if status != http.StatusTooManyRequests || header.Get("Retry-After") == "" || !strings.Contains(body, "rate_limited") {
		t.Fatalf("request over the limit = %d %s, want 429 with Retry-After", status, body)
	}
	if status, _, _ := buildRedirects(t, app, http.MethodGet, "203.0.113.2"); status != http.StatusOK {
		t.Fatalf("another client = %d, want 200", status)
	}
}

func TestBuildRedirectListIsReadOnceForManyRequests(t *testing.T) {
	app, pool := newApp(t)
	add := func(path string) {
		t.Helper()
		if _, err := pool.Exec(t.Context(), `INSERT INTO redirects (id, source_path, target, status) VALUES ($1, $2, '/new/', 301)`, uuid.New(), path); err != nil {
			t.Fatal(err)
		}
	}
	add("/first/")
	_, _, first := buildRedirects(t, app, http.MethodGet, "")
	if !strings.Contains(first, `"source_path":"/first/"`) {
		t.Fatalf("list = %s, want the redirect", first)
	}
	add("/second/")
	if status, _, second := buildRedirects(t, app, http.MethodGet, ""); status != http.StatusOK || second != first {
		t.Fatalf("list right after the first = %d %s, want the same answer without a new read", status, second)
	}
}
