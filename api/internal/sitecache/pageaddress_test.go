package sitecache

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/redirects"
)

// rawRequest sends path as it is written, also when it does not parse as a URL.
func rawRequest(t *testing.T, app *fiber.App, method, path string, headers map[string]string) (int, http.Header, []byte) {
	t.Helper()
	target := path
	if !strings.HasPrefix(path, "//") {
		target = "/"
	}
	req := httptest.NewRequest(method, target, nil)
	if target != path {
		req.URL.Opaque = path
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	resp, err := app.Test(req, fiber.TestConfig{Timeout: 3 * time.Second})
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, resp.Header, body
}

func TestAPathWithExtraSlashesRedirectsToThePage(t *testing.T) {
	origin := &queryOrigin{}
	cache := NewMemoryStore(1 << 20)
	app, notFound := newTestDoor(t, origin, cache, nil)
	for path, want := range map[string]string{
		"/blog//page/500/":               "/blog/page/500/",
		"/blog///page/500/":              "/blog/page/500/",
		"//blog/page/500/":               "/blog/page/500/",
		"/blog/page/500//":               "/blog/page/500/",
		"/blog%2Fpage/500/":              "/blog/page/500/",
		"/blog%2fpage%2F500%2f":          "/blog/page/500/",
		"/blog/%2F/page/500/":            "/blog/page/500/",
		`/blog\page\500/`:                "/blog/page/500/",
		"/blog%5Cpage%5c500/":            "/blog/page/500/",
		"//rss-en.xml":                   "/rss-en.xml",
		"//search/?q=a%20b&q=c":          "/search/?q=a%20b&q=c",
		"//hello?utm_source=a%2F%2Fb":    "/hello?utm_source=a%2F%2Fb",
		"//%D7%A9%D7%9C%D7%95%D7%9D/":    "/%D7%A9%D7%9C%D7%95%D7%9D/",
		"/ar//%d8%b3%d9%84%d8%a7%d9%85/": "/ar/%D8%B3%D9%84%D8%A7%D9%85/",
		"/really%3F%2F/":                 "/really%3F/",
		"/blog//%zz/":                    "/blog/%zz/",
		"//evil.example/":                "/evil.example/",
		`/\evil.example/`:                "/evil.example/",
		"/%2Fevil.example/":              "/evil.example/",
		"/%5C%5Cevil.example/":           "/evil.example/",
		"//%09/evil.example/":            "/%09/evil.example/",
		"//evil.example%2F..%2F..//?//a": "/evil.example/../../?//a",
	} {
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			status, header, _ := rawRequest(t, app, method, path, map[string]string{"Accept": "text/markdown, text/html"})
			if got := header.Get("Location"); status != http.StatusFound || got != want {
				t.Errorf("%s %s = %d Location %q, want 302 to %q", method, path, status, got, want)
			}
			// A stored redirect would hide a rule an editor adds for the address later.
			if got := header.Get("Cache-Control"); got != "no-store" {
				t.Errorf("%s %s: Cache-Control %q, want no-store", method, path, got)
			}
		}
	}
	if renders := origin.renders.Load(); renders != 0 || len(cache.entries) != 0 || len(notFound.paths) != 0 {
		t.Fatalf("renders = %d, cached entries = %d, logged paths = %q, want none", renders, len(cache.entries), notFound.paths)
	}
}

