package sitecache

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
)

type commentOriginSeen struct {
	method        string
	path          string
	query         string
	cookie        string
	authorization string
	siteKey       string
	body          string
}

func newCommentDoor(t *testing.T, seen *commentOriginSeen, renders *atomic.Int64) *fiber.App {
	t.Helper()
	return newCommentDoorWithCache(t, seen, renders, &OffStore{})
}

func newCommentDoorWithCache(t *testing.T, seen *commentOriginSeen, renders *atomic.Int64, cache Store) *fiber.App {
	t.Helper()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		renders.Add(1)
		body, _ := io.ReadAll(r.Body)
		*seen = commentOriginSeen{
			method: r.Method, path: r.URL.Path, query: r.URL.RawQuery,
			cookie: r.Header.Get("Cookie"), authorization: r.Header.Get("Authorization"),
			siteKey: r.Header.Get(SiteKeyHeader), body: string(body),
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "public, max-age=3600")
		w.Header().Set("X-Cache-Tags", "entry:test")
		w.Header().Set("Cache-Tag", "entry:test")
		_, _ = io.WriteString(w, "<html>comment page</html>")
	}))
	t.Cleanup(origin.Close)
	app, err := NewApp(Config{
		Origin: origin.URL, SiteURL: "https://site.example", Cache: cache, Timeout: time.Second,
		SiteKey: "front door test key", CDNTagHeader: "Cache-Tag",
	})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	return app
}

func commentRequest(t *testing.T, app *fiber.App, method, path string, body io.Reader, headers map[string]string) (int, http.Header, []byte) {
	t.Helper()
	req := httptest.NewRequest(method, path, body)
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	resp, err := app.Test(req, fiber.TestConfig{Timeout: 3 * time.Second})
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return resp.StatusCode, resp.Header, raw
}

func postHeaders() map[string]string {
	return map[string]string{
		"Content-Type": "application/x-www-form-urlencoded",
		"Origin":       "https://site.example",
	}
}

func TestCommentFormPathsPassUncachedAndStripCredentials(t *testing.T) {
	var seen commentOriginSeen
	var renders atomic.Int64
	app := newCommentDoor(t, &seen, &renders)
	entryID := uuid.New().String()
	path := "/_comments/" + entryID + "/new"
	headers := map[string]string{
		"Cookie": "cms_session=visitor; theme=dark", "Authorization": "Bearer secret", SiteKeyHeader: "forged",
	}
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		status, header, _ := commentRequest(t, app, method, path+"?reply_to="+uuid.New().String(), nil, headers)
		if status != http.StatusOK {
			t.Fatalf("%s status = %d, want 200", method, status)
		}
		if got := header.Get("Cache-Control"); got != "no-store" {
			t.Fatalf("%s Cache-Control = %q, want no-store", method, got)
		}
		if got := header.Get("Cache-Tag"); got != "" {
			t.Fatalf("%s CDN tags leaked: %q", method, got)
		}
		if seen.cookie != "" || seen.authorization != "" {
			t.Fatalf("%s forwarded credentials: cookie %q authorization %q", method, seen.cookie, seen.authorization)
		}
		if seen.siteKey != "front door test key" {
			t.Fatalf("%s site key = %q, want the door's own", method, seen.siteKey)
		}
		if seen.path != path+"/" {
			t.Fatalf("%s renderer path = %q, want the renderer's trailing-slash form", method, seen.path)
		}
	}
	if renders.Load() != 2 {
		t.Fatalf("two reads rendered %d times, want every time uncached", renders.Load())
	}

	values := url.Values{"token": {"token"}, "name": {"A visitor"}, "email": {"writer@example.com"}, "body": {"Text"}}
	sending := postHeaders()
	for name, value := range headers {
		sending[name] = value
	}
	status, header, _ := commentRequest(t, app, http.MethodPost, path, strings.NewReader(values.Encode()), sending)
	if status != http.StatusOK {
		t.Fatalf("POST status = %d, want 200", status)
	}
	if got := header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("POST Cache-Control = %q, want no-store", got)
	}
	if seen.body != values.Encode() {
		t.Fatalf("POST body = %q, want %q", seen.body, values.Encode())
	}
	if seen.cookie != "" || seen.authorization != "" || seen.siteKey != "front door test key" {
		t.Fatalf("POST headers reached renderer: cookie %q authorization %q site key %q", seen.cookie, seen.authorization, seen.siteKey)
	}
}

