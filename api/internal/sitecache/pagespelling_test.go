package sitecache

import (
	"bufio"
	"context"
	"fmt"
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
	"github.com/valyala/fasthttp"

	"gocms/api/internal/deploy"
	"gocms/api/internal/redirects"
)

// astroReading is the address Astro draws a page for when it is sent path: its
// URL parser drops tabs and line breaks and resolves dot segments, and an
// escaped reserved character stays apart from the character itself.
func astroReading(path string) string {
	if _, err := url.PathUnescape(path); err != nil {
		return "malformed " + path
	}
	for _, dropped := range []string{"%09", "%0A", "%0a", "%0D", "%0d"} {
		path = strings.ReplaceAll(path, dropped, "")
	}
	for _, kept := range []string{"%3F", "%3f", "%2C", "%2c", "%25"} {
		path = strings.ReplaceAll(path, kept, "%25"+strings.ToUpper(kept[1:]))
	}
	decoded, _ := url.PathUnescape(path)
	return (&url.URL{Path: "/"}).ResolveReference(&url.URL{Path: decoded}).Path
}

// readingOrigin draws the address it reads into each page.
type readingOrigin struct{ renders atomic.Int64 }

func (o *readingOrigin) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	o.renders.Add(1)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("X-Cache-Tags", "site")
	_, _ = io.WriteString(w, "page "+astroReading(r.URL.EscapedPath()))
}

// spellings lists other ways to write the address of each page.
var spellings = map[string][]string{
	"/":                    {"/.", "/%2e", "/..", "/x/..", "/%09"},
	"/about/":              {"/%61bout/", "/%61%62%6F%75%74/", "/./about/", "/x/../about/", "/x/%2e%2E/about/", "/%2e/about/", "/about/.", "/about/x/..", "/about%09/", "/%09%09about/", "/a%0Abo%0dut/", "/x/.%09./about/"},
	"/blog/page/2/":        {"/blog/%70age/%32/", "/blog/page/2%09/", "/blog/x/../page/./2/"},
	"/blog/hello.md":       {"/blog/hello%2Emd", "/blog/hello.%6d%64", "/blog/hello%09.md"},
	"/sitemap-index.xml":   {"/%73itemap-index.xml", "/s%69temap%2Dindex.xml", "/x/%2e%2e/sitemap-index.xml"},
	"/%D7%A9%D7%9C%D7%9D/": {"/%d7%a9%d7%9c%d7%9d/", "/שלם/", "/ש%D7%9Cם/", "/%D7%A9%D7%9C%D7%9D%09/"},
	"/ar/%D8%B3%D9%84/":    {"/ar/%d8%b3%d9%84/", "/ar/سل/", "/%61r/س%D9%84/"},
	"/what%3F/":            {"/what%3f/", "/wh%61t%3F/", "/what%3F%09/"},
	"/what/":               {"/wh%61t/"},
	"/a%2Cb/":              {"/a%2cb/", "/%61%2Cb/"},
	"/a,b/":                {"/%61,b/"},
	"/ABOUT/":              {"/%41BOUT/"},
	"/about/x/":            {"/about/%78/"},
	"/about.html":          {"/about%2Ehtml"},
	"/a%20b/":              {"/%61%20b/"},
	"/ab/":                 {"/a%09b/"},
	"/a%00b/":              {"/%61%00b/"},
	"/e%CC%81/":            {"/e%cc%81/"},
	"/%C3%A9/":             {"/é/", "/%c3%a9/"},
}

