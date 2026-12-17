package sitecache

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/redirects"
)

// countingRedirects counts lookups, so a test can show the front door asks
// the redirect table once per request whatever the rule's kind.
type countingRedirects struct {
	fakeRedirects
	lookups *atomic.Int64
}

func (c countingRedirects) GetBySourcePath(ctx context.Context, path string) (redirects.Redirect, error) {
	c.lookups.Add(1)
	return c.fakeRedirects.GetBySourcePath(ctx, path)
}

// importRedirect is a rule as a WordPress import writes it.
func importRedirect(source string) redirects.Redirect {
	return redirects.Redirect{SourcePath: source, Target: "/new/", Status: 301, OnlyWhenMissing: true}
}

// liveAddresses are addresses the site answers itself, one of each kind an
// import redirect source could collide with. Static mode redirects a
// slashless directory to its canonical address; the renderer does the same.
var liveAddresses = []struct {
	name, path string
	status     int
}{
	{"entry", "/live/", http.StatusOK},
	{"markdown mirror", "/blog/hello.md", http.StatusOK},
	{"home markdown mirror", "/index.md", http.StatusOK},
	{"theme asset", "/assets/site.css", http.StatusOK},
	{"root script", "/scheme.js", http.StatusOK},
	{"fallback language entry", "/fr/fallback/", http.StatusOK},
	{"slashless canonical", "/about", http.StatusMovedPermanently},
}

func importRedirectMap() map[string]redirects.Redirect {
	m := map[string]redirects.Redirect{"/missing/": importRedirect("/missing/")}
	for _, a := range liveAddresses {
		m[a.path] = importRedirect(a.path)
	}
	return m
}

// liveOrigin answers the live addresses like the renderer and 404 for
// anything else.
func liveOrigin(renders *atomic.Int64) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		renders.Add(1)
		if r.URL.Path == "/about" {
			w.Header().Set("Location", "/about/")
			w.WriteHeader(http.StatusMovedPermanently)
			return
		}
		for _, a := range liveAddresses {
			if a.path == r.URL.Path {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				_, _ = io.WriteString(w, "live "+r.URL.Path)
				return
			}
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, "not found")
	})
}

func newCountingDoor(t *testing.T, origin http.Handler, cache Store, redirectMap map[string]redirects.Redirect) (*fiber.App, *fakeNotFound, *atomic.Int64) {
	t.Helper()
	server := httptest.NewServer(origin)
	t.Cleanup(server.Close)
	if cache == nil {
		cache = NewMemoryStore(1 << 20)
	}
	lookups := &atomic.Int64{}
	notFound := &fakeNotFound{}
	app, err := NewApp(Config{
		Origin:    server.URL,
		Cache:     cache,
		Redirects: countingRedirects{fakeRedirects{byPath: redirectMap}, lookups},
		NotFound:  notFound,
		Timeout:   time.Second,
	})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	return app, notFound, lookups
}

func TestImportRedirectYieldsToLiveAddresses(t *testing.T) {
	var renders atomic.Int64
	app, notFound, _ := newCountingDoor(t, liveOrigin(&renders), nil, importRedirectMap())

	for _, method := range []string{http.MethodGet, http.MethodHead} {
		for _, a := range liveAddresses {
			status, header, _ := request(t, app, method, a.path, nil)
			if status != a.status || header.Get("Location") == "/new/" {
				t.Errorf("%s %s (%s) = %d location %q, want %d from the site", method, a.path, a.name, status, header.Get("Location"), a.status)
			}
		}
		for _, path := range []string{"/missing/", "/missing/?utm=1"} {
			status, header, _ := request(t, app, method, path, nil)
			if status != http.StatusMovedPermanently || header.Get("Location") != "/new/" {
				t.Errorf("%s %s = %d location %q, want 301 /new/", method, path, status, header.Get("Location"))
			}
		}
	}
	if notFound.recorded("/missing/") {
		t.Error("a redirected address was logged as not found")
	}
}