func TestCommentFormIsNeverKeptInThePageCache(t *testing.T) {
	var seen commentOriginSeen
	var renders atomic.Int64
	cache := NewMemoryStore(1 << 20)
	app := newCommentDoorWithCache(t, &seen, &renders, cache)
	entryID := uuid.New().String()
	path := "/_comments/" + entryID + "/new"
	if status, _, _ := commentRequest(t, app, http.MethodGet, path, nil, nil); status != http.StatusOK {
		t.Fatalf("read status = %d, want 200", status)
	}
	if status, _, _ := commentRequest(t, app, http.MethodPost, path, strings.NewReader("x=1"), postHeaders()); status != http.StatusOK {
		t.Fatalf("post status = %d, want 200", status)
	}
	cache.mu.Lock()
	keys := make([]string, 0, len(cache.entries))
	for key := range cache.entries {
		keys = append(keys, key)
	}
	cache.mu.Unlock()
	if len(keys) != 0 {
		t.Fatalf("comment form left cache entries %v", keys)
	}
}

func TestCommentFormExactPathsMethodsContentTypeAndBodyLimit(t *testing.T) {
	var seen commentOriginSeen
	var renders atomic.Int64
	app := newCommentDoor(t, &seen, &renders)
	entryID := uuid.New().String()
	for _, path := range []string{
		"/_comments/" + entryID + "/other",
		"/_comments/" + entryID + "/new/",
		"/_comments/not-a-uuid/new",
		"/_comments/" + entryID + "/new/extra",
	} {
		before := renders.Load()
		if status, header, _ := commentRequest(t, app, http.MethodGet, path, nil, nil); status != http.StatusNotFound || header.Get("Cache-Control") != "no-store" {
			t.Fatalf("%s = %d Cache-Control %q, want 404 no-store", path, status, header.Get("Cache-Control"))
		}
		if renders.Load() != before {
			t.Fatalf("%s reached the renderer", path)
		}
	}
	before := renders.Load()
	for _, tc := range []struct {
		method, path, allow string
	}{
		{http.MethodPost, "/_comments/" + entryID + "/sent", "GET, HEAD"},
		{http.MethodPut, "/_comments/" + entryID + "/new", "GET, HEAD, POST"},
		{http.MethodDelete, "/_comments/" + entryID + "/new", "GET, HEAD, POST"},
	} {
		status, header, _ := commentRequest(t, app, tc.method, tc.path, nil, postHeaders())
		if status != http.StatusMethodNotAllowed || header.Get("Allow") != tc.allow || header.Get("Cache-Control") != "no-store" {
			t.Fatalf("%s %s = %d Allow %q, want 405 %q", tc.method, tc.path, status, header.Get("Allow"), tc.allow)
		}
	}
	if renders.Load() != before {
		t.Fatal("a refused method reached the renderer")
	}

	for name, tc := range map[string]struct{ contentType, body string }{"json": {"application/json", "x=1"}, "multipart": {"multipart/form-data; boundary=x", "--x\r\nContent-Disposition: form-data; name=\"x\"\r\n\r\n1\r\n--x--\r\n"}, "empty": {"", "x=1"}} {
		before = renders.Load()
		headers := postHeaders()
		headers["Content-Type"] = tc.contentType
		if status, _, _ := commentRequest(t, app, http.MethodPost, "/_comments/"+entryID+"/new", strings.NewReader(tc.body), headers); status != http.StatusUnsupportedMediaType {
			t.Fatalf("%s content type status = %d, want 415", name, status)
		}
		if renders.Load() != before {
			t.Fatalf("%s content type reached the renderer", name)
		}
	}

	// The largest valid Unicode body fits: 5,000 four-byte characters are
	// 20,000 bytes, percent-encoded as 60,000.
	values := url.Values{"token": {"token"}, "name": {"A visitor"}, "email": {"writer@example.com"}, "body": {strings.Repeat("😀", 5000)}}
	before = renders.Load()
	if status, _, _ := commentRequest(t, app, http.MethodPost, "/_comments/"+entryID+"/new", strings.NewReader(values.Encode()), postHeaders()); status != http.StatusOK {
		t.Fatalf("largest valid form status = %d, want 200", status)
	}
	if renders.Load() != before+1 {
		t.Fatal("largest valid form did not reach the renderer")
	}
	tooLarge := values.Encode() + strings.Repeat("&x=1", 10000)
	before = renders.Load()
	if status, _, _ := commentRequest(t, app, http.MethodPost, "/_comments/"+entryID+"/new", strings.NewReader(tooLarge), postHeaders()); status != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversize form status = %d, want 413", status)
	}
	if renders.Load() != before {
		t.Fatal("oversize form reached the renderer")
	}
}

