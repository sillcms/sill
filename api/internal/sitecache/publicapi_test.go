package sitecache

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/valyala/fasthttp"

	"gocms/api/internal/logging"
	"gocms/api/openapi"
)

func newPublicAPITestDoor(t *testing.T, upstream http.Handler, configure func(*Config)) (*fiber.App, Store) {
	t.Helper()
	server := httptest.NewServer(upstream)
	t.Cleanup(server.Close)
	cache := NewMemoryStore(1 << 20)
	cfg := Config{
		Origin:    server.URL,
		APIOrigin: server.URL,
		Cache:     cache,
		Timeout:   time.Second,
	}
	if configure != nil {
		configure(&cfg)
	}
	app, err := NewApp(cfg)
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	return app, cache
}

func publicAPIUpstream(hits *atomic.Int64, sawCredentials *atomic.Bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
			sawCredentials.Store(true)
		}
		n := hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Link", `</api/public/v1/openapi.json>; rel="service-desc"`)
		_, _ = fmt.Fprintf(w, `{"data":[],"upstream":%d,"path":%q,"query":%q}`, n, r.URL.Path, r.URL.RawQuery)
	})
}

func TestPublicAPICacheCORSHeadersAndCredentialStripping(t *testing.T) {
	var hits atomic.Int64
	var sawCredentials atomic.Bool
	app, _ := newPublicAPITestDoor(t, publicAPIUpstream(&hits, &sawCredentials), nil)
	headers := map[string]string{"Cookie": "session=secret", "Authorization": "Bearer secret"}
	path := "/api/public/v1/entries?lang=en&type=post"

	status, header, body := request(t, app, http.MethodGet, path, headers)
	if status != http.StatusOK || !strings.Contains(string(body), `"upstream":1`) {
		t.Fatalf("first response = %d %s", status, body)
	}
	if got := header.Get("Cache-Control"); got != privateCacheControl {
		t.Fatalf("credentialed Cache-Control = %q, want %q", got, privateCacheControl)
	}
	if got := header.Get("Access-Control-Allow-Origin"); got != "*" {
		t.Fatalf("Access-Control-Allow-Origin = %q", got)
	}
	if got := header.Get("Access-Control-Allow-Methods"); got != publicAPICORSMethods {
		t.Fatalf("Access-Control-Allow-Methods = %q", got)
	}
	if got := header.Get("Access-Control-Allow-Credentials"); got != "" {
		t.Fatalf("credentials CORS header leaked: %q", got)
	}
	if values := header.Values("Link"); len(values) != 1 || values[0] != publicAPIDiscoveryLink {
		t.Fatalf("Link headers = %v", values)
	}

	// The credentialed response was not stored, so the first anonymous
	// request renders again; the one after it is a cache hit.
	for range 2 {
		status, header, body = request(t, app, http.MethodGet, path, nil)
		if status != http.StatusOK || !strings.Contains(string(body), `"upstream":2`) {
			t.Fatalf("anonymous response = %d %s", status, body)
		}
	}
	if hits.Load() != 2 {
		t.Fatalf("upstream hits = %d, want 2", hits.Load())
	}
	etag := header.Get("ETag")
	if etag == "" {
		t.Fatal("missing ETag")
	}
	if sawCredentials.Load() {
		t.Fatal("visitor Cookie or Authorization reached the API origin")
	}

	status, header, body = request(t, app, http.MethodGet, path, map[string]string{"If-None-Match": etag})
	if status != http.StatusNotModified || len(body) != 0 {
		t.Fatalf("conditional response = %d body %q, want 304 empty", status, body)
	}
	if got, want := header.Get("Cache-Control"), "public, max-age=60, stale-while-revalidate=300"; got != want {
		t.Fatalf("Cache-Control = %q, want %q", got, want)
	}
	if hits.Load() != 2 {
		t.Fatalf("conditional upstream hits = %d, want 2", hits.Load())
	}

	status, header, _ = request(t, app, http.MethodOptions, path, nil)
	if status != http.StatusNoContent || header.Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("OPTIONS = %d CORS %q", status, header.Get("Access-Control-Allow-Origin"))
	}
	status, header, _ = request(t, app, http.MethodPost, path, nil)
	if status != http.StatusMethodNotAllowed || header.Get("Allow") != publicAPICORSMethods || header.Get("Link") != publicAPIDiscoveryLink {
		t.Fatalf("POST = %d Allow %q Link %q", status, header.Get("Allow"), header.Get("Link"))
	}
	status, header, body = request(t, app, http.MethodGet, "/api/public/v1/missing", nil)
	if status != http.StatusNotFound || !strings.Contains(string(body), "not found") || header.Get("Link") != publicAPIDiscoveryLink {
		t.Fatalf("unknown public API route = %d %s Link %q", status, body, header.Get("Link"))
	}
}