// No request may be sent to another host, whatever a browser makes of the
// Location, and the redirect must not lead to another one.
func TestTheCleanPathStaysOnTheSite(t *testing.T) {
	app, _ := newTestDoor(t, &queryOrigin{}, nil, nil)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = app.Listener(listener, fiber.ListenConfig{DisableStartupMessage: true}) }()
	t.Cleanup(func() { _ = app.Shutdown() })

	base := &url.URL{Scheme: "https", Host: "site.example", Path: "/"}
	parts := []string{"/", "//", `\`, "%2F", "%5c", "\t", "%09", ".", "..", "%2e%2e", "evil.example", "@evil.example", ":80", "http:", "", "?", "#", "%", "%2", "%252F", "\x80", " "}
	var targets []string
	for _, a := range parts {
		for _, b := range parts {
			for _, c := range parts {
				targets = append(targets, a+b+c+"evil.example//x", "/"+a+b+c+"/evil.example")
			}
		}
	}
	targets = append(targets, "http://evil.example//x//", "http:////evil.example//", "//evil.example//")
	const batch = 200
	followed := 0
	for chunk := range slices.Chunk(targets, batch) {
		for _, target := range chunk {
			conn, err := net.Dial("tcp", listener.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
			_, _ = io.WriteString(conn, "GET "+target+" HTTP/1.1\r\nHost: site.example\r\nConnection: close\r\n\r\n")
			resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
			_ = conn.Close()
			if err != nil || resp.StatusCode != http.StatusFound {
				continue
			}
			followed++
			location := resp.Header.Get("Location")
			if !strings.HasPrefix(location, "/") || strings.HasPrefix(location, "//") || strings.ContainsAny(location[:min(2, len(location))], "\\\t\r\n") {
				t.Fatalf("GET %q: Location %q can leave the site", target, location)
			}
			if u, err := base.Parse(location); err == nil && u.Host != base.Host {
				t.Fatalf("GET %q: Location %q goes to host %q", target, location, u.Host)
			}
			path, _, _ := strings.Cut(location, "?")
			if again := redirects.CleanPath(path); again != path {
				t.Fatalf("GET %q: Location %q would redirect again to %q", target, location, again)
			}
		}
	}
	if followed == 0 {
		t.Fatal("no target was redirected, so nothing was checked")
	}
}

func TestEncodedCharactersThatAreNotSlashesKeepTheirAddress(t *testing.T) {
	origin := &queryOrigin{}
	app, _ := newTestDoor(t, origin, nil, nil)
	for _, path := range []string{
		"/%D7%A9%D7%9C%D7%95%D7%9D/", "/%d7%a9%d7%9c%d7%95%d7%9d/", "/ar/%D8%B3%D9%84%D8%A7%D9%85/",
		"/really%3F/", "/a%20b/", "/50%/", "/c%23/", "/%2/", "/x%2E/",
	} {
		if status, header, _ := rawRequest(t, app, http.MethodGet, path, nil); status != http.StatusOK {
			t.Errorf("GET %s = %d Location %q, want the page", path, status, header.Get("Location"))
		}
	}
}

func TestEditorRedirectsForAPathWithExtraSlashesStillWin(t *testing.T) {
	rules := map[string]redirects.Redirect{
		"/old//post/":   {SourcePath: "/old//post/", Target: "/new/", Status: http.StatusMovedPermanently},
		"/old%2Fpost/":  {SourcePath: "/old%2Fpost/", Target: "/encoded/", Status: http.StatusFound},
		"/gone//":       {SourcePath: "/gone//", Status: http.StatusGone},
		"/missing//wp/": {SourcePath: "/missing//wp/", Target: "/imported/", Status: http.StatusMovedPermanently, OnlyWhenMissing: true},
		"/kept//wp/":    {SourcePath: "/kept//wp/", Target: "/imported/", Status: http.StatusMovedPermanently, OnlyWhenMissing: true},
	}
	app, _ := newTestDoor(t, &queryOrigin{}, nil, rules)
	for _, tc := range []struct {
		path, want string
		status     int
	}{
		{"/old//post/", "/new/", http.StatusMovedPermanently},
		{"/old%2Fpost/", "/encoded/", http.StatusFound},
		{"/gone//", "", http.StatusGone},
		{"/missing//wp/", "/imported/", http.StatusMovedPermanently},
		{"/kept//wp/", "", http.StatusOK},
		{"/other//post/", "/other/post/", http.StatusFound},
	} {
		status, header, _ := rawRequest(t, app, http.MethodGet, tc.path, nil)
		if got := header.Get("Location"); status != tc.status || got != tc.want {
			t.Errorf("GET %s = %d Location %q, want %d %q", tc.path, status, got, tc.status, tc.want)
		}
	}
}

func TestStaticModeRedirectsExtraSlashesToo(t *testing.T) {
	outputDir, _ := staticSite(t, staticFixtureFiles())
	app, notFound := newStaticTestApp(t, outputDir, nil, nil, nil)
	status, header, _ := rawRequest(t, app, http.MethodGet, "//about%2F?a=1", nil)
	if status != http.StatusFound || header.Get("Location") != "/about/?a=1" {
		t.Fatalf("GET //about%%2F = %d Location %q, want 302 to /about/?a=1", status, header.Get("Location"))
	}
	if len(notFound.paths) != 0 {
		t.Fatalf("logged paths = %q, want none", notFound.paths)
	}
}

func TestLiveRejectsMethodsOtherThanGetAndHead(t *testing.T) {
	origin := &queryOrigin{}
	app, _ := newTestDoor(t, origin, nil, map[string]redirects.Redirect{
		"/old/": {SourcePath: "/old/", Target: "/new/", Status: http.StatusMovedPermanently},
	})
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions, http.MethodTrace, http.MethodConnect} {
		for _, path := range []string{"/", "/blog/page/500/", "/blog//page/500/", "/rss-en.xml", "/sitemap-en.xml", "/robots.txt", "/_image/", "/search/?q=a", "/preview/token/"} {
			status, header, _ := request(t, app, method, path, nil)
			if status != http.StatusMethodNotAllowed || header.Get("Allow") != "GET, HEAD" {
				t.Errorf("%s %s = %d Allow %q, want 405 with GET, HEAD", method, path, status, header.Get("Allow"))
			}
		}
		if status, header, _ := request(t, app, method, "/old/", nil); status != http.StatusMovedPermanently || header.Get("Location") != "/new/" {
			t.Errorf("%s /old/ = %d Location %q, want the redirect to /new/", method, status, header.Get("Location"))
		}
	}
	if renders := origin.renders.Load(); renders != 0 {
		t.Fatalf("renders = %d, want none", renders)
	}
}

// The routes that take a POST have handlers of their own, before the pages.
func TestRoutesThatTakeOtherMethodsStillAnswer(t *testing.T) {
	origin := &queryOrigin{}
	site := httptest.NewServer(origin)
	t.Cleanup(site.Close)
	var api atomic.Int64
	oauth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		api.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, r.Method+" "+r.URL.Path)
	}))
	t.Cleanup(oauth.Close)
	app, err := NewApp(Config{
		Origin: site.URL, APIOrigin: oauth.URL, SiteURL: "https://site.example", MCPPublicURL: "https://site.example/mcp",
		Cache: NewMemoryStore(1 << 20), Redirects: fakeRedirects{}, NotFound: &fakeNotFound{}, Timeout: time.Second,
		SiteBehavior: func(context.Context) (SiteBehavior, error) { return SiteBehavior{SearchForAgents: true}, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		method, path string
		status       int
	}{
		{http.MethodPost, "/oauth/token", http.StatusOK},
		{http.MethodPost, "/oauth/authorize", http.StatusOK},
		{http.MethodOptions, "/.well-known/oauth-authorization-server", http.StatusOK},
		{http.MethodOptions, "/.well-known/oauth-protected-resource", http.StatusOK},
		{http.MethodOptions, publicAPIPrefix + "/entries", http.StatusNoContent},
		{http.MethodGet, apiCatalogPath, http.StatusOK},
		{http.MethodOptions, agentSearchPath, http.StatusNoContent},
		{http.MethodGet, "/.well-known/mcp", http.StatusOK},
		{http.MethodGet, "/.well-known/mcp/server-card.json", http.StatusOK},
		{http.MethodGet, "/.well-known/agent.json", http.StatusOK},
		{http.MethodGet, "/search/?q=hello", http.StatusOK},
		{http.MethodGet, "/preview/token/", http.StatusOK},
	} {
		if status, header, body := request(t, app, tc.method, tc.path, nil); status != tc.status {
			t.Errorf("%s %s = %d Allow %q %s, want %d", tc.method, tc.path, status, header.Get("Allow"), body, tc.status)
		}
	}
	if api.Load() != 4 {
		t.Errorf("OAuth requests that reached the API = %d, want 4", api.Load())
	}
	req := httptest.NewRequest(http.MethodPost, notFoundBeaconPath, strings.NewReader(`{"path":"/gone/"}`))
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Errorf("not-found beacon = %d, want 204", resp.StatusCode)
	}
}

func TestStoredSitemapAnswersLaterRequests(t *testing.T) {
	var renders atomic.Int64
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		renders.Add(1)
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		if r.URL.Path != "/untagged.xml" {
			w.Header().Set("X-Cache-Tags", "site, list:post:en")
		}
		_, _ = io.WriteString(w, "<urlset/>")
	})
	for path, want := range map[string]int64{"/sitemap-en.xml": 1, "/sitemap-index.xml": 1, "/untagged.xml": 3} {
		renders.Store(0)
		app, _ := newTestDoor(t, origin, nil, nil)
		for _, url := range []string{path, path + "?utm_source=a", path} {
			status, header, body := request(t, app, http.MethodGet, url, nil)
			if status != http.StatusOK || string(body) != "<urlset/>" || header.Get("Content-Type") != "application/xml; charset=utf-8" {
				t.Fatalf("GET %s = %d %q %q", url, status, header.Get("Content-Type"), body)
			}
		}
		if got := renders.Load(); got != want {
			t.Errorf("renders of %s for three requests = %d, want %d", path, got, want)
		}
	}
}