func TestCommentFormOriginChecks(t *testing.T) {
	var seen commentOriginSeen
	var renders atomic.Int64
	app := newCommentDoor(t, &seen, &renders)
	path := "/_comments/" + uuid.New().String() + "/new"
	cases := []struct {
		name    string
		headers map[string]string
		want    int
	}{
		{"matching origin", postHeaders(), http.StatusOK},
		{"other origin", map[string]string{"Content-Type": "application/x-www-form-urlencoded", "Origin": "https://evil.example"}, http.StatusForbidden},
		{"null origin", map[string]string{"Content-Type": "application/x-www-form-urlencoded", "Origin": "null"}, http.StatusForbidden},
		{"sec fetch same origin", map[string]string{"Content-Type": "application/x-www-form-urlencoded", "Sec-Fetch-Site": "same-origin"}, http.StatusOK},
		{"own referer", map[string]string{"Content-Type": "application/x-www-form-urlencoded", "Referer": "https://site.example/blog/post/"}, http.StatusOK},
		{"cross sec-fetch", map[string]string{"Content-Type": "application/x-www-form-urlencoded", "Sec-Fetch-Site": "cross-site"}, http.StatusForbidden},
		{"other referer", map[string]string{"Content-Type": "application/x-www-form-urlencoded", "Referer": "https://evil.example/form"}, http.StatusForbidden},
		{"no proof", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, http.StatusForbidden},
	}
	for _, tc := range cases {
		before := renders.Load()
		status, _, _ := commentRequest(t, app, http.MethodPost, path, strings.NewReader("x=1"), tc.headers)
		if status != tc.want {
			t.Fatalf("%s status = %d, want %d", tc.name, status, tc.want)
		}
		if tc.want == http.StatusOK && renders.Load() != before+1 {
			t.Fatalf("%s did not reach the renderer", tc.name)
		}
		if tc.want != http.StatusOK && renders.Load() != before {
			t.Fatalf("%s reached the renderer", tc.name)
		}
	}
}

func TestSameCommentOriginKnowsDefaultPorts(t *testing.T) {
	for _, tc := range []struct {
		origin, site string
		want         bool
	}{
		{"https://site.example", "https://site.example:443", true},
		{"https://Site.example:443", "https://site.example/", true},
		{"http://site.example", "http://site.example:80", true},
		{"http://127.0.0.1:8080", "http://127.0.0.1:8080", true},
		{"http://site.example", "https://site.example", false},
		{"https://site.example:8443", "https://site.example", false},
		{"http://site.example:443", "https://site.example", false},
	} {
		if got := sameCommentOrigin(tc.origin, tc.site); got != tc.want {
			t.Errorf("sameCommentOrigin(%q, %q) = %v, want %v", tc.origin, tc.site, got, tc.want)
		}
	}
}