func TestPublicAPICommentsCarryTheEntryCommentTag(t *testing.T) {
	var hits atomic.Int64
	var sawCredentials atomic.Bool
	cache := NewMemoryStore(1 << 20)
	const id = "abcdef00-0000-4000-8000-000000000001"
	app, _ := newPublicAPITestDoor(t, publicAPIUpstream(&hits, &sawCredentials), func(cfg *Config) {
		cfg.Cache = cache
		cfg.CDNTagHeader = "Cache-Tag"
	})
	path := "/api/public/v1/comments/" + id

	for i := range 2 {
		status, header, body := request(t, app, http.MethodGet, path, nil)
		if status != http.StatusOK || !strings.Contains(string(body), `"upstream":1`) {
			t.Fatalf("response %d = %d %s", i+1, status, body)
		}
		if got, want := header.Get("Cache-Tag"), "public-api,comments:"+id; got != want {
			t.Fatalf("response %d Cache-Tag = %q, want %q", i+1, got, want)
		}
	}
	if hits.Load() != 1 {
		t.Fatalf("upstream hits = %d, want one cached render", hits.Load())
	}
	if err := cache.PurgeTags(context.Background(), []string{"comments:00000000-0000-4000-8000-000000000002"}); err != nil {
		t.Fatal(err)
	}
	if status, _, _ := request(t, app, http.MethodGet, path, nil); status != http.StatusOK || hits.Load() != 1 {
		t.Fatalf("after an unrelated comment purge status = %d hits = %d, want a cache hit", status, hits.Load())
	}
	if err := cache.PurgeTags(context.Background(), []string{"comments:" + id}); err != nil {
		t.Fatal(err)
	}
	if status, _, _ := request(t, app, http.MethodGet, path, nil); status != http.StatusOK || hits.Load() != 2 {
		t.Fatalf("after the entry comment purge status = %d hits = %d, want a new render", status, hits.Load())
	}
}

func TestPublicAPICommentsOddAddressRevalidatesWhenCDNPurgesByURL(t *testing.T) {
	var hits atomic.Int64
	var sawCredentials atomic.Bool
	app, _ := newPublicAPITestDoor(t, publicAPIUpstream(&hits, &sawCredentials), func(cfg *Config) {
		cfg.CDNPurgesByURL = true
	})
	const id = "abcdef00-0000-4000-8000-000000000001"
	path := "/api/public/v1/comments/" + id

	_, header, _ := rawRequest(t, app, http.MethodGet, path, nil)
	if got := header.Get("Cache-Control"); got != "public, max-age=60, stale-while-revalidate=300" {
		t.Fatalf("normal address Cache-Control = %q, want cacheable", got)
	}
	for _, odd := range []string{path + "?x=1", strings.Replace(path, "abcdef", "%61bcdef", 1)} {
		_, header, _ = rawRequest(t, app, http.MethodGet, odd, nil)
		if got := header.Get("Cache-Control"); got != revalidateCacheControl {
			t.Errorf("GET %s Cache-Control = %q, want %q", odd, got, revalidateCacheControl)
		}
	}
}

func TestPublicAPIEntriesCanonicalQuerySharesOneCacheEntry(t *testing.T) {
	var hits atomic.Int64
	var sawCredentials atomic.Bool
	app, _ := newPublicAPITestDoor(t, publicAPIUpstream(&hits, &sawCredentials), nil)

	status, _, first := request(t, app, http.MethodGet, "/api/public/v1/entries?lang=en&limit=100&x=1", nil)
	if status != http.StatusOK || !strings.Contains(string(first), `"upstream":1`) {
		t.Fatalf("first response = %d %s", status, first)
	}
	status, _, second := request(t, app, http.MethodGet, "/api/public/v1/entries?x=2&limit=100&lang=en", nil)
	if status != http.StatusOK || !strings.Contains(string(second), `"upstream":1`) || hits.Load() != 1 {
		t.Fatalf("reordered response with ignored parameters = %d %s with %d upstream hits, want the first cache entry", status, second, hits.Load())
	}
	if !strings.Contains(string(first), `"query":"lang=en&limit=100"`) {
		t.Fatalf("upstream query = %s, want only the endpoint's parameters in contract order", first)
	}
}

