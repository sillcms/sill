package sitecache

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/redirects"
)

// queryOrigin draws the query it was sent into every page, as a theme that
// reads Astro.url would, and answers an address without its slash as Astro does.
type queryOrigin struct {
	renders atomic.Int64
	mu      sync.Mutex
	queries []string
}

func (o *queryOrigin) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	o.renders.Add(1)
	o.mu.Lock()
	if r.URL.RawQuery != "" {
		o.queries = append(o.queries, r.URL.Path+"?"+r.URL.RawQuery)
	}
	o.mu.Unlock()
	path := r.URL.Path
	switch {
	case strings.HasPrefix(path, "/missing"):
		http.NotFound(w, r)
		return
	case strings.HasPrefix(path, "/rss-"):
		w.Header().Set("Content-Type", "application/rss+xml; charset=utf-8")
	case strings.HasSuffix(path, ".txt"):
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	case strings.HasSuffix(path, ".md"):
		w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	case strings.HasSuffix(path, "/"):
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
	default:
		location := r.URL.EscapedPath() + "/"
		if r.URL.RawQuery != "" {
			location += "?" + r.URL.RawQuery
		}
		w.Header().Set("Location", location)
		w.WriteHeader(http.StatusMovedPermanently)
		return
	}
	w.Header().Set("X-Cache-Tags", "site")
	_, _ = fmt.Fprintf(w, "%s query=[%s]", path, r.URL.RawQuery)
}

func (o *queryOrigin) sawQueries() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]string(nil), o.queries...)
}

func TestPageLinksWithAQueryShareTheCachedPage(t *testing.T) {
	for _, path := range []string{"/", "/hello/", "/blog/page/500/", "/rss-en.xml", "/llms.txt", "/llms-full.txt", "/sitemap.md", "/hello.md", "/search/"} {
		t.Run(path, func(t *testing.T) {
			origin := &queryOrigin{}
			app, _ := newTestDoor(t, origin, nil, nil)
			want := path + " query=[]"
			for n := range 50 {
				url := fmt.Sprintf("%s?utm_source=%d", path, n)
				if status, _, body := request(t, app, http.MethodGet, url, nil); status != http.StatusOK || string(body) != want {
					t.Fatalf("GET %s = %d %q, want 200 %q", url, status, body, want)
				}
			}
			if _, _, body := request(t, app, http.MethodGet, path, nil); string(body) != want {
				t.Fatalf("GET %s = %q, want %q", path, body, want)
			}
			if got := origin.renders.Load(); got != 1 {
				t.Fatalf("renders for 50 queries and the plain address = %d, want 1", got)
			}
		})
	}
}

// The first visitor's request fills the copy everybody gets, so nothing of its
// query may reach the renderer.
func TestAQueryNeverChangesTheSharedPage(t *testing.T) {
	for _, first := range []struct {
		name, method, accept, wantPath string
	}{
		{"page", http.MethodGet, "", "/hello/"},
		{"HEAD", http.MethodHead, "", "/hello/"},
		{"negotiated Markdown", http.MethodGet, "text/markdown", "/hello.md"},
	} {
		t.Run(first.name, func(t *testing.T) {
			origin := &queryOrigin{}
			app, _ := newTestDoor(t, origin, nil, nil)
			headers := map[string]string{"Accept": first.accept}
			for _, query := range []string{"?variant=evil", "?q=evil", "??variant=evil", "?a=1&variant=evil#x", "?%76ariant=evil"} {
				request(t, app, first.method, "/hello/"+query, headers)
			}
			if _, _, body := request(t, app, http.MethodGet, "/hello/", headers); string(body) != first.wantPath+" query=[]" {
				t.Fatalf("next visitor got %q, want the page without a query", body)
			}
			if got := origin.sawQueries(); len(got) != 0 {
				t.Fatalf("the renderer was sent queries %q, want none", got)
			}
		})
	}
}

func TestConcurrentPageRequestsWithDifferentQueriesRenderOnce(t *testing.T) {
	origin := &queryOrigin{}
	started := make(chan struct{})
	release := make(chan struct{})
	var first sync.Once
	app, _ := newTestDoor(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		first.Do(func() { close(started) })
		<-release
		origin.ServeHTTP(w, r)
	}), nil, nil)

	var wg sync.WaitGroup
	get := func(n int) {
		if status, _, body := request(t, app, http.MethodGet, fmt.Sprintf("/llms-full.txt?a=%d", n), nil); status != http.StatusOK || string(body) != "/llms-full.txt query=[]" {
			t.Errorf("request %d = %d %q", n, status, body)
		}
	}
	wg.Go(func() { get(0) })
	<-started
	for n := range 19 {
		wg.Go(func() { get(n + 1) })
	}
	time.Sleep(100 * time.Millisecond)
	close(release)
	wg.Wait()
	if got := origin.renders.Load(); got != 1 {
		t.Fatalf("renders for 20 concurrent queries = %d, want 1", got)
	}
}

func TestSlashRedirectKeepsEachVisitorsQuery(t *testing.T) {
	origin := &queryOrigin{}
	app, _ := newTestDoor(t, origin, nil, map[string]redirects.Redirect{
		"/old/": {SourcePath: "/old/", Target: "/new/", Status: http.StatusMovedPermanently},
	})
	for _, tc := range []struct{ path, want string }{
		{"/blog/hello?utm_source=a&b=%D7%A9", "/blog/hello/?utm_source=a&b=%D7%A9"},
		{"/blog/hello?utm_source=b", "/blog/hello/?utm_source=b"},
		{"/blog/hello", "/blog/hello/"},
		{"/search?q=Hello%20World", "/search/?q=Hello%20World"},
		{"/%D7%A9%D7%9C%D7%95%D7%9D?a=1", "/%D7%A9%D7%9C%D7%95%D7%9D/?a=1"},
		{"/a%22b?a=1", "/a%22b/?a=1"},
		// A managed redirect has never passed the query on.
		{"/old/?utm_source=a", "/new/"},
	} {
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			status, header, _ := request(t, app, method, tc.path, nil)
			if got := header.Get("Location"); status != http.StatusMovedPermanently || got != tc.want {
				t.Errorf("%s %s = %d Location %q, want 301 to %q", method, tc.path, status, got, tc.want)
			}
		}
	}
	if got := origin.sawQueries(); len(got) != 0 {
		t.Fatalf("the renderer was sent queries %q, want none", got)
	}
}