func TestCommentFormRateLimitsPerEntryAndForgedForwardedForDoesNotEscape(t *testing.T) {
	var seen commentOriginSeen
	var renders atomic.Int64
	app := newCommentDoor(t, &seen, &renders)
	entryID := uuid.New().String()
	path := "/_comments/" + entryID + "/new"
	for i := range commentFormEntryRate {
		status, _, _ := commentRequest(t, app, http.MethodGet, path, nil, map[string]string{"X-Forwarded-For": fmt.Sprintf("203.0.113.%d", i)})
		if status != http.StatusOK {
			t.Fatalf("read %d status = %d, want 200", i+1, status)
		}
	}
	status, header, body := commentRequest(t, app, http.MethodGet, path, nil, map[string]string{"X-Forwarded-For": "203.0.113.99"})
	if status != http.StatusTooManyRequests {
		t.Fatalf("11th read status = %d, want 429", status)
	}
	if header.Get("Retry-After") == "" {
		t.Fatal("429 has no Retry-After")
	}
	if !strings.Contains(string(body), "Too many comment forms") {
		t.Fatalf("429 body = %s, want a readable page", body)
	}

	// Ten more entries still pass the per-entry bucket, then the per-address
	// bucket is spent at thirty requests in the window.
	for i := range commentFormAddressRate - commentFormEntryRate - 1 {
		other := "/_comments/" + uuid.New().String() + "/new"
		if status, _, _ := commentRequest(t, app, http.MethodGet, other, nil, nil); status != http.StatusOK {
			t.Fatalf("other entry %d status = %d, want 200", i, status)
		}
	}
	if status, _, _ := commentRequest(t, app, http.MethodGet, "/_comments/"+uuid.New().String()+"/new", nil, nil); status != http.StatusTooManyRequests {
		t.Fatalf("31st address read status = %d, want 429", status)
	}
}

func TestLastAllowedCommentStillReachesTheThankYouPage(t *testing.T) {
	var seen commentOriginSeen
	var renders atomic.Int64
	app := newCommentDoor(t, &seen, &renders)
	path := "/_comments/" + uuid.New().String()
	for i := range commentFormEntryRate {
		if status, _, _ := commentRequest(t, app, http.MethodPost, path+"/new", strings.NewReader("x=1"), postHeaders()); status != http.StatusOK {
			t.Fatalf("send %d status = %d, want 200", i+1, status)
		}
	}
	for i := range commentSentRate {
		if status, _, _ := commentRequest(t, app, http.MethodGet, path+"/sent", nil, nil); status != http.StatusOK {
			t.Fatalf("thank-you page %d status = %d, want 200", i+1, status)
		}
	}
	if status, _, _ := commentRequest(t, app, http.MethodGet, path+"/sent", nil, nil); status != http.StatusTooManyRequests {
		t.Fatalf("thank-you page past its own limit = %d, want 429", status)
	}
}

