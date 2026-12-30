package sitecache

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"time"

	"github.com/valyala/fasthttp"
	"gocms/api/internal/redirects"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// pathOrigin answers every page with the decoded path it was sent, so a test
// sees exactly what spelling reaches the renderer.
type pathOrigin struct {
	renders atomic.Int64
	mu      sync.Mutex
	paths   []string
}

func (o *pathOrigin) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	o.renders.Add(1)
	o.mu.Lock()
	o.paths = append(o.paths, r.URL.Path)
	o.mu.Unlock()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("X-Cache-Tags", "entry:one")
	_, _ = fmt.Fprintf(w, "<html>%s</html>", r.URL.Path)
}

func (o *pathOrigin) sentPaths() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]string(nil), o.paths...)
}

func TestUnicodeSpellingsShareOneCacheKey(t *testing.T) {
	origin := &pathOrigin{}
	app, _ := newTestDoor(t, origin, NewMemoryStore(1<<20), nil)

	// The encoded, lowercase-hex-encoded and raw UTF-8 spellings of one Arabic
	// address are the same page: one render, one cache entry.
	encoded := "/%D9%85%D8%B9%D9%84%D9%88%D9%85%D8%A7%D8%AA/"
	if status, _, body := rawRequest(t, app, http.MethodGet, encoded, nil); status != http.StatusOK || !strings.Contains(string(body), "معلومات") {
		t.Fatalf("encoded = %d %q", status, body)
	}
	for _, spelling := range []string{"/%d9%85%d8%b9%d9%84%d9%88%d9%85%d8%a7%d8%aa/", "/معلومات/"} {
		if status, _, _ := rawRequest(t, app, http.MethodGet, spelling, nil); status != http.StatusOK {
			t.Fatalf("%s = %d", spelling, status)
		}
	}
	if got := origin.renders.Load(); got != 1 {
		t.Fatalf("renders = %d, want the three spellings to share one cached copy", got)
	}
	for _, path := range origin.sentPaths() {
		if strings.Contains(path, "%") {
			t.Fatalf("the renderer was sent %q: the address was encoded twice", path)
		}
		if path != "/معلومات/" {
			t.Fatalf("the renderer was sent %q, want the decoded spelling", path)
		}
	}
}

func TestUnicodeRedirectLocationIsEncoded(t *testing.T) {
	// A move rule written with the raw UTF-8 path matches the encoded request,
	// and its Location is the canonical encoded spelling.
	rules, err := NewRedirectCache(t.Context(), &fakeRedirectTable{items: []redirects.Redirect{
		{SourcePath: "/معلومات-الزوار/", Target: "/زوار/", Status: http.StatusMovedPermanently},
	}})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(&pathOrigin{})
	t.Cleanup(server.Close)
	app2, err := NewApp(Config{Origin: server.URL, Cache: NewMemoryStore(1 << 20), Redirects: rules, Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	status, header, _ := rawRequest(t, app2, http.MethodGet, "/%D9%85%D8%B9%D9%84%D9%88%D9%85%D8%A7%D8%AA-%D8%A7%D9%84%D8%B2%D9%88%D8%A7%D8%B1/", nil)
	if status != http.StatusMovedPermanently {
		t.Fatalf("status = %d, want the move's 301", status)
	}
	if got, want := header.Get("Location"), "/%D8%B2%D9%88%D8%A7%D8%B1/"; got != want {
		t.Fatalf("Location = %q, want the encoded %q", got, want)
	}
	if strings.Contains(header.Get("Location"), "%25") {
		t.Fatalf("Location is encoded twice: %q", header.Get("Location"))
	}
}

// A path whose percent-decoding is not valid UTF-8 is an opaque page path,
// not a slug: the front door never decodes it into a database lookup. It is
// cached, purged and looked up under its escaped ASCII spelling, which is
// valid UTF-8 text wherever it is stored, so no query can ever reject it.
// The renderer answers 404 for it (web resolve.test.ts pins that side).
func TestInvalidUTF8PathIsAnOpaqueEscapedPage(t *testing.T) {
	origin := &readingOrigin{}
	cache := NewMemoryStore(1 << 20)
	app, _ := newTestDoor(t, origin, cache, nil)
	for range 2 {
		if status, _, _ := rawRequest(t, app, http.MethodGet, "/%FF/about/", nil); status != http.StatusOK {
			t.Fatalf("GET /%%FF/about/ = %d, want the renderer's answer, never a door error", status)
		}
	}
	if _, stored := cache.entries["/%FF/about/"]; !stored || len(cache.entries) != 1 {
		t.Fatalf("copies = %d, want one under the escaped spelling /%%FF/about/", len(cache.entries))
	}
	if got := origin.renders.Load(); got != 1 {
		t.Fatalf("renders = %d, want 1: both spellings of the request share one copy", got)
	}

	rules := &lookupRecorder{}
	post, err := NewApp(Config{Origin: "http://127.0.0.1:1", Cache: NewMemoryStore(1 << 20), Redirects: rules, Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	handler := post.Handler()
	var req fasthttp.RequestCtx
	req.Request.Header.SetMethod(http.MethodPost)
	req.Request.SetRequestURI("http://site.example/%FF/about/")
	handler(&req)
	if rules.last != "/%FF/about/" {
		t.Fatalf("redirect lookup key = %q, want the escaped ASCII spelling /%%FF/about/", rules.last)
	}
	for i := range len(rules.last) {
		if rules.last[i] > 0x7f {
			t.Fatalf("redirect lookup key %q is not ASCII, so it could fail a text column", rules.last)
		}
	}
}
