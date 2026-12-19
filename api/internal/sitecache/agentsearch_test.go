package sitecache

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gofiber/fiber/v3"
)

func newAgentSearchDoor(t *testing.T, upstream http.Handler, behavior *SiteBehavior) *fiber.App {
	t.Helper()
	app, _ := newPublicAPITestDoor(t, upstream, func(cfg *Config) {
		cfg.SiteBehavior = func(context.Context) (SiteBehavior, error) { return *behavior, nil }
	})
	return app
}

func catalogListsSearch(t *testing.T, app *fiber.App) bool {
	t.Helper()
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		status, header, _ := request(t, app, method, apiCatalogPath, nil)
		if status != http.StatusOK || header.Get("Cache-Control") != "no-store" {
			t.Fatalf("%s api-catalog = %d Cache-Control %q, want 200 no-store", method, status, header.Get("Cache-Control"))
		}
	}
	status, _, body := request(t, app, http.MethodGet, apiCatalogPath, nil)
	if status != http.StatusOK {
		t.Fatalf("api-catalog = %d %s", status, body)
	}
	return strings.Contains(string(body), `"anchor": "/.well-known/search"`)
}

func TestAgentSearchOffByDefault(t *testing.T) {
	var hits atomic.Int64
	var sawCredentials atomic.Bool
	app, _ := newPublicAPITestDoor(t, publicAPIUpstream(&hits, &sawCredentials), nil)

	for _, method := range []string{http.MethodGet, http.MethodHead} {
		status, header, _ := request(t, app, method, "/.well-known/search?q=hello&lang=en", nil)
		if status != http.StatusNotFound || header.Get("Cache-Control") != "no-store" {
			t.Fatalf("%s without the switch = %d Cache-Control %q, want 404 no-store", method, status, header.Get("Cache-Control"))
		}
	}
	if hits.Load() != 0 {
		t.Fatalf("upstream hits = %d, want none while the switch is off", hits.Load())
	}
	if catalogListsSearch(t, app) {
		t.Fatal("api-catalog lists /.well-known/search while the switch is off")
	}
}

func TestAgentSearchServesThePublicSearch(t *testing.T) {
	var hits atomic.Int64
	var sawCredentials atomic.Bool
	behavior := &SiteBehavior{}
	app := newAgentSearchDoor(t, publicAPIUpstream(&hits, &sawCredentials), behavior)

	if status, _, _ := request(t, app, http.MethodGet, "/.well-known/search?q=hello&lang=en", nil); status != http.StatusNotFound {
		t.Fatalf("switch off = %d, want 404", status)
	}
	if catalogListsSearch(t, app) {
		t.Fatal("api-catalog lists the search while the switch is off")
	}

	behavior.SearchForAgents = true
	status, header, body := request(t, app, http.MethodGet, "/.well-known/search?q=Hello%20%20World&lang=en&utm=x", map[string]string{"Cookie": "session=secret"})
	if status != http.StatusOK || !strings.Contains(string(body), `"path":"/api/public/v1/search"`) ||
		!strings.Contains(string(body), `"query":"lang=en&limit=20&q=hello+world"`) {
		t.Fatalf("switch on = %d %s, want the normalised public search", status, body)
	}
	if sawCredentials.Load() {
		t.Fatal("agent search forwarded the visitor's cookie")
	}
	if got := header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want the public search's no-store", got)
	}
	if header.Get("RateLimit-Limit") == "" || header.Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("headers = %v, want the public API's rate and CORS headers", header)
	}

	// Another spelling of the same search, and the public search itself, share
	// the cache entry, so neither reaches the API again.
	for _, path := range []string{"/.well-known/search?lang=en&q=+hello+world+", "/api/public/v1/search?q=hello+world&lang=en"} {
		status, header, body := request(t, app, http.MethodGet, path, nil)
		if status != http.StatusOK || !strings.Contains(string(body), `"upstream":1`) || header.Get("Cache-Control") != "no-store" {
			t.Fatalf("%s = %d %s Cache-Control %q, want the cached first answer", path, status, body, header.Get("Cache-Control"))
		}
	}
	if status, _, body := request(t, app, http.MethodHead, "/.well-known/search?q=hello+world&lang=en", nil); status != http.StatusOK || len(body) != 0 {
		t.Fatalf("HEAD = %d %q, want 200 empty", status, body)
	}
	if hits.Load() != 1 {
		t.Fatalf("upstream hits = %d, want 1", hits.Load())
	}
	if !catalogListsSearch(t, app) {
		t.Fatal("api-catalog does not list the search while the switch is on")
	}

	behavior.SearchForAgents = false
	if status, _, _ := request(t, app, http.MethodGet, "/.well-known/search?q=hello+world&lang=en", nil); status != http.StatusNotFound {
		t.Fatalf("switch off again = %d, want 404 even with a cached answer", status)
	}
	if catalogListsSearch(t, app) {
		t.Fatal("api-catalog still lists the search after the switch turned off")
	}
}

func TestAgentSearchSharesThePublicSearchBudget(t *testing.T) {
	var hits atomic.Int64
	var sawCredentials atomic.Bool
	app := newAgentSearchDoor(t, publicAPIUpstream(&hits, &sawCredentials), &SiteBehavior{SearchForAgents: true})

	// Misses alternate between the two routes; one budget covers both.
	for i := range publicAPISearchRate {
		path := fmt.Sprintf("/api/public/v1/search?q=word%d&lang=en", i)
		if i%2 == 1 {
			path = fmt.Sprintf("/.well-known/search?q=word%d&lang=en", i)
		}
		if status, _, body := request(t, app, http.MethodGet, path, nil); status != http.StatusOK {
			t.Fatalf("search miss %d = %d %s, want 200 within the budget", i, status, body)
		}
	}
	status, header, body := request(t, app, http.MethodGet, "/.well-known/search?q=one+more&lang=en", nil)
	if status != http.StatusTooManyRequests || !strings.Contains(string(body), `"code":"rate_limited"`) {
		t.Fatalf("agent search over budget = %d %s, want 429 rate_limited", status, body)
	}
	if header.Get("RateLimit-Limit") != fmt.Sprint(publicAPISearchRate) || header.Get("Retry-After") == "" {
		t.Fatalf("429 headers = %v, want the search budget and a Retry-After", header)
	}
	if hits.Load() != publicAPISearchRate {
		t.Fatalf("upstream hits = %d, want %d", hits.Load(), publicAPISearchRate)
	}
}