func TestCommentFormIsGoneInMaintenanceAndStaticModes(t *testing.T) {
	var seen commentOriginSeen
	var renders atomic.Int64
	app := newCommentDoor(t, &seen, &renders)
	// Exercise the behavior hook through the same path the production config uses.
	// staticMode is false here because no static directory is configured.
	path := "/_comments/" + uuid.New().String() + "/new"
	if status, _, _ := commentRequest(t, app, http.MethodGet, path, nil, nil); status != http.StatusOK {
		t.Fatalf("control read status = %d, want 200", status)
	}
	// A maintenance-mode behavior is covered by a door built with that hook.
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }))
	t.Cleanup(origin.Close)
	maintenance, err := NewApp(Config{Origin: origin.URL, SiteURL: "https://site.example", Cache: &OffStore{}, Timeout: time.Second, SiteBehavior: func(context.Context) (SiteBehavior, error) {
		return SiteBehavior{MaintenanceMode: true}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	if status, _, _ := commentRequest(t, app, http.MethodGet, path, nil, nil); status != http.StatusOK {
		t.Fatalf("control door changed: %d", status)
	}
	if status, _, _ := commentRequest(t, maintenance, http.MethodGet, path, nil, nil); status != http.StatusServiceUnavailable {
		t.Fatalf("maintenance form status = %d, want 503", status)
	}
	var staticRenders atomic.Int64
	staticOrigin := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { staticRenders.Add(1) }))
	t.Cleanup(staticOrigin.Close)
	static, err := NewApp(Config{Origin: staticOrigin.URL, SiteURL: "https://site.example", Cache: &OffStore{}, Timeout: time.Second, StaticDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		if status, header, _ := commentRequest(t, static, method, path, strings.NewReader("x=1"), postHeaders()); status != http.StatusNotFound || header.Get("Cache-Control") != "no-store" {
			t.Fatalf("static form %s = %d Cache-Control %q, want 404 no-store", method, status, header.Get("Cache-Control"))
		}
	}
	if staticRenders.Load() != 0 {
		t.Fatal("a static-mode form reached the renderer")
	}
}

func staticCommentDoor(t *testing.T, seen *commentOriginSeen, renders *atomic.Int64, interactiveOrigin string) (*fiber.App, *MemoryStore) {
	t.Helper()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		renders.Add(1)
		body, _ := io.ReadAll(r.Body)
		*seen = commentOriginSeen{method: r.Method, path: r.URL.Path, query: r.URL.RawQuery, siteKey: r.Header.Get(SiteKeyHeader), body: string(body)}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, "<html>comment page</html>")
	}))
	t.Cleanup(origin.Close)
	cache := NewMemoryStore(1 << 20)
	app, err := NewApp(Config{
		Origin: origin.URL, SiteURL: "https://site.example", PublicInteractiveOrigin: interactiveOrigin,
		Cache: cache, Timeout: time.Second, SiteKey: "front door test key", StaticDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	return app, cache
}

func TestStaticCommentFormUsesConfiguredInteractiveOrigin(t *testing.T) {
	var seen commentOriginSeen
	var renders atomic.Int64
	app, cache := staticCommentDoor(t, &seen, &renders, "https://forms.example")
	path := "/_comments/" + uuid.New().String() + "/new"

	status, header, _ := commentRequest(t, app, http.MethodGet, path, nil, nil)
	if status != http.StatusOK || header.Get("Cache-Control") != "no-store" {
		t.Fatalf("static interactive form GET = %d Cache-Control %q, want 200 no-store", status, header.Get("Cache-Control"))
	}
	if seen.path != path+"/" || seen.siteKey != "front door test key" {
		t.Fatalf("renderer saw path %q site key %q", seen.path, seen.siteKey)
	}

	for _, tc := range []struct {
		origin string
		want   int
	}{
		{"https://forms.example", http.StatusOK},
		{"https://forms.example:443", http.StatusOK},
		{"https://site.example", http.StatusForbidden},
		{"https://evil.example", http.StatusForbidden},
		{"https://sub.forms.example", http.StatusForbidden},
		{"https://forms.example:8443", http.StatusForbidden},
	} {
		before := renders.Load()
		headers := postHeaders()
		headers["Origin"] = tc.origin
		status, _, _ := commentRequest(t, app, http.MethodPost, path, strings.NewReader("x=1"), headers)
		if status != tc.want {
			t.Fatalf("POST Origin %q = %d, want %d", tc.origin, status, tc.want)
		}
		if tc.want == http.StatusOK && renders.Load() != before+1 {
			t.Fatalf("POST Origin %q did not reach the renderer", tc.origin)
		}
		if tc.want != http.StatusOK && renders.Load() != before {
			t.Fatalf("POST Origin %q reached the renderer", tc.origin)
		}
	}
	// Without Origin only a referer of the interactive origin counts: the static
	// site can reach this front door too, and its posts are same-origin there.
	for _, tc := range []struct {
		referer string
		want    int
	}{
		{"", http.StatusForbidden},
		{"https://site.example/blog/post/", http.StatusForbidden},
		{"https://forms.example" + path, http.StatusOK},
	} {
		headers := postHeaders()
		delete(headers, "Origin")
		headers["Sec-Fetch-Site"] = "same-origin"
		headers["Referer"] = tc.referer
		if status, _, _ := commentRequest(t, app, http.MethodPost, path, strings.NewReader("x=1"), headers); status != tc.want {
			t.Fatalf("POST without Origin, Referer %q = %d, want %d", tc.referer, status, tc.want)
		}
	}
	cache.mu.Lock()
	entries := len(cache.entries)
	cache.mu.Unlock()
	if entries != 0 {
		t.Fatalf("static comment form left %d page cache entries", entries)
	}
}

func TestLiveCommentFormStillUsesTheSiteOriginWhenInteractiveOriginIsSet(t *testing.T) {
	var seen commentOriginSeen
	var renders atomic.Int64
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		renders.Add(1)
		seen.method = r.Method
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, "<html>comment page</html>")
	}))
	t.Cleanup(origin.Close)
	app, err := NewApp(Config{
		Origin: origin.URL, SiteURL: "https://site.example", PublicInteractiveOrigin: "https://forms.example",
		Cache: &OffStore{}, Timeout: time.Second, SiteKey: "front door test key",
	})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	path := "/_comments/" + uuid.New().String() + "/new"

	for _, tc := range []struct {
		origin string
		want   int
	}{
		{"https://site.example", http.StatusOK},
		{"https://forms.example", http.StatusForbidden},
	} {
		before := renders.Load()
		headers := postHeaders()
		headers["Origin"] = tc.origin
		status, _, _ := commentRequest(t, app, http.MethodPost, path, strings.NewReader("x=1"), headers)
		if status != tc.want {
			t.Fatalf("live POST Origin %q = %d, want %d", tc.origin, status, tc.want)
		}
		if tc.want == http.StatusOK && renders.Load() != before+1 {
			t.Fatalf("live POST Origin %q did not reach the renderer", tc.origin)
		}
		if tc.want != http.StatusOK && renders.Load() != before {
			t.Fatalf("live POST Origin %q reached the renderer", tc.origin)
		}
	}
	if seen.method != http.MethodPost {
		t.Fatalf("renderer saw method %q, want POST", seen.method)
	}
}

