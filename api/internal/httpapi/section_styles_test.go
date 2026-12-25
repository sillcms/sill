package httpapi_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"gocms/api/internal/auth"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/testdb"
)

func TestSectionStylesComeFromTheRenderer(t *testing.T) {
	renderer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != httpapi.SectionStylesPath {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"theme":"site","server_theme":"starter","styles":{` +
			`"sectionCards":[{"key":"diagram","label":"Diagram","description":"Cards joined by arrows."},{"key":"Bad Key","label":"x"},{"key":"tiles","label":" "}],` +
			`"blockquote":[{"key":"wide","label":"Wide"}]}}`))
	}))
	defer renderer.Close()
	app, pool := newApp(t, func(d *httpapi.Deps) { d.RenderOrigin = renderer.URL + "/" })
	store := auth.NewStore(pool)
	author := testdb.User(t, pool, "author")
	full := tokenForUser(t, store, author, nil)

	status, raw := request(t, app, http.MethodGet, "/api/v1/admin/section-styles", full, "")
	want := `{"data":{"theme":"site","server_theme":"starter","styles":{"sectionCards":[{"key":"diagram","label":"Diagram","description":"Cards joined by arrows."}]}}}`
	if status != http.StatusOK || !sameJSON(t, raw, want) {
		t.Fatalf("section styles: %d %s, want %s", status, raw, want)
	}

	scoped := tokenForUser(t, store, author, []string{string(auth.CapMediaUpload)})
	if status, raw := request(t, app, http.MethodGet, "/api/v1/admin/section-styles", scoped, ""); status != http.StatusForbidden {
		t.Errorf("token without entries:read: %d %s, want 403", status, raw)
	}
}

func TestSectionStylesShareOneRendererRead(t *testing.T) {
	var hits atomic.Int32
	renderer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"theme":"site","styles":{}}`))
	}))
	defer renderer.Close()
	app, pool := newApp(t, func(d *httpapi.Deps) { d.RenderOrigin = renderer.URL })
	store := auth.NewStore(pool)
	editor := tokenForUser(t, store, testdb.User(t, pool, "editor"), nil)
	author := tokenForUser(t, store, testdb.User(t, pool, "author"), nil)

	for range 3 {
		status, raw := request(t, app, http.MethodGet, "/api/v1/admin/section-styles", editor, "")
		if status != http.StatusOK {
			t.Fatalf("section styles: %d %s, want 200", status, raw)
		}
	}
	if status, raw := request(t, app, http.MethodGet, "/api/v1/admin/section-styles", author, ""); status != http.StatusOK {
		t.Fatalf("another caller: %d %s, want 200", status, raw)
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("renderer reads = %d, want 1", got)
	}
}

func TestSectionStylesMalformedRendererAnswer(t *testing.T) {
	body := `null`
	renderer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	defer renderer.Close()
	app, pool := newApp(t, func(d *httpapi.Deps) { d.RenderOrigin = renderer.URL })
	token := tokenForUser(t, auth.NewStore(pool), testdb.User(t, pool, "editor"), nil)

	for _, malformed := range []string{
		`null`,
		`{}`,
		`{"theme":"site"}`,
		`{"theme":"site","styles":null}`,
		`{"theme":"","styles":{}}`,
	} {
		body = malformed
		status, raw := request(t, app, http.MethodGet, "/api/v1/admin/section-styles", token, "")
		if status != http.StatusServiceUnavailable {
			t.Errorf("malformed %s: %d %s, want 503", malformed, status, raw)
		}
	}
	body = `{"theme":"site","styles":{}}`
	status, raw := request(t, app, http.MethodGet, "/api/v1/admin/section-styles", token, "")
	if status != http.StatusOK || !sameJSON(t, raw, `{"data":{"theme":"site","styles":{}}}`) {
		t.Errorf("empty styles object: %d %s, want 200", status, raw)
	}
}

func TestSectionStylesRendererDown(t *testing.T) {
	renderer := httptest.NewServer(http.NotFoundHandler())
	origin := renderer.URL
	renderer.Close()
	app, pool := newApp(t, func(d *httpapi.Deps) { d.RenderOrigin = origin })
	status, raw := request(t, app, http.MethodGet, "/api/v1/admin/section-styles", tokenForUser(t, auth.NewStore(pool), testdb.User(t, pool, "editor"), nil), "")
	if status != http.StatusServiceUnavailable || strings.Contains(string(raw), "127.0.0.1") || strings.Contains(string(raw), "refused") {
		t.Errorf("renderer down: %d %s, want 503 without internal detail", status, raw)
	}
}