func TestEverySpellingOfAPageSharesOneCopy(t *testing.T) {
	origin := &readingOrigin{}
	cache := NewMemoryStore(1 << 20)
	app, _ := newTestDoor(t, origin, cache, nil)
	visit := func(page, spelling string) {
		t.Helper()
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			status, header, body := rawRequest(t, app, method, spelling, nil)
			if status != http.StatusOK || method == http.MethodGet && string(body) != "page "+astroReading(page) {
				t.Errorf("%s %q = %d Location %q %q, want the page at %s", method, spelling, status, header.Get("Location"), body, page)
			}
		}
	}
	pages := int64(len(spellings))
	for page, others := range spellings {
		before := origin.renders.Load()
		for _, spelling := range append(others[:len(others):len(others)], page) {
			visit(page, spelling)
		}
		if got := origin.renders.Load() - before; got != 1 {
			t.Errorf("renders for %d spellings of %s = %d, want 1", len(others)+1, page, got)
		}
	}
	if int64(len(cache.entries)) != pages {
		t.Errorf("stored copies = %d, want one for each of %d pages", len(cache.entries), pages)
	}

	// A purge of the address reaches the copy whatever spelling comes next, and
	// leaves the other pages alone. Only an escaped reserved character shares the
	// tag of the character itself, so "/a%2Cb/" goes with "/a,b/".
	tagged := map[string]int64{}
	for page := range spellings {
		tagged[deploy.PathTag(page)]++
	}
	for page, others := range spellings {
		if err := cache.PurgeTags(t.Context(), []string{deploy.PathTag(page)}); err != nil {
			t.Fatal(err)
		}
		before := origin.renders.Load()
		for _, spelling := range append(others[:len(others):len(others)], page) {
			visit(page, spelling)
		}
		if got := origin.renders.Load() - before; got != 1 {
			t.Errorf("renders of %s after its purge = %d, want 1", page, got)
		}
		for other := range spellings {
			visit(other, other)
		}
		if got, want := origin.renders.Load()-before, tagged[deploy.PathTag(page)]; got != want {
			t.Errorf("renders of all pages after the purge of %s = %d, want %d", page, got, want)
		}
	}
}

// Every path below has to show the page the renderer reads that very path as,
// through a cache that all the paths before it have filled.
func TestOddPathsNeverShowAnotherPage(t *testing.T) {
	origin := &readingOrigin{}
	app, _ := newTestDoor(t, origin, NewMemoryStore(16<<20), nil)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = app.Listener(listener, fiber.ListenConfig{DisableStartupMessage: true}) }()
	t.Cleanup(func() { _ = app.Shutdown() })
	conn, err := net.Dial("tcp", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	_ = conn.SetDeadline(time.Now().Add(time.Minute))
	reader := bufio.NewReader(conn)

	parts := []string{"a", "%61", "A", "/", ".", "..", "%2e", "%09", "%0a", "%3F", ",", "%2C", "ש", "%d7%a9", "%D7", "%00", "%", "%6", "1", "%252e", "%20"}
	pages := map[string]bool{}
	for _, a := range parts {
		for _, b := range parts {
			for _, c := range parts {
				path := "/" + a + b + c + "/"
				_, _ = fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: site.example\r\n\r\n", path)
				resp, err := http.ReadResponse(reader, nil)
				if err != nil {
					t.Fatalf("GET %q: %v", path, err)
				}
				body, err := io.ReadAll(resp.Body)
				_ = resp.Body.Close()
				if err != nil {
					t.Fatalf("GET %q: %v", path, err)
				}
				if resp.StatusCode != http.StatusOK {
					continue
				}
				want := astroReading(path)
				if strings.HasPrefix(want, "malformed ") {
					// The renderer is sent the characters of a malformed path.
					continue
				}
				if string(body) != "page "+want {
					t.Fatalf("GET %q shows %q, want the page at %q", path, body, want)
				}
				pages[want] = true
			}
		}
	}
	if renders := origin.renders.Load(); len(pages) < 500 || renders > int64(len(pages))*2 {
		t.Fatalf("renders = %d for %d pages, want at least 500 pages and few repeats", renders, len(pages))
	}
}