func TestPublicAPIClampedLimitsShareOneCacheEntry(t *testing.T) {
	var hits atomic.Int64
	var sawCredentials atomic.Bool
	app, _ := newPublicAPITestDoor(t, publicAPIUpstream(&hits, &sawCredentials), nil)
	for _, limit := range []string{"100", "101", "999999", "0100", "%2B100"} {
		if status, _, body := request(t, app, http.MethodGet, "/api/public/v1/entries?lang=en&limit="+limit, nil); status != http.StatusOK {
			t.Fatalf("limit %s = %d %s", limit, status, body)
		}
	}
	if n := hits.Load(); n != 1 {
		t.Fatalf("upstream hits = %d, want 1", n)
	}
}

func TestPublicAPIHeadMissFillsCache(t *testing.T) {
	var hits atomic.Int64
	var sawCredentials atomic.Bool
	app, _ := newPublicAPITestDoor(t, publicAPIUpstream(&hits, &sawCredentials), nil)
	path := "/api/public/v1/languages"

	status, _, body := request(t, app, http.MethodHead, path, nil)
	if status != http.StatusOK || len(body) != 0 {
		t.Fatalf("HEAD response = %d body %q", status, body)
	}
	if hits.Load() != 1 {
		t.Fatalf("upstream hits after HEAD = %d, want 1", hits.Load())
	}
	status, _, body = request(t, app, http.MethodGet, path, nil)
	if status != http.StatusOK || !strings.Contains(string(body), `"upstream":1`) {
		t.Fatalf("GET after HEAD = %d %s", status, body)
	}
	if hits.Load() != 1 {
		t.Fatalf("upstream hits after cached GET = %d, want 1", hits.Load())
	}
}

func TestPublicAPIPurgeAndDisabledModes(t *testing.T) {
	var hits atomic.Int64
	var sawCredentials atomic.Bool
	cache := NewMemoryStore(1 << 20)
	app, _ := newPublicAPITestDoor(t, publicAPIUpstream(&hits, &sawCredentials), func(cfg *Config) { cfg.Cache = cache })
	path := "/api/public/v1/languages"
	for i := 1; i <= 2; i++ {
		status, _, _ := request(t, app, http.MethodGet, path, nil)
		if status != http.StatusOK {
			t.Fatalf("response %d", status)
		}
		if i == 1 {
			if err := cache.PurgeTags(context.Background(), []string{publicAPITag}); err != nil {
				t.Fatalf("purge: %v", err)
			}
		}
	}
	if hits.Load() != 2 {
		t.Fatalf("upstream hits after purge = %d, want 2", hits.Load())
	}

	for name, configure := range map[string]func(*Config){
		"rate disabled":  func(cfg *Config) { cfg.PublicAPIOff = true },
		"static offline": func(cfg *Config) { cfg.StaticDir, _ = staticSite(t, staticFixtureFiles()) },
	} {
		t.Run(name, func(t *testing.T) {
			var disabledHits atomic.Int64
			app, _ := newPublicAPITestDoor(t, publicAPIUpstream(&disabledHits, &sawCredentials), configure)
			status, _, _ := request(t, app, http.MethodGet, path, nil)
			if status != http.StatusNotFound || disabledHits.Load() != 0 {
				t.Fatalf("disabled response = %d upstream hits %d", status, disabledHits.Load())
			}
			status, header, _ := request(t, app, http.MethodGet, "/api/public/v1/search?q=a&lang=en", nil)
			if status != http.StatusNotFound || header.Get("Cache-Control") != publicAPISearchCacheControl {
				t.Fatalf("disabled search = %d, Cache-Control %q", status, header.Get("Cache-Control"))
			}
		})
	}
}

func TestPublicAPIDoesNotExposeRedirects(t *testing.T) {
	var hits atomic.Int64
	var sawCredentials atomic.Bool
	app, _ := newPublicAPITestDoor(t, publicAPIUpstream(&hits, &sawCredentials), nil)

	status, _, _ := request(t, app, http.MethodGet, "/api/public/v1/redirects", nil)
	if status != http.StatusNotFound {
		t.Fatalf("redirects status = %d, want 404", status)
	}
	if hits.Load() != 0 {
		t.Fatalf("redirects reached upstream %d times", hits.Load())
	}
}

