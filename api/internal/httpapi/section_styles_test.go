package httpapi_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gocms/api/internal/auth"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/sitecache"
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

func TestSectionStylesAreForgottenOnThemeSave(t *testing.T) {
	var useAfter atomic.Bool
	var hits atomic.Int32
	renderer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		theme := "before"
		if useAfter.Load() {
			theme = "after"
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"theme":"` + theme + `","styles":{}}`))
	}))
	defer renderer.Close()
	stylesCache := &httpapi.SectionStylesCache{}
	app, pool := newApp(t, func(d *httpapi.Deps) {
		d.RenderOrigin = renderer.URL
		d.SectionStyles = stylesCache
	})
	token := tokenForUser(t, auth.NewStore(pool), testdb.User(t, pool, "editor"), nil)
	readTheme := func() (int, string) {
		status, raw := request(t, app, http.MethodGet, "/api/v1/admin/section-styles", token, "")
		if status != http.StatusOK {
			return status, ""
		}
		return status, decodeData[httpapi.SectionStyles](t, raw).Theme
	}

	status, theme := readTheme()
	if status != http.StatusOK || theme != "before" {
		t.Fatalf("first section styles = %d theme %q, want the before theme", status, theme)
	}
	status, theme = readTheme()
	if status != http.StatusOK || theme != "before" || hits.Load() != 1 {
		t.Fatalf("cached section styles = %d theme %q after %d renderer reads, want the before theme from one read", status, theme, hits.Load())
	}

	channel := sitecache.NotifyChannel
	listenerCtx, stopListener := context.WithCancel(t.Context())
	defer stopListener()
	listening := make(chan struct{}, 1)
	listener := &sitecache.NotifyListener{
		Pool: pool, Store: sitecache.NewMemoryStore(1 << 20), Channel: channel,
		OnSettingsChange: func() {
			stylesCache.Forget()
			select {
			case listening <- struct{}{}:
			default:
			}
		},
	}
	go func() { _ = listener.Run(listenerCtx) }()
	// A save from before the listener's first connect sent it nothing, so the
	// answer kept until then is forgotten once.
	select {
	case <-listening:
	case <-time.After(5 * time.Second):
		t.Fatal("the first connect of the listener did not forget the section styles")
	}
	status, theme = readTheme()
	if status != http.StatusOK || theme != "before" || hits.Load() != 2 {
		t.Fatalf("section styles after the first connect = %d theme %q after %d renderer reads, want the before theme from a second read", status, theme, hits.Load())
	}
	if status, raw := request(t, app, http.MethodPut, "/api/v1/admin/settings", adminToken, `{"theme":{"key":"business","options":{}}}`); status != http.StatusOK {
		t.Fatalf("save theme: %d %s, want 200", status, raw)
	}
	useAfter.Store(true)

	deadline := time.Now().Add(5 * time.Second)
	for {
		status, theme = readTheme()
		if status == http.StatusOK && theme == "after" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("section styles after the theme save = %d theme %q, want the after theme", status, theme)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if got := hits.Load(); got != 3 {
		t.Fatalf("renderer reads = %d, want two before and one after the save", got)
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