func TestImportRedirectCacheInteraction(t *testing.T) {
	var renders atomic.Int64
	cache := NewMemoryStore(1 << 20)
	now := time.Now()
	if err := cache.Set(context.Background(), "/cached/", Entry{
		Body: []byte("cached page"), Header: map[string][]string{"Content-Type": {"text/html"}},
		ETag: `"cached"`, StoredAt: now, ExpiresAt: now.Add(time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	redirectMap := map[string]redirects.Redirect{"/cached/": importRedirect("/cached/")}
	app, _, _ := newCountingDoor(t, liveOrigin(&renders), cache, redirectMap)

	status, _, body := request(t, app, http.MethodGet, "/cached/", nil)
	if status != http.StatusOK || string(body) != "cached page" {
		t.Fatalf("cached page = %d %q, want the cached page over the import redirect", status, body)
	}

	// A 404 served before the import must not stick once the rule exists.
	status, _, _ = request(t, app, http.MethodGet, "/later/", nil)
	if status != http.StatusNotFound {
		t.Fatalf("before the rule = %d, want 404", status)
	}
	redirectMap["/later/"] = importRedirect("/later/")
	status, header, _ := request(t, app, http.MethodGet, "/later/", nil)
	if status != http.StatusMovedPermanently || header.Get("Location") != "/new/" {
		t.Fatalf("after the rule = %d location %q, want 301 /new/", status, header.Get("Location"))
	}
}

func TestEditorRedirectStillBeatsLiveContent(t *testing.T) {
	var renders atomic.Int64
	app, _, _ := newCountingDoor(t, liveOrigin(&renders), nil, map[string]redirects.Redirect{
		"/live/": {SourcePath: "/live/", Target: "/new/", Status: 301},
	})
	status, header, _ := request(t, app, http.MethodGet, "/live/", nil)
	if status != http.StatusMovedPermanently || header.Get("Location") != "/new/" {
		t.Fatalf("editor redirect = %d location %q, want 301 /new/", status, header.Get("Location"))
	}
	if got := renders.Load(); got != 0 {
		t.Fatalf("renders = %d, want the editor redirect before the renderer", got)
	}
}

func TestRedirectLookupOncePerRequest(t *testing.T) {
	var renders atomic.Int64
	redirectMap := importRedirectMap()
	redirectMap["/editor/"] = redirects.Redirect{SourcePath: "/editor/", Target: "/new/", Status: 301}
	app, _, lookups := newCountingDoor(t, liveOrigin(&renders), nil, redirectMap)

	for _, path := range []string{"/no-rule/", "/editor/", "/live/", "/missing/"} {
		before := lookups.Load()
		request(t, app, http.MethodGet, path, nil)
		if got := lookups.Load() - before; got != 1 {
			t.Errorf("GET %s looked up redirects %d times, want 1", path, got)
		}
	}
}

func TestStaticImportRedirectYieldsToLiveAddresses(t *testing.T) {
	files := staticFixtureFiles()
	files["live/index.html"] = "<h1>live</h1>"
	files["index.md"] = "# Home\n"
	files["scheme.js"] = "document.documentElement.dataset.scheme = 'auto'"
	files["fr/fallback/index.html"] = "<h1>fallback</h1>"
	outputDir, _ := staticSite(t, files)
	app, notFound := newStaticTestApp(t, outputDir, importRedirectMap(), nil, nil)

	for _, method := range []string{http.MethodGet, http.MethodHead} {
		for _, a := range liveAddresses {
			status, header, _ := request(t, app, method, a.path, nil)
			if status != a.status || header.Get("Location") == "/new/" {
				t.Errorf("%s %s (%s) = %d location %q, want %d from the build", method, a.path, a.name, status, header.Get("Location"), a.status)
			}
		}
		status, header, _ := request(t, app, method, "/missing/", nil)
		if status != http.StatusMovedPermanently || header.Get("Location") != "/new/" {
			t.Errorf("%s /missing/ = %d location %q, want 301 /new/", method, status, header.Get("Location"))
		}
	}
	if status, header, _ := request(t, app, http.MethodGet, "/about", nil); !strings.HasPrefix(header.Get("Location"), "/about/") {
		t.Errorf("GET /about = %d location %q, want the canonical /about/", status, header.Get("Location"))
	}
	if notFound.recorded("/missing/") {
		t.Error("a redirected address was logged as not found")
	}
}

func TestImportRedirectSendsNoStore(t *testing.T) {
	var renders atomic.Int64
	app, _, _ := newCountingDoor(t, liveOrigin(&renders), nil, map[string]redirects.Redirect{
		"/missing/": importRedirect("/missing/"),
		"/editor/":  {SourcePath: "/editor/", Target: "/new/", Status: 301},
	})
	outputDir, _ := staticSite(t, staticFixtureFiles())
	staticApp, _ := newStaticTestApp(t, outputDir, map[string]redirects.Redirect{
		"/missing/": importRedirect("/missing/"),
		"/editor/":  {SourcePath: "/editor/", Target: "/new/", Status: 301},
	}, nil, nil)

	for name, a := range map[string]*fiber.App{"live": app, "static": staticApp} {
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			status, header, _ := request(t, a, method, "/missing/", nil)
			if status != http.StatusMovedPermanently || header.Get("Cache-Control") != "no-store" {
				t.Errorf("%s %s /missing/ = %d Cache-Control %q, want 301 no-store", name, method, status, header.Get("Cache-Control"))
			}
		}
		if _, header, _ := request(t, a, http.MethodGet, "/editor/", nil); header.Get("Cache-Control") == "no-store" {
			t.Errorf("%s editor redirect Cache-Control = no-store, want its usual headers", name)
		}
	}
}

// listRedirects is a RedirectTable over a fixed list, so a test can run the
// front door on the real in-memory lookup.
type listRedirects []redirects.Redirect

func (l listRedirects) List(context.Context) ([]redirects.Redirect, error) { return l, nil }

func TestEditorRuleBeatsImportRedirect(t *testing.T) {
	imported := importRedirect("/old/story/")
	editors := []redirects.Redirect{
		{SourcePath: "/old/*", Target: "/editor/", Status: 301},
		{SourcePath: "/old/:slug/", Target: "/editor/", Status: 451},
	}
	files := staticFixtureFiles()
	files["old/story/index.html"] = "<h1>live</h1>"
	liveDir, _ := staticSite(t, files)
	missingDir, _ := staticSite(t, staticFixtureFiles())

	for _, editor := range editors {
		// Both orders: the import ran before the editor added the rule, and after.
		for _, list := range []listRedirects{{imported, editor}, {editor, imported}} {
			cache, err := NewRedirectCache(context.Background(), list)
			if err != nil {
				t.Fatal(err)
			}
			for _, path := range []string{"/old/story/", "/old/gone/"} {
				server := httptest.NewServer(liveOrigin(&atomic.Int64{}))
				t.Cleanup(server.Close)
				live, err := NewApp(Config{Origin: server.URL, Cache: NewMemoryStore(1 << 20), Redirects: cache, NotFound: &fakeNotFound{}, Timeout: time.Second})
				if err != nil {
					t.Fatal(err)
				}
				apps := map[string]*fiber.App{"live": live}
				for name, dir := range map[string]string{"static live file": liveDir, "static missing file": missingDir} {
					a, err := NewApp(Config{Origin: "http://renderer.invalid", Redirects: cache, NotFound: &fakeNotFound{}, Timeout: 100 * time.Millisecond, StaticDir: dir})
					if err != nil {
						t.Fatal(err)
					}
					apps[name] = a
				}
				for name, a := range apps {
					status, header, _ := request(t, a, http.MethodGet, path, nil)
					if status != editor.Status || header.Get("Location") == "/new/" {
						t.Errorf("%s %s with %s %d (list order %s first) = %d location %q, want the editor's %d",
							name, path, editor.SourcePath, editor.Status, list[0].SourcePath, status, header.Get("Location"), editor.Status)
					}
				}
			}
		}
	}
}