func TestPublicAPIRouteAllowlist(t *testing.T) {
	var hits atomic.Int64
	var sawCredentials atomic.Bool
	app, _ := newPublicAPITestDoor(t, publicAPIUpstream(&hits, &sawCredentials), nil)
	for _, path := range []string{
		"/api/public/v1/languages",
		"/api/public/v1/entries",
		"/api/public/v1/entries/post/en/hello",
		"/api/public/v1/comments/00000000-0000-4000-8000-000000000001",
		"/api/public/v1/terms",
		"/api/public/v1/search",
		"/api/public/v1/terms/category/en/news",
		"/api/public/v1/terms/category/en/news/entries",
		"/api/public/v1/menus/main/en",
		"/api/public/v1/settings",
		"/api/public/v1/openapi.json",
	} {
		if status, _, _ := request(t, app, http.MethodGet, path, nil); status != http.StatusOK {
			t.Fatalf("listed route %s status = %d", path, status)
		}
	}
	before := hits.Load()
	for _, path := range []string{
		"/api/public/v1",
		"/api/public/v1/entries/post/en/hello/extra",
		"/api/public/v1/terms/category/en/news/entries/extra",
		"/api/public/v1/menus/main",
	} {
		if status, _, _ := request(t, app, http.MethodGet, path, nil); status != http.StatusNotFound {
			t.Fatalf("unlisted route %s status = %d", path, status)
		}
	}
	if hits.Load() != before {
		t.Fatalf("unlisted routes reached upstream: hits %d -> %d", before, hits.Load())
	}
}

func TestPublicAPIRateLimit(t *testing.T) {
	var hits atomic.Int64
	var sawCredentials atomic.Bool
	app, _ := newPublicAPITestDoor(t, publicAPIUpstream(&hits, &sawCredentials), func(cfg *Config) { cfg.PublicAPIRate = 2 })
	path := "/api/public/v1/languages"
	for i := 0; i < 2; i++ {
		status, header, _ := request(t, app, http.MethodGet, path, nil)
		if status != http.StatusOK {
			t.Fatalf("request %d status = %d", i+1, status)
		}
		for _, name := range []string{"RateLimit-Limit", "RateLimit-Remaining", "RateLimit-Reset"} {
			if header.Get(name) == "" {
				t.Fatalf("missing %s", name)
			}
		}
	}
	status, header, body := request(t, app, http.MethodGet, path, nil)
	if status != http.StatusTooManyRequests || header.Get("Retry-After") == "" {
		t.Fatalf("third response = %d Retry-After %q body %s", status, header.Get("Retry-After"), body)
	}
	for _, name := range []string{"RateLimit-Limit", "RateLimit-Remaining", "RateLimit-Reset"} {
		if header.Get(name) == "" {
			t.Fatalf("429 missing %s", name)
		}
	}
	assertProblem(t, header, body, http.StatusTooManyRequests, "rate_limited")
}

func TestPublicAPIFrontDoorErrorsAreProblemDetails(t *testing.T) {
	var hits atomic.Int64
	var sawCredentials atomic.Bool
	app, _ := newPublicAPITestDoor(t, publicAPIUpstream(&hits, &sawCredentials), nil)
	status, header, body := request(t, app, http.MethodGet, "/api/public/v1/no-such-route", nil)
	assertProblem(t, header, body, status, "not_found")
	status, header, body = request(t, app, http.MethodPost, "/api/public/v1/languages", nil)
	if status != http.StatusMethodNotAllowed {
		t.Fatalf("POST status = %d, want 405", status)
	}
	assertProblem(t, header, body, status, "bad_request")
}