func TestStaticCommentAssetsUseTheRendererOnlyForMissingAssetFiles(t *testing.T) {
	files := staticFixtureFiles()
	files["_astro/static.css"] = "static asset"
	outputDir, _ := staticSite(t, files)
	var renders atomic.Int64
	paths := make([]string, 0)
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		renders.Add(1)
		paths = append(paths, r.URL.Path)
		if r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
			t.Errorf("asset forwarded credentials")
		}
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		_, _ = io.WriteString(w, "renderer asset")
	}))
	t.Cleanup(origin.Close)
	app, err := NewApp(Config{
		Origin: origin.URL, SiteURL: "https://site.example", PublicInteractiveOrigin: "https://forms.example",
		Cache: &OffStore{}, Timeout: time.Second, StaticDir: outputDir,
	})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	headers := map[string]string{"Cookie": "cms_session=visitor", "Authorization": "Bearer secret"}

	status, _, body := commentRequest(t, app, http.MethodGet, "/_astro/static.css", nil, headers)
	if status != http.StatusOK || string(body) != "static asset" {
		t.Fatalf("existing static asset = %d %q, want the build's file", status, body)
	}
	if renders.Load() != 0 {
		t.Fatal("an existing static asset reached the renderer")
	}

	for _, path := range []string{"/_astro/form.css", "/theme/starter.css"} {
		status, _, body := commentRequest(t, app, http.MethodGet, path, nil, headers)
		if status != http.StatusOK || string(body) != "renderer asset" {
			t.Fatalf("%s = %d %q, want the renderer asset", path, status, body)
		}
	}
	status, header, body := commentRequest(t, app, http.MethodGet, "/_astro/form.css", nil, nil)
	if status != http.StatusOK || string(body) != "renderer asset" {
		t.Fatalf("anonymous asset = %d %q, want the renderer asset", status, body)
	}
	if got := header.Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
		t.Fatalf("anonymous asset Cache-Control = %q", got)
	}
	if renders.Load() != 3 {
		t.Fatalf("asset renders = %d, want 3", renders.Load())
	}
	for i, path := range []string{"/_astro/form.css", "/theme/starter.css", "/_astro/form.css"} {
		if paths[i] != path {
			t.Fatalf("renderer path %d = %q, want %q", i, paths[i], path)
		}
	}

	before := renders.Load()
	for _, path := range []string{"/", "/blog/", "/search/", "/api/public/v1/settings", "/_astro/../secret.css", "/theme/not-css.js"} {
		commentRequest(t, app, http.MethodGet, path, nil, nil)
	}
	if renders.Load() != before {
		t.Fatalf("a non-asset path reached the renderer: paths %v", paths)
	}
}
