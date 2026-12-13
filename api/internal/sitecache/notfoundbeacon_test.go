package sitecache

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/redirects"
)

func postBeacon(t *testing.T, app *fiber.App, body string, headers map[string]string) int {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, notFoundBeaconPath, strings.NewReader(body))
	req.Header.Set("Content-Type", "text/plain;charset=UTF-8")
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	resp, err := app.Test(req, fiber.TestConfig{Timeout: 3 * time.Second})
	if err != nil {
		t.Fatalf("POST beacon: %v", err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode
}

// liveSite answers 200 for the given paths and 404 for everything else, as
// the renderer does.
func liveSite(paths ...string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, p := range paths {
			if r.URL.Path == p {
				w.Header().Set("Content-Type", "text/html")
				_, _ = w.Write([]byte("page"))
				return
			}
		}
		http.NotFound(w, r)
	})
}

func TestNotFoundBeaconRecordsMissingPath(t *testing.T) {
	app, notFound := newTestDoor(t, liveSite("/"), nil, nil)

	status := postBeacon(t, app, `{"path":"/old-post/","referrer":"https://news.example/item"}`,
		map[string]string{"User-Agent": "Googlebot/2.1"})
	if status != http.StatusNoContent {
		t.Fatalf("beacon status = %d, want 204", status)
	}
	if len(notFound.hits) != 1 {
		t.Fatalf("recorded hits = %v, want one", notFound.hits)
	}
	hit := notFound.hits[0]
	if hit.Path != "/old-post/" || hit.Referrer != "https://news.example/item" || !hit.Bot {
		t.Fatalf("recorded hit = %+v, want the beacon's path and referrer, marked as a bot", hit)
	}
}

func TestNotFoundBeaconSkipsPathsThatExist(t *testing.T) {
	redirectMap := map[string]redirects.Redirect{"/moved/": {SourcePath: "/moved/", Target: "/new/", Status: 301}}
	app, notFound := newTestDoor(t, liveSite("/", "/blog/hello/", "/robots.txt", "/sitemap-index.xml"), nil, redirectMap)
	for _, path := range []string{"/", "/blog/hello/", "/robots.txt", "/sitemap-index.xml", "/moved/", "/media/photo.jpg", "/api/public/v1/entries"} {
		if status := postBeacon(t, app, `{"path":"`+path+`"}`, nil); status != http.StatusNoContent {
			t.Errorf("%s: status = %d, want 204", path, status)
		}
	}
	if len(notFound.paths) != 0 {
		t.Fatalf("recorded paths = %v, want none for paths that exist", notFound.paths)
	}
}

func TestNotFoundBeaconChecksTheBarePath(t *testing.T) {
	var mu sync.Mutex
	var queries []string
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		queries = append(queries, r.URL.RawQuery)
		mu.Unlock()
		http.NotFound(w, r)
	})
	app, notFound := newTestDoor(t, origin, nil, nil)
	req := httptest.NewRequest(http.MethodPost, notFoundBeaconPath+"?q=needle", strings.NewReader(`{"path":"/search/"}`))
	resp, err := app.Test(req, fiber.TestConfig{Timeout: 3 * time.Second})
	if err != nil {
		t.Fatalf("POST beacon: %v", err)
	}
	_ = resp.Body.Close()
	mu.Lock()
	defer mu.Unlock()
	if len(queries) != 1 || queries[0] != "" {
		t.Fatalf("renderer queries = %q, want one request without a query", queries)
	}
	if !notFound.recorded("/search/") {
		t.Fatal("missing path was not recorded")
	}
}

func TestNotFoundBeaconChecksTheStaticBuild(t *testing.T) {
	outputDir, _ := staticSite(t, staticFixtureFiles())
	app, notFound := newStaticTestApp(t, outputDir, nil, nil, nil)
	for _, path := range []string{"/", "/about/", "/about", "/robots.txt", "/sitemap-index.xml", "/missing/"} {
		if status := postBeacon(t, app, `{"path":"`+path+`"}`, nil); status != http.StatusNoContent {
			t.Errorf("%s: status = %d, want 204", path, status)
		}
	}
	if len(notFound.paths) != 1 || notFound.paths[0] != "/missing/" {
		t.Fatalf("recorded paths = %v, want only /missing/", notFound.paths)
	}
}

func TestNotFoundBeaconRejectsBadInput(t *testing.T) {
	app, notFound := newTestDoor(t, http.NotFoundHandler(), nil, nil)
	for name, body := range map[string]string{
		"not json":      "/old-post/",
		"relative path": `{"path":"old-post"}`,
		"control char":  `{"path":"/a\u0007b"}`,
		"invalid utf-8": "{\"path\":\"/a\xffb\"}",
		"query":         `{"path":"/x?y=1"}`,
		"too large":     `{"path":"/x","referrer":"` + strings.Repeat("a", notFoundBeaconMaxBody) + `"}`,
	} {
		if status := postBeacon(t, app, body, nil); status != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want 400", name, status)
		}
	}
	if len(notFound.hits) != 0 {
		t.Fatalf("recorded hits = %v, want none", notFound.hits)
	}
}

func TestNotFoundBeaconRateLimitsOneClient(t *testing.T) {
	app, notFound := newTestDoor(t, http.NotFoundHandler(), nil, nil)
	for i := range notFoundBeaconRate {
		if status := postBeacon(t, app, `{"path":"/p`+string(rune('a'+i))+`"}`, nil); status != http.StatusNoContent {
			t.Fatalf("beacon %d status = %d, want 204", i, status)
		}
	}
	if status := postBeacon(t, app, `{"path":"/one-too-many"}`, nil); status != http.StatusTooManyRequests {
		t.Fatalf("beacon over the limit status = %d, want 429", status)
	}
	if notFound.recorded("/one-too-many") {
		t.Fatal("a rate-limited beacon was recorded")
	}
}

func TestNotFoundBeaconOffWithPublicAPI(t *testing.T) {
	notFound := &fakeNotFound{}
	app, err := NewApp(Config{Origin: "http://renderer.invalid", Cache: NewMemoryStore(1 << 20), NotFound: notFound, PublicAPIOff: true, Timeout: time.Second})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	if status := postBeacon(t, app, `{"path":"/old-post/"}`, nil); status != http.StatusNotFound {
		t.Fatalf("beacon status with the public API off = %d, want 404", status)
	}
	if len(notFound.hits) != 0 {
		t.Fatalf("recorded hits = %v, want none", notFound.hits)
	}
}