func TestManagedRedirectsApplyToEverySpelling(t *testing.T) {
	site := httptest.NewServer(&readingOrigin{})
	t.Cleanup(site.Close)
	rules, err := NewRedirectCache(t.Context(), &fakeRedirectTable{items: []redirects.Redirect{
		{SourcePath: "/old/", Target: "/new/", Status: http.StatusMovedPermanently},
		{SourcePath: "/2024/שלום/", Target: "/hello/", Status: http.StatusMovedPermanently},
		{SourcePath: "/%d7%99%d7%a9%d7%9f/*", Target: "/archive/:splat", Status: http.StatusFound},
		{SourcePath: "/typo%09/", Target: "/fixed/", Status: http.StatusFound},
		{SourcePath: "/what/", Target: "/plain/", Status: http.StatusFound},
	}})
	if err != nil {
		t.Fatal(err)
	}
	app, err := NewApp(Config{Origin: site.URL, Cache: NewMemoryStore(1 << 20), Redirects: rules, Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{
		"/old/":                              "/new/",
		"/%6Fld/":                            "/new/",
		"/x/../old/":                         "/new/",
		"/old%09/":                           "/new/",
		"/2024/%D7%A9%D7%9C%D7%95%D7%9D/":    "/hello/",
		"/2024/%d7%a9%d7%9c%d7%95%d7%9d/":    "/hello/",
		"/2024/שלום/":                        "/hello/",
		"/%D7%99%D7%A9%D7%9F/a/":             "/archive/a/",
		"/ישן/%d7%a9/":                       "/archive/%D7%A9/",
		"/typo%09/":                          "/fixed/",
		"/typo/":                             "",
		"/what%3F/":                          "",
		"/2024/%D7%A9%D7%9C%D7%95%D7%9D%3F/": "",
	} {
		status, header, _ := rawRequest(t, app, http.MethodGet, path, nil)
		if got := header.Get("Location"); got != want || (want == "") != (status == http.StatusOK) {
			t.Errorf("GET %s = %d Location %q, want %q", path, status, got, want)
		}
	}
}

func TestTheNotFoundLogHasOneRowForEverySpelling(t *testing.T) {
	spelled := []string{"/%67one/", "/x/../gone/", "/gone%09/", "/gone/"}
	hebrew := []string{"/נעלם/", "/%d7%a0%d7%a2%d7%9c%d7%9d/", "/%D7%A0%D7%A2%D7%9C%D7%9D/"}
	const hebrewRow = "/%D7%A0%D7%A2%D7%9C%D7%9D/"
	app, notFound := newTestDoor(t, liveSite("/here/"), nil, nil)
	for _, path := range append(spelled, hebrew...) {
		if status, _, _ := rawRequest(t, app, http.MethodGet, path, nil); status != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", path, status)
		}
	}
	if got := strings.Join(notFound.paths, " "); got != "/gone/ "+hebrewRow {
		t.Errorf("logged paths = %q, want /gone/ and %s once each", got, hebrewRow)
	}

	app, notFound = newTestDoor(t, liveSite("/here/"), nil, nil)
	for _, path := range []string{"/./gone/", "/נעלם/", "/h%65re/", "/here%09/"} {
		if status := postBeacon(t, app, `{"path":"`+path+`"}`, nil); status != http.StatusNoContent {
			t.Errorf("beacon for %s = %d, want 204", path, status)
		}
	}
	if got := strings.Join(notFound.paths, " "); got != "/gone/ "+hebrewRow {
		t.Errorf("paths logged by beacons = %q, want /gone/ and %s once each", got, hebrewRow)
	}
}

// lookupRecorder has no rules and keeps the last path it was asked for.
type lookupRecorder struct{ last string }

func (l *lookupRecorder) GetBySourcePath(_ context.Context, path string) (redirects.Redirect, error) {
	l.last = path
	return redirects.Redirect{}, redirects.ErrNotFound
}

// A purge and a beacon name a path that Fiber has not read, so PagePath has to
// come to the page the front door comes to after Fiber's own reading.
func TestFrontDoorPurgeAndBeaconReadAPathTheSameWay(t *testing.T) {
	for raw, page := range map[string]string{
		"/x/%09./../b/":            "/x/b/",
		"/x/%2e%0A/%2E./b/":        "/x/b/",
		"/%FF/../about%09/":        "/about/",
		"/%ff/%2e%2e/a%0Dbout/":    "/about/",
		"/%FF/about%09/":           "/%FF/about%09/",
		"/x/.%09./about/":          "/about/",
		"/%09./%09../x/../about/":  "/about/",
		"/a/%0d../../%d7%a9%09/./": "/a/%D7%A9/",
		"/x/../50%/":               "/50%/",
		"/50%/%61/%d7%a9/":         "/50%/a/%D7%A9/",
		"/50%/%2e%2e/about%09/":    "/about/",
		"/a//.":                    "/a/",
	} {
		origin := &readingOrigin{}
		cache := NewMemoryStore(1 << 20)
		live, _ := newTestDoor(t, origin, cache, nil)
		rawRequest(t, live, http.MethodGet, raw, nil)
		if _, stored := cache.entries[page]; !stored || len(cache.entries) != 1 {
			t.Errorf("GET %s stored %d copies, want one at %s", raw, len(cache.entries), page)
		}
		// settings.Store.PurgePaths writes this tag.
		if err := cache.PurgeTags(t.Context(), []string{deploy.PathTag(redirects.CleanPath(redirects.PagePath(raw)))}); err != nil {
			t.Fatal(err)
		}
		rawRequest(t, live, http.MethodGet, page, nil)
		if got := origin.renders.Load(); got != 2 {
			t.Errorf("renders of %s after a purge of %s = %d, want 2", page, raw, got)
		}

		// A door logs a path once a minute, so each gets one request.
		missing, visited := newTestDoor(t, liveSite(), nil, nil)
		rawRequest(t, missing, http.MethodGet, raw, nil)
		missing, reported := newTestDoor(t, liveSite(), nil, nil)
		postBeacon(t, missing, `{"path":"`+raw+`"}`, nil)
		if got := append(visited.paths, reported.paths...); !slices.Equal(got, []string{page, page}) {
			t.Errorf("paths logged for %s by a visit and a beacon = %q, want %s from each", raw, got, page)
		}
	}

	rules := &lookupRecorder{}
	app, err := NewApp(Config{Origin: "http://127.0.0.1:1", Cache: NewMemoryStore(1 << 20), Redirects: rules, Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	handler := app.Handler()
	parts := []string{"/", ".", "..", "%2e", "%09", "%0a", "a", "%", "%61", "%FF", "%d7%a9"}
	var visit func(path string, depth int)
	visit = func(path string, depth int) {
		if depth > 0 {
			for _, part := range parts {
				visit(path+part, depth-1)
			}
			return
		}
		page := redirects.PagePath(path)
		if redirects.EscapedTwice(page) {
			return
		}
		// The front door looks up the rules of a POST and answers 405 without a render.
		var req fasthttp.RequestCtx
		req.Request.Header.SetMethod(http.MethodPost)
		req.Request.SetRequestURI("http://site.example" + path)
		handler(&req)
		if page != rules.last {
			t.Fatalf("PagePath(%q) = %q, want %q as in the front door", path, page, rules.last)
		}
	}
	visit("/", 5)
}

// The loop check on save has to walk the chain that a visitor walks.
func TestTheLoopCheckFollowsWhatVisitorsGet(t *testing.T) {
	site := httptest.NewServer(&readingOrigin{})
	t.Cleanup(site.Close)
	for _, tc := range []struct {
		rules []string
		loop  bool
	}{
		{[]string{"/a/ /b%09/", "/b/ /a/"}, true},
		{[]string{"/a/ /x/../b/", "/b/ /a/"}, true},
		{[]string{"/a/ /b/c/", "/b/c/ /b/%09/c/"}, true},
		{[]string{"/a/ /a%09/"}, false},
		{[]string{"/a/ /b%09/", "/b%09/ /b/"}, false},
		{[]string{"/a/ /b%09/", "/b%09/ /c/", "/c/ /b/"}, false},
	} {
		var list []redirects.Redirect
		for _, rule := range tc.rules {
			source, target, _ := strings.Cut(rule, " ")
			list = append(list, redirects.Redirect{SourcePath: source, Target: target, Status: http.StatusFound})
		}
		rules, err := NewRedirectCache(t.Context(), &fakeRedirectTable{items: list})
		if err != nil {
			t.Fatal(err)
		}
		app, err := NewApp(Config{Origin: site.URL, Cache: NewMemoryStore(1 << 20), Redirects: rules, Timeout: time.Second})
		if err != nil {
			t.Fatal(err)
		}
		visited, at := []string{}, "/a/"
		for len(visited) < 10 {
			_, header, _ := rawRequest(t, app, http.MethodGet, at, nil)
			if at = header.Get("Location"); at == "" {
				break
			}
			visited = append(visited, at)
		}
		if loops := len(visited) == 10; loops != tc.loop {
			t.Errorf("%v: a visitor to /a/ goes to %v, want a loop %v", tc.rules, visited, tc.loop)
		}
		hops, loop := redirects.NewTable(list).Follow("/a/")
		if loop != tc.loop {
			t.Errorf("%v: Follow(/a/) = %+v loop %v, want %v", tc.rules, hops, loop, tc.loop)
		}
		for i, hop := range hops {
			if i >= len(visited) || visited[i] != hop.Target {
				t.Errorf("%v: Follow(/a/) hop %d = %q, want the visitor's %v", tc.rules, i, hop.Target, visited)
			}
		}
	}
}

// A path that only its spelling hides from a route still has to reach it: the
// page handler would store a preview for everybody.
func TestASpellingCannotPassTheRouteThatOwnsItsPath(t *testing.T) {
	origin := &readingOrigin{}
	cache := NewMemoryStore(1 << 20)
	app, _ := newTestDoor(t, origin, cache, nil)
	for _, path := range []string{
		"/preview%09/" + testPreviewToken + "/", "/%0Apreview/" + testPreviewToken, "/preview/%09" + testPreviewToken + "/",
		"/x/.%09./preview/" + testPreviewToken + "/", "/previe%77/" + testPreviewToken + "/",
	} {
		status, header, body := rawRequest(t, app, http.MethodGet, path, nil)
		if status != http.StatusOK || header.Get("Cache-Control") != "private, no-store" || string(body) != "page /preview/"+testPreviewToken+"/" {
			t.Errorf("GET %s = %d Cache-Control %q %q, want the private preview", path, status, header.Get("Cache-Control"), body)
		}
	}
	const image = "?href=%2Fmedia%2F2026%2F01%2F0190b3f0-0000-7000-8000-000000000001.jpg&w=640&q=85&f=webp"
	for _, path := range []string{"/_image%09/", "/%09_image/", "/x/.%09./_image/"} {
		if status, _, _ := rawRequest(t, app, http.MethodGet, path+image, nil); status != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", path, status)
		}
	}
	if len(cache.entries) != 0 {
		t.Errorf("stored copies = %d, want none", len(cache.entries))
	}
}

// A purge by address lists the page's own address only.
func TestCDNPurgedByAddressRevalidatesOtherSpellings(t *testing.T) {
	site := httptest.NewServer(&readingOrigin{})
	t.Cleanup(site.Close)
	for _, byURL := range []bool{true, false} {
		app, err := NewApp(Config{Origin: site.URL, Cache: NewMemoryStore(1 << 20), Timeout: time.Second, CDNPurgesByURL: byURL})
		if err != nil {
			t.Fatal(err)
		}
		for page, others := range spellings {
			shared := cacheControlValue(defaultCacheTTL, pageStaleIfError)
			if _, header, _ := rawRequest(t, app, http.MethodGet, page, nil); header.Get("Cache-Control") != shared {
				t.Errorf("purged by address %v, GET %s: Cache-Control %q, want %q", byURL, page, header.Get("Cache-Control"), shared)
			}
			want := shared
			if byURL {
				want = unlistedPageCacheControl
			}
			for _, spelling := range others {
				if _, header, _ := rawRequest(t, app, http.MethodGet, spelling, nil); header.Get("Cache-Control") != want {
					t.Errorf("purged by address %v, GET %s: Cache-Control %q, want %q", byURL, spelling, header.Get("Cache-Control"), want)
				}
			}
		}
	}
}

// A static build answers the path as it was sent, like the file host it stands
// in for.
func TestAStaticBuildDoesNotRewriteThePath(t *testing.T) {
	outputDir, _ := staticSite(t, staticFixtureFiles())
	app, notFound := newStaticTestApp(t, outputDir, nil, nil, nil)
	for path, want := range map[string]int{
		"/about/": http.StatusOK, "/%61bout/": http.StatusOK, "/about%09/": http.StatusNotFound, "/%09about/": http.StatusNotFound,
	} {
		if status, _, _ := rawRequest(t, app, http.MethodGet, path, nil); status != want {
			t.Errorf("GET %s = %d, want %d", path, status, want)
		}
	}
	if !notFound.recorded("/about%09/") || notFound.recorded("/about/") {
		t.Errorf("logged paths = %q, want the missing addresses as they were sent", notFound.paths)
	}

	// Until the first build the renderer serves the site through the page cache.
	origin := &readingOrigin{}
	site := httptest.NewServer(origin)
	t.Cleanup(site.Close)
	app, err := NewApp(Config{
		Origin: site.URL, Cache: NewMemoryStore(1 << 20), Timeout: time.Second, StaticDir: t.TempDir(),
		SiteBehavior: func(context.Context) (SiteBehavior, error) { return SiteBehavior{Static: true}, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/about/", "/about%09/"} {
		rawRequest(t, app, http.MethodGet, path, nil)
	}
	if got := origin.renders.Load(); got != 1 {
		t.Errorf("renders before the first build = %d, want 1", got)
	}
}