func assertProblem(t *testing.T, header http.Header, body []byte, status int, code string) {
	t.Helper()
	if got := header.Get("Content-Type"); !strings.HasPrefix(got, "application/problem+json") {
		t.Fatalf("Content-Type = %q, want application/problem+json", got)
	}
	var problem struct {
		Type      string `json:"type"`
		Title     string `json:"title"`
		Status    int    `json:"status"`
		Code      string `json:"code"`
		RequestID string `json:"request_id"`
	}
	if err := json.Unmarshal(body, &problem); err != nil {
		t.Fatalf("body %s: %v", body, err)
	}
	if problem.Type == "" || problem.Title == "" || problem.Status != status || problem.Code != code || problem.RequestID == "" {
		t.Fatalf("problem = %+v, want status %d code %q", problem, status, code)
	}
	var spec struct {
		Components struct {
			Schemas map[string]struct {
				Required []string `json:"required"`
			} `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(openapi.Public, &spec); err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		t.Fatal(err)
	}
	for _, name := range spec.Components.Schemas["Problem"].Required {
		if _, ok := fields[name]; !ok {
			t.Fatalf("problem body %s lacks %q, required by the Problem schema in public.json", body, name)
		}
	}
}

func TestPublicAPIRateLimitIgnoresUntrustedForwardedFor(t *testing.T) {
	var hits atomic.Int64
	var sawCredentials atomic.Bool
	app, _ := newPublicAPITestDoor(t, publicAPIUpstream(&hits, &sawCredentials), func(cfg *Config) { cfg.PublicAPIRate = 1 })
	path := "/api/public/v1/languages"
	if status, _, _ := request(t, app, http.MethodGet, path, nil); status != http.StatusOK {
		t.Fatalf("first status = %d", status)
	}
	status, _, _ := request(t, app, http.MethodGet, path, map[string]string{"X-Forwarded-For": "203.0.113.10"})
	if status != http.StatusTooManyRequests {
		t.Fatalf("spoofed forwarded status = %d, want 429", status)
	}
}

func TestPublicAPIRateLimitUsesTrustedForwardedFor(t *testing.T) {
	var hits atomic.Int64
	var sawCredentials atomic.Bool
	app, _ := newPublicAPITestDoor(t, publicAPIUpstream(&hits, &sawCredentials), func(cfg *Config) {
		cfg.PublicAPIRate = 1
		cfg.TrustedProxies = []string{"0.0.0.0/32"}
	})
	path := "/api/public/v1/languages"
	forwarded := map[string]string{"X-Forwarded-For": "203.0.113.10"}
	if status, _, _ := request(t, app, http.MethodGet, path, forwarded); status != http.StatusOK {
		t.Fatalf("first forwarded status = %d", status)
	}
	other := map[string]string{"X-Forwarded-For": "203.0.113.11"}
	if status, _, _ := request(t, app, http.MethodGet, path, other); status != http.StatusOK {
		t.Fatalf("distinct forwarded status = %d, want separate bucket", status)
	}
	if status, _, _ := request(t, app, http.MethodGet, path, forwarded); status != http.StatusTooManyRequests {
		t.Fatalf("repeat forwarded status = %d, want 429", status)
	}
}

// A proxy may add its own X-Forwarded-For line instead of extending the one it
// received (HAProxy's option forwardfor does), so all lines count, in order.
func TestClientKeyReadsEveryForwardedForLine(t *testing.T) {
	trusted, err := ParseTrustedProxies([]string{"10.0.0.0/8"})
	if err != nil {
		t.Fatal(err)
	}
	app := fiber.New()
	for _, tc := range []struct {
		name, remote string
		lines        []string
		want         string
	}{
		{"the last line names the client", "10.0.0.8", []string{"203.0.113.9", "198.51.100.7"}, "198.51.100.7"},
		{"trusted hops on the last line are skipped", "10.0.0.8", []string{"203.0.113.9, 198.51.100.7", "10.0.0.9"}, "198.51.100.7"},
		{"one line", "10.0.0.8", []string{"203.0.113.9, 198.51.100.7"}, "198.51.100.7"},
		{"a last line that is not an address", "10.0.0.8", []string{"203.0.113.9", "unknown"}, "10.0.0.8"},
		{"an untrusted peer", "192.0.2.10", []string{"203.0.113.9", "198.51.100.7"}, "192.0.2.10"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := &fasthttp.RequestCtx{}
			raw.SetRemoteAddr(&net.TCPAddr{IP: net.ParseIP(tc.remote), Port: 443})
			for _, line := range tc.lines {
				raw.Request.Header.Add(fiber.HeaderXForwardedFor, line)
			}
			c := app.AcquireCtx(raw)
			defer app.ReleaseCtx(c)
			if got := ClientKey(c, trusted); got != tc.want {
				t.Fatalf("ClientKey = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestPublicAPIRateLimiterMemoryIsBounded(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	limiter := newPublicAPIRateLimiter(120, func() time.Time { return now })
	limiter.max = 50
	for i := range 1000 {
		limiter.allow(fmt.Sprintf("203.0.113.%d", i))
		if len(limiter.buckets) > limiter.max {
			t.Fatalf("after %d keys the limiter holds %d buckets, want at most %d", i+1, len(limiter.buckets), limiter.max)
		}
	}
	for range 120 {
		limiter.allow("198.51.100.7")
	}
	if limiter.allow("198.51.100.7").allowed {
		t.Fatal("a client over its limit was allowed while the map stayed under the cap")
	}
}

func TestClientKey(t *testing.T) {
	tests := []struct {
		ip, want string
	}{
		{"203.0.113.7", "203.0.113.7"},
		{"::ffff:203.0.113.7", "203.0.113.7"},
		{"2001:db8:1:2:aaaa:bbbb:cccc:dddd", "2001:db8:1:2::/64"},
		{"2001:db8:1:2::1", "2001:db8:1:2::/64"},
		{"2001:db8:1:3::1", "2001:db8:1:3::/64"},
		{"unknown", "unknown"},
	}
	for _, tt := range tests {
		if got := clientKey(tt.ip); got != tt.want {
			t.Errorf("clientKey(%q) = %q, want %q", tt.ip, got, tt.want)
		}
	}
}

func TestPublicAPIRateLimitSharesBucketAcrossIPv6Slash64(t *testing.T) {
	var hits atomic.Int64
	var sawCredentials atomic.Bool
	app, _ := newPublicAPITestDoor(t, publicAPIUpstream(&hits, &sawCredentials), func(cfg *Config) {
		cfg.PublicAPIRate = 1
		cfg.TrustedProxies = []string{"0.0.0.0/32"}
	})
	path := "/api/public/v1/languages"
	if status, _, _ := request(t, app, http.MethodGet, path, map[string]string{"X-Forwarded-For": "2001:db8:1:2::1"}); status != http.StatusOK {
		t.Fatalf("first status = %d", status)
	}
	status, _, _ := request(t, app, http.MethodGet, path, map[string]string{"X-Forwarded-For": "2001:db8:1:2::2"})
	if status != http.StatusTooManyRequests {
		t.Fatalf("second address in the same /64 status = %d, want 429", status)
	}
	if status, _, _ := request(t, app, http.MethodGet, path, map[string]string{"X-Forwarded-For": "2001:db8:1:3::1"}); status != http.StatusOK {
		t.Fatalf("other /64 status = %d, want its own bucket", status)
	}
}

func TestPublicAPIRateLimiterFullTableKeepsExistingBudgets(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	limiter := newPublicAPIRateLimiter(3, func() time.Time { return now })
	limiter.max = 10
	for range 3 {
		limiter.allow("198.51.100.7")
	}
	for i := range 100 {
		limiter.allow(fmt.Sprintf("2001:db8::%x/64", i))
	}
	if limiter.allow("198.51.100.7").allowed {
		t.Fatal("filling the table gave a client who had spent its budget a fresh one")
	}
}

func TestPublicAPIRateLimiterNewKeysPastCapShareOverflow(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	limiter := newPublicAPIRateLimiter(3, func() time.Time { return now })
	limiter.max = 2
	limiter.allow("a")
	limiter.allow("b")
	for i := range 3 {
		if !limiter.allow(fmt.Sprintf("new-%d", i)).allowed {
			t.Fatalf("overflow request %d refused before the shared budget of 3 ran out", i)
		}
	}
	if limiter.allow("new-3").allowed {
		t.Fatal("a fourth new key past the cap was allowed; new keys must share one overflow bucket")
	}
	if !limiter.allow("a").allowed {
		t.Fatal("an existing client was refused because the overflow bucket ran out")
	}
}

func TestPublicAPIRequestLogsReportCacheState(t *testing.T) {
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	var hits atomic.Int64
	var sawCredentials atomic.Bool
	app, _ := newPublicAPITestDoor(t, publicAPIUpstream(&hits, &sawCredentials), func(cfg *Config) { cfg.LogRequests = logging.RequestLogAll })
	for range 2 {
		request(t, app, http.MethodGet, "/api/public/v1/languages", nil)
	}

	var states []string
	for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
		var rec map[string]any
		if json.Unmarshal([]byte(line), &rec) != nil || rec["msg"] != "request" {
			continue
		}
		state, _ := rec["cache"].(string)
		states = append(states, state)
	}
	if strings.Join(states, ",") != "miss,hit" {
		t.Fatalf("cache states = %v, want miss, hit", states)
	}
}

func TestPublicAPICacheDoesNotReplayRequestID(t *testing.T) {
	upstream := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-Id", r.Header.Get("X-Request-Id"))
		_, _ = w.Write([]byte(`{"data":[]}`))
	})
	app, cache := newPublicAPITestDoor(t, upstream, nil)
	path := "/api/public/v1/languages"

	request(t, app, http.MethodGet, path, map[string]string{"X-Request-Id": "visitor-one"})
	entry, ok, err := cache.Get(context.Background(), path)
	if err != nil || !ok {
		t.Fatalf("cache entry ok=%v err=%v", ok, err)
	}
	if got := http.Header(entry.Header).Get("X-Request-Id"); got != "" {
		t.Fatalf("cached X-Request-Id = %q, want none", got)
	}
	_, header, _ := request(t, app, http.MethodGet, path, map[string]string{"X-Request-Id": "visitor-two"})
	for _, got := range header.Values("X-Request-Id") {
		if got == "visitor-one" {
			t.Fatalf("second visitor saw the first visitor's request id: %v", header.Values("X-Request-Id"))
		}
	}
}

func TestPublicAPIDoesNotServePurgedEntryOnError(t *testing.T) {
	var calls atomic.Int64
	upstream := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch calls.Add(1) {
		case 1:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":{"title":"removed-entry"}}`))
		case 2:
			http.Error(w, "not found", http.StatusNotFound)
		default:
			http.Error(w, "down", http.StatusBadGateway)
		}
	})
	app, cache := newPublicAPITestDoor(t, upstream, nil)
	path := "/api/public/v1/entries/post/en/x"

	if status, _, _ := request(t, app, http.MethodGet, path, nil); status != http.StatusOK {
		t.Fatalf("published status = %d", status)
	}
	if err := cache.PurgeTags(context.Background(), []string{publicAPITag}); err != nil {
		t.Fatal(err)
	}
	if status, _, _ := request(t, app, http.MethodGet, path, nil); status != http.StatusNotFound {
		t.Fatalf("after purge status = %d, want 404", status)
	}
	status, _, body := request(t, app, http.MethodGet, path, nil)
	if status == http.StatusOK || strings.Contains(string(body), "removed-entry") {
		t.Fatalf("origin error = %d %q, want the withdrawn entry not served", status, body)
	}
}