func TestPrivatePageWithAQueryIsNotShared(t *testing.T) {
	var renders atomic.Int64
	app, _ := newTestDoor(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Header().Set("Cache-Control", "private, max-age=0")
		_, _ = fmt.Fprintf(w, "render %d", renders.Add(1))
	}), nil, nil)
	for n := range 2 {
		if _, _, body := request(t, app, http.MethodGet, "/account/?utm_source=x", nil); string(body) != fmt.Sprintf("render %d", n+1) {
			t.Fatalf("private page = %q, want its own render %d", body, n+1)
		}
	}
}

func TestMissingPageWithAQueryIsLoggedByItsPath(t *testing.T) {
	app, notFound := newTestDoor(t, &queryOrigin{}, nil, nil)
	if status, _, _ := request(t, app, http.MethodGet, "/missing/?utm_source=x", nil); status != http.StatusNotFound {
		t.Fatalf("missing page = %d, want 404", status)
	}
	if len(notFound.paths) != 1 || notFound.paths[0] != "/missing/" {
		t.Fatalf("logged paths = %q, want /missing/ once", notFound.paths)
	}
}

// devModuleDoor is a front door whose renderer answers every path with the query
// it was sent.
func devModuleDoor(t *testing.T, renders *atomic.Int64, cache Store, devRenderer bool) *fiber.App {
	t.Helper()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		renders.Add(1)
		w.Header().Set("Content-Type", "text/html")
		w.Header().Set("X-Cache-Tags", "site")
		_, _ = io.WriteString(w, r.URL.RawQuery)
	}))
	t.Cleanup(origin.Close)
	app, err := NewApp(Config{Origin: origin.URL, Cache: cache, Timeout: time.Second, DevRenderer: devRenderer})
	if err != nil {
		t.Fatal(err)
	}
	return app
}

func TestModulePathsArePagesInProduction(t *testing.T) {
	for _, path := range []string{"/src/launch", "/@team", "/node_modules/x.js"} {
		var renders atomic.Int64
		app := devModuleDoor(t, &renders, NewMemoryStore(1<<20), false)
		for n := range 3 {
			if _, _, body := request(t, app, http.MethodGet, fmt.Sprintf("%s?a=%d", path, n), nil); len(body) != 0 {
				t.Errorf("GET %s reached the renderer with query %q, want none", path, body)
			}
		}
		if got := renders.Load(); got != 1 {
			t.Errorf("renders of %s for three queries = %d, want 1", path, got)
		}
	}
}

// `astro dev` serves the parts of one .astro file under one path, told apart by
// the query.
func TestDevServerModulesKeepTheirQuery(t *testing.T) {
	var renders atomic.Int64
	cache := NewMemoryStore(1 << 20)
	app := devModuleDoor(t, &renders, cache, true)
	for _, path := range []string{"/src/components/Analytics.astro", "/@id/astro:scripts/page.js", "/node_modules/.vite/deps/x.js", "/@fs//app/web/x.js"} {
		for range 2 {
			if _, _, body := request(t, app, http.MethodGet, path+"?astro&type=script", nil); string(body) != "astro&type=script" {
				t.Errorf("GET %s reached the renderer with query %q, want its own", path, body)
			}
		}
	}
	if renders.Load() != 8 || len(cache.entries) != 0 {
		t.Fatalf("renders = %d, cached entries = %d, want 8 and none", renders.Load(), len(cache.entries))
	}
	// A list a site keeps under one of these names is a page like any other.
	for _, path := range []string{"/src/page/500/", "/@team/"} {
		if _, _, body := request(t, app, http.MethodGet, path+"?a=1", nil); len(body) != 0 {
			t.Errorf("GET %s reached the renderer with query %q, want none", path, body)
		}
	}
}

// A purge by URL lists the address without a query, so the CDN must not serve
// its copy of any other spelling without asking.
func TestCDNPurgedByAddressRevalidatesAPageWithAQuery(t *testing.T) {
	origin := httptest.NewServer(&queryOrigin{})
	t.Cleanup(origin.Close)
	for _, byURL := range []bool{true, false} {
		app, err := NewApp(Config{
			Origin: origin.URL, Cache: NewMemoryStore(1 << 20), Timeout: time.Second, CDNPurgesByURL: byURL,
			SiteBehavior: func(context.Context) (SiteBehavior, error) { return SiteBehavior{}, nil },
		})
		if err != nil {
			t.Fatal(err)
		}
		shared := cacheControlValue(defaultCacheTTL, pageStaleIfError)
		withQuery := shared
		if byURL {
			withQuery = "public, max-age=0, must-revalidate"
		}
		// The second request of each is answered from the cache.
		for range 2 {
			for path, want := range map[string]string{"/hello/": shared, "/hello/?utm_source=x": withQuery, "/search/?q=x": "no-store"} {
				_, header, _ := request(t, app, http.MethodGet, path, nil)
				if got := header.Get(fiber.HeaderCacheControl); got != want {
					t.Errorf("purged by address %v, GET %s: Cache-Control %q, want %q", byURL, path, got, want)
				}
			}
		}
	}
}