func TestPublicAPIDoesNotServePurgedEntryOnOriginFailure(t *testing.T) {
	var calls atomic.Int64
	upstream := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) > 1 {
			http.Error(w, "down", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":{"title":"removed-entry"}}`))
	})
	app, cache := newPublicAPITestDoor(t, upstream, nil)
	path := "/api/public/v1/entries/post/en/y"

	request(t, app, http.MethodGet, path, nil)
	if err := cache.PurgeTags(context.Background(), []string{publicAPITag}); err != nil {
		t.Fatal(err)
	}
	status, _, body := request(t, app, http.MethodGet, path, nil)
	if status == http.StatusOK || strings.Contains(string(body), "removed-entry") {
		t.Fatalf("purged entry on origin 500 = %d %q, want it not served", status, body)
	}
}

// The API reads every spelling of a slug as one, so they are one copy, and the
// origin is asked for the address that copy is kept under.
func TestPublicAPISlugSpellingsShareOneCacheEntry(t *testing.T) {
	var mu sync.Mutex
	var asked []string
	app, _ := newPublicAPITestDoor(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		asked = append(asked, r.URL.EscapedPath())
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}), nil)

	for _, path := range []string{
		"/api/public/v1/entries/post/en/HELLO", "/api/public/v1/entries/post/en/Hello", "/api/public/v1/entries/post/en/hello",
		"/api/public/v1/terms/tag/en/CAF%C3%89", "/api/public/v1/terms/tag/en/cafe%CC%81",
		"/api/public/v1/terms/tag/en/CAF%C3%89/entries", "/api/public/v1/terms/tag/en/caf%c3%a9/entries",
	} {
		if status, _, body := rawRequest(t, app, http.MethodGet, path, nil); status != http.StatusOK {
			t.Fatalf("%s = %d %s", path, status, body)
		}
	}
	want := []string{
		"/api/public/v1/entries/post/en/hello",
		"/api/public/v1/terms/tag/en/caf%C3%A9",
		"/api/public/v1/terms/tag/en/caf%C3%A9/entries",
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(asked, want) {
		t.Fatalf("origin was asked for %q, want %q", asked, want)
	}
}
