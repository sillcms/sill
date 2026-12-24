package sitecache

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/deploy"
	"gocms/api/internal/redirects"
)

type fakeRedirects struct {
	byPath map[string]redirects.Redirect
}

func (f fakeRedirects) GetBySourcePath(_ context.Context, path string) (redirects.Redirect, error) {
	if r, ok := f.byPath[path]; ok {
		return r, nil
	}
	return redirects.Redirect{}, redirects.ErrNotFound
}

type fakeNotFound struct {
	mu    sync.Mutex
	paths []string
	hits  []redirects.NotFoundHit
}

func (f *fakeNotFound) RecordNotFound(_ context.Context, hit redirects.NotFoundHit) (redirects.NotFound, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.paths = append(f.paths, hit.Path)
	f.hits = append(f.hits, hit)
	return redirects.NotFound{Path: hit.Path, Hits: int64(len(f.paths))}, nil
}

func (f *fakeNotFound) recorded(path string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, got := range f.paths {
		if got == path {
			return true
		}
	}
	return false
}

func newTestDoor(t *testing.T, origin http.Handler, cache Store, redirectMap map[string]redirects.Redirect) (*fiber.App, *fakeNotFound) {
	t.Helper()
	server := httptest.NewServer(origin)
	t.Cleanup(server.Close)
	if cache == nil {
		cache = NewMemoryStore(1 << 20)
	}
	notFound := &fakeNotFound{}
	app, err := NewApp(Config{
		Origin:    server.URL,
		Cache:     cache,
		Redirects: fakeRedirects{byPath: redirectMap},
		NotFound:  notFound,
		Timeout:   time.Second,
	})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	return app, notFound
}

func TestOAuthEndpointsProxyToAPI(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/oauth/token" || r.URL.Query().Get("source") != "agent" {
			t.Errorf("API request target = %s, want /oauth/token?source=agent", r.URL.String())
		}
		if r.Header.Get("Cookie") != "cms_session=session-value" {
			t.Errorf("API Cookie = %q, want session cookie", r.Header.Get("Cookie"))
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read API body: %v", err)
		}
		if string(body) != "grant_type=nonsense" {
			t.Errorf("API body = %q, want form body", body)
		}
		w.Header().Add("Set-Cookie", "first=1; Path=/")
		w.Header().Add("Set-Cookie", "second=2; Path=/oauth")
		w.WriteHeader(http.StatusBadRequest)
		if _, err := w.Write([]byte(`{"error":"unsupported_grant_type"}`)); err != nil {
			t.Errorf("write API response: %v", err)
		}
	}))
	defer api.Close()
	app, err := NewApp(Config{Origin: "http://renderer.invalid", APIOrigin: api.URL, Cache: NewMemoryStore(1 << 20), Timeout: time.Second})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/oauth/token?source=agent", strings.NewReader("grant_type=nonsense"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Cookie", "cms_session=session-value")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("POST OAuth endpoint: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusBadRequest || len(resp.Header.Values("Set-Cookie")) != 2 {
		t.Fatalf("proxied response = %d Set-Cookie %v, want 400 and both cookies", resp.StatusCode, resp.Header.Values("Set-Cookie"))
	}
}

func request(t *testing.T, app *fiber.App, method, path string, headers map[string]string) (int, http.Header, []byte) {
	t.Helper()
	req := httptest.NewRequest(method, path, nil)
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	resp, err := app.Test(req, fiber.TestConfig{Timeout: 3 * time.Second})
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return resp.StatusCode, resp.Header, body
}

func htmlOrigin(counter *atomic.Int64, tags string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := counter.Add(1)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("X-Cache-Tags", tags)
		_, _ = fmt.Fprintf(w, "<html>render %d</html>", n)
	})
}

func TestCacheHitMissETagAndConditional(t *testing.T) {
	var renders atomic.Int64
	app, _ := newTestDoor(t, htmlOrigin(&renders, "entry:one, list:post:en"), nil, nil)

	status, header, body := request(t, app, http.MethodGet, "/hello/", nil)
	if status != http.StatusOK || !strings.Contains(string(body), "render 1") {
		t.Fatalf("first response = %d %q", status, body)
	}
	if got := header.Get("X-Cache-Tags"); got != "" {
		t.Fatalf("X-Cache-Tags leaked to visitor: %q", got)
	}
	if got, want := header.Get("Cache-Control"), cacheControlValue(defaultCacheTTL, entryStaleIfError); got != want {
		t.Fatalf("Cache-Control = %q, want %q", got, want)
	}
	etag := header.Get("ETag")
	if etag == "" {
		t.Fatal("HTML response has no ETag")
	}

	status, _, body = request(t, app, http.MethodGet, "/hello/", nil)
	if status != http.StatusOK || !strings.Contains(string(body), "render 1") {
		t.Fatalf("second response = %d %q", status, body)
	}
	if got := renders.Load(); got != 1 {
		t.Fatalf("renders = %d, want 1 cache hit", got)
	}

	status, _, body = request(t, app, http.MethodGet, "/hello/", map[string]string{"If-None-Match": etag})
	if status != http.StatusNotModified || len(body) != 0 {
		t.Fatalf("conditional response = %d body %q, want 304 empty", status, body)
	}
	if got := renders.Load(); got != 1 {
		t.Fatalf("renders after conditional = %d, want 1", got)
	}
}

func TestConfiguredCacheTTLControlsFreshnessAndHeader(t *testing.T) {
	var renders atomic.Int64
	server := httptest.NewServer(htmlOrigin(&renders, "entry:ttl"))
	t.Cleanup(server.Close)
	base := time.Now()
	now := base
	app, err := NewApp(Config{
		Origin:   server.URL,
		Cache:    NewMemoryStore(1 << 20),
		Timeout:  time.Second,
		CacheTTL: 2 * time.Second,
		Now:      func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}

	_, header, body := request(t, app, http.MethodGet, "/ttl/", nil)
	if !strings.Contains(string(body), "render 1") {
		t.Fatalf("first body = %q", body)
	}
	if got, want := header.Get("Cache-Control"), "public, s-maxage=2, stale-while-revalidate=600, stale-if-error=604800"; got != want {
		t.Fatalf("Cache-Control = %q, want %q", got, want)
	}

	now = base.Add(1500 * time.Millisecond)
	_, _, body = request(t, app, http.MethodGet, "/ttl/", nil)
	if !strings.Contains(string(body), "render 1") || renders.Load() != 1 {
		t.Fatalf("fresh cache body %q renders %d, want first copy", body, renders.Load())
	}

	now = base.Add(2500 * time.Millisecond)
	_, _, body = request(t, app, http.MethodGet, "/ttl/", nil)
	if !strings.Contains(string(body), "render 2") || renders.Load() != 2 {
		t.Fatalf("expired cache body %q renders %d, want re-render", body, renders.Load())
	}
}

func TestPageWith400MediaTagsIsServedCachedAndPurged(t *testing.T) {
	tags := []string{"entry:123e4567-e89b-42d3-a456-426614174000", "group:123e4567-e89b-42d3-a456-426614174000", "lang:en", "site"}
	mediaTags := make([]string, 0, 400)
	for i := range 400 {
		tag := fmt.Sprintf("media:00000000-0000-4000-8000-%012x", i)
		mediaTags = append(mediaTags, tag)
		tags = append(tags, tag)
	}
	tagHeader := strings.Join(tags, ", ")
	t.Logf("cache-tag header with %d media tags holds %d tags in %d bytes", len(mediaTags), len(tags), len(tagHeader))

	var renders atomic.Int64
	cache := NewMemoryStore(1 << 20)
	app, _ := newTestDoor(t, htmlOrigin(&renders, tagHeader), cache, nil)

	status, _, body := request(t, app, http.MethodGet, "/media-heavy/", nil)
	if status != http.StatusOK || !strings.Contains(string(body), "render 1") {
		t.Fatalf("first response = %d %q, want 200 render 1", status, body)
	}
	status, _, body = request(t, app, http.MethodGet, "/media-heavy/", nil)
	if status != http.StatusOK || !strings.Contains(string(body), "render 1") || renders.Load() != 1 {
		t.Fatalf("second response = %d %q with %d renders, want cached render 1", status, body, renders.Load())
	}
	entry, ok, err := cache.Get(context.Background(), "/media-heavy/")
	if err != nil || !ok || entry.Purged {
		t.Fatalf("cached entry = %+v, %v, %v; want fresh", entry, ok, err)
	}
	for _, tag := range tags {
		if !slices.Contains(entry.Tags, tag) {
			t.Fatalf("cached entry is missing tag %q", tag)
		}
	}

	if err := cache.PurgeTags(context.Background(), []string{mediaTags[137]}); err != nil {
		t.Fatal(err)
	}
	status, _, body = request(t, app, http.MethodGet, "/media-heavy/", nil)
	if status != http.StatusOK || !strings.Contains(string(body), "render 2") || renders.Load() != 2 {
		t.Fatalf("response after purging one image = %d %q with %d renders, want render 2", status, body, renders.Load())
	}
}

func TestTagPurgeRevalidatesAndKeepsStaleCopy(t *testing.T) {
	var renders atomic.Int64
	cache := NewMemoryStore(1 << 20)
	app, _ := newTestDoor(t, htmlOrigin(&renders, "entry:one"), cache, nil)

	_, _, _ = request(t, app, http.MethodGet, "/purge-me/", nil)
	if err := cache.PurgeTags(context.Background(), []string{"entry:one"}); err != nil {
		t.Fatal(err)
	}
	entry, ok, err := cache.Get(context.Background(), "/purge-me/")
	if err != nil || !ok || !entry.Purged {
		t.Fatalf("purged entry lookup = %+v, %v, %v", entry, ok, err)
	}

	_, _, body := request(t, app, http.MethodGet, "/purge-me/", nil)
	if !strings.Contains(string(body), "render 2") || renders.Load() != 2 {
		t.Fatalf("after purge body %q renders %d, want render 2 once", body, renders.Load())
	}
	entry, ok, _ = cache.Get(context.Background(), "/purge-me/")
	if !ok || entry.Purged {
		t.Fatalf("revalidated entry = %+v, %v; want fresh", entry, ok)
	}
}

func TestPathTagPurgesOnlyThatAddress(t *testing.T) {
	var renders atomic.Int64
	cache := NewMemoryStore(1 << 20)
	app, _ := newTestDoor(t, htmlOrigin(&renders, "site"), cache, nil)

	_, _, _ = request(t, app, http.MethodGet, "/about/", nil)
	_, _, _ = request(t, app, http.MethodGet, "/", nil)
	if err := cache.PurgeTags(context.Background(), []string{deploy.PathTag("/about")}); err != nil {
		t.Fatal(err)
	}
	if entry, ok, err := cache.Get(context.Background(), "/about/"); err != nil || !ok || !entry.Purged {
		t.Fatalf("/about/ after purge = %+v, %v, %v; want purged", entry, ok, err)
	}
	if entry, ok, err := cache.Get(context.Background(), "/"); err != nil || !ok || entry.Purged {
		t.Fatalf("/ after purging /about = %+v, %v, %v; want still fresh", entry, ok, err)
	}
}

func TestStaleIfOriginError(t *testing.T) {
	var fail atomic.Bool
	var renders atomic.Int64
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		renders.Add(1)
		w.Header().Set("Content-Type", "text/html")
		w.Header().Set("X-Cache-Tags", "entry:stale")
		_, _ = io.WriteString(w, "cached good copy")
	})
	server := httptest.NewServer(origin)
	t.Cleanup(server.Close)
	base := time.Now()
	now := base
	app, err := NewApp(Config{Origin: server.URL, Cache: NewMemoryStore(1 << 20), Timeout: time.Second, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}

	status, _, body := request(t, app, http.MethodGet, "/stable/", nil)
	if status != http.StatusOK || string(body) != "cached good copy" {
		t.Fatalf("first response = %d %q", status, body)
	}
	now = base.Add(2 * defaultCacheTTL)
	fail.Store(true)
	status, _, body = request(t, app, http.MethodGet, "/stable/", nil)
	if status != http.StatusOK || string(body) != "cached good copy" {
		t.Fatalf("stale response = %d %q, want cached good copy", status, body)
	}
}

func TestPurgedPageIsNotServedOnOriginError(t *testing.T) {
	var calls atomic.Int64
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) > 1 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		w.Header().Set("X-Cache-Tags", "entry:withdrawn")
		_, _ = io.WriteString(w, "withdrawn page")
	})
	cache := NewMemoryStore(1 << 20)
	app, _ := newTestDoor(t, origin, cache, nil)

	request(t, app, http.MethodGet, "/withdrawn/", nil)
	if err := cache.PurgeTags(context.Background(), []string{"entry:withdrawn"}); err != nil {
		t.Fatal(err)
	}
	status, _, body := request(t, app, http.MethodGet, "/withdrawn/", nil)
	if status == http.StatusOK || strings.Contains(string(body), "withdrawn page") {
		t.Fatalf("after purge with origin 502 = %d %q, want the withdrawn page not served", status, body)
	}
}

func TestOriginNotFoundDeletesCachedPage(t *testing.T) {
	var calls atomic.Int64
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) > 1 {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "old page")
	})
	server := httptest.NewServer(origin)
	t.Cleanup(server.Close)
	base := time.Now()
	now := base
	cache := NewMemoryStore(1 << 20)
	app, err := NewApp(Config{Origin: server.URL, Cache: cache, Timeout: time.Second, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}

	request(t, app, http.MethodGet, "/gone-soon/", nil)
	now = base.Add(2 * defaultCacheTTL)
	if status, _, _ := request(t, app, http.MethodGet, "/gone-soon/", nil); status != http.StatusNotFound {
		t.Fatalf("expired page with origin 404 = %d, want 404", status)
	}
	if _, ok, _ := cache.Get(context.Background(), "/gone-soon/"); ok {
		t.Fatal("the cached copy survived the origin's 404")
	}
}

func TestSingleflightRendersOnce(t *testing.T) {
	var renders atomic.Int64
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		renders.Add(1)
		time.Sleep(100 * time.Millisecond)
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "one render")
	})
	app, _ := newTestDoor(t, origin, nil, nil)

	const requests = 8
	var wg sync.WaitGroup
	statuses := make(chan int, requests)
	for i := 0; i < requests; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			status, _, _ := request(t, app, http.MethodGet, "/flight/", nil)
			statuses <- status
		}()
	}
	wg.Wait()
	close(statuses)
	for status := range statuses {
		if status != http.StatusOK {
			t.Fatalf("concurrent status = %d, want 200", status)
		}
	}
	if got := renders.Load(); got != 1 {
		t.Fatalf("renders = %d, want singleflight exactly 1", got)
	}
}

func TestRedirectAppliesBeforeCache(t *testing.T) {
	var renders atomic.Int64
	cache := NewMemoryStore(1 << 20)
	now := time.Now()
	if err := cache.Set(context.Background(), "/old/", Entry{
		Body: []byte("cached but redirect wins"), Header: map[string][]string{"Content-Type": {"text/html"}},
		ETag: `"cached"`, StoredAt: now, ExpiresAt: now.Add(time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	redirectMap := map[string]redirects.Redirect{
		"/old/":  {SourcePath: "/old/", Target: "/new/", Status: 301},
		"/gone/": {SourcePath: "/gone/", Target: "/", Status: 410},
	}
	app, _ := newTestDoor(t, htmlOrigin(&renders, ""), cache, redirectMap)

	status, header, _ := request(t, app, http.MethodGet, "/old/", nil)
	if status != http.StatusMovedPermanently || header.Get("Location") != "/new/" {
		t.Fatalf("redirect = %d location %q, want 301 /new/", status, header.Get("Location"))
	}
	status, _, _ = request(t, app, http.MethodGet, "/gone/", nil)
	if status != http.StatusGone {
		t.Fatalf("gone status = %d, want 410", status)
	}
	if got := renders.Load(); got != 0 {
		t.Fatalf("origin renders = %d, want redirects before cache/origin", got)
	}
}

func TestFrontDoorDoesNotRedirectToSamePath(t *testing.T) {
	var renders atomic.Int64
	table := &fakeRedirectTable{items: []redirects.Redirect{
		{SourcePath: "/blog/*", Target: "/blog/x", Status: 301},
	}}
	redirectCache, err := NewRedirectCache(context.Background(), table)
	if err != nil {
		t.Fatalf("NewRedirectCache: %v", err)
	}
	origin := httptest.NewServer(htmlOrigin(&renders, ""))
	t.Cleanup(origin.Close)
	app, err := NewApp(Config{
		Origin:    origin.URL,
		Cache:     NewMemoryStore(1 << 20),
		Redirects: redirectCache,
		NotFound:  &fakeNotFound{},
		Timeout:   time.Second,
	})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}

	status, header, body := request(t, app, http.MethodGet, "/blog/x", nil)
	if status != http.StatusOK || header.Get("Location") != "" || !strings.Contains(string(body), "render 1") {
		t.Fatalf("self redirect response = %d location %q body %q, want the origin page", status, header.Get("Location"), body)
	}
}

func TestErrorResponsesAreNeverCached(t *testing.T) {
	var renders atomic.Int64
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := renders.Add(1)
		if n == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, "temporary failure")
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "recovered")
	})
	app, _ := newTestDoor(t, origin, nil, nil)

	status, _, body := request(t, app, http.MethodGet, "/flaky/", nil)
	if status != http.StatusInternalServerError || string(body) != "temporary failure" {
		t.Fatalf("first response = %d %q", status, body)
	}
	status, _, body = request(t, app, http.MethodGet, "/flaky/", nil)
	if status != http.StatusOK || string(body) != "recovered" {
		t.Fatalf("second response = %d %q; error appears cached", status, body)
	}
	if got := renders.Load(); got != 2 {
		t.Fatalf("renders = %d, want 2", got)
	}
}

func TestNotFoundPassesThroughAndIsRecorded(t *testing.T) {
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, "missing page")
	})
	app, notFound := newTestDoor(t, origin, nil, nil)

	status, _, body := request(t, app, http.MethodGet, "/missing/", map[string]string{
		"Referer": "https://example.com/links", "User-Agent": "Googlebot/2.1",
	})
	if status != http.StatusNotFound || string(body) != "missing page" {
		t.Fatalf("404 response = %d %q", status, body)
	}
	if !notFound.recorded("/missing/") {
		t.Fatalf("/missing/ was not recorded: %+v", notFound.paths)
	}
	want := redirects.NotFoundHit{Path: "/missing/", Referrer: "https://example.com/links", Bot: true}
	if notFound.hits[0] != want {
		t.Fatalf("recorded hit = %+v, want %+v", notFound.hits[0], want)
	}
}

func TestNonHTMLAssetsProxyWithoutCaching(t *testing.T) {
	var renders atomic.Int64
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := renders.Add(1)
		w.Header().Set("Content-Type", "text/css")
		_, _ = fmt.Fprintf(w, "body{v%d}", n)
	})
	app, _ := newTestDoor(t, origin, nil, nil)

	_, header, first := request(t, app, http.MethodGet, "/assets/site.css", nil)
	_, _, second := request(t, app, http.MethodGet, "/assets/site.css", nil)
	if string(first) == string(second) || renders.Load() != 2 {
		t.Fatalf("asset responses %q then %q renders %d; asset was cached", first, second, renders.Load())
	}
	if got := header.Get("Cache-Control"); got == cacheControlValue(defaultCacheTTL, pageStaleIfError) {
		t.Fatalf("asset got page-cache Cache-Control %q", got)
	}
}

func TestImageEndpointCachesByFullURL(t *testing.T) {
	var renders atomic.Int64
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		renders.Add(1)
		w.Header().Set("Content-Type", "image/webp")
		_, _ = io.WriteString(w, r.URL.RawQuery)
	})
	app := newImageTestDoor(t, origin, nil)

	_, firstHeader, first := request(t, app, http.MethodGet, "/_image/?href=%2Fmedia%2F2026%2F12%2F0b6f8a4e-6d1c-4c8e-9a51-3f2a1d7c9e10.jpg&w=640&f=webp&q=85", nil)
	_, _, second := request(t, app, http.MethodGet, "/_image/?href=%2Fmedia%2F2026%2F12%2F0b6f8a4e-6d1c-4c8e-9a51-3f2a1d7c9e10.jpg&w=640&f=webp&q=85", nil)
	_, _, differentWidth := request(t, app, http.MethodGet, "/_image/?href=%2Fmedia%2F2026%2F12%2F0b6f8a4e-6d1c-4c8e-9a51-3f2a1d7c9e10.jpg&w=750&f=webp&q=85", nil)
	if string(first) != string(second) || string(first) == string(differentWidth) {
		t.Fatalf("image bodies = %q, %q, %q", first, second, differentWidth)
	}
	if renders.Load() != 2 {
		t.Fatalf("renderer calls = %d, want 2", renders.Load())
	}
	if got := firstHeader.Get("Cache-Control"); got != imageCacheControl {
		t.Fatalf("Cache-Control = %q, want %q", got, imageCacheControl)
	}
	status, _, _ := request(t, app, http.MethodGet, "/_image/?href=%2Fmedia%2F2026%2F12%2F0b6f8a4e-6d1c-4c8e-9a51-3f2a1d7c9e10.jpg&w=640&f=webp&q=85", map[string]string{"If-None-Match": firstHeader.Get("ETag")})
	if status != http.StatusNotModified {
		t.Fatalf("conditional image request = %d, want 304", status)
	}
}

// The v parameter changes the URL browsers and CDNs see after a replace, but
// every v shares one front-door entry and one render, and the renderer never
// gets it.
func TestImageEndpointIgnoresVersionInCacheKey(t *testing.T) {
	var renders atomic.Int64
	var forwarded atomic.Value
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		renders.Add(1)
		forwarded.Store(r.URL.RawQuery)
		w.Header().Set("Content-Type", "image/webp")
		_, _ = io.WriteString(w, "webp")
	})
	store := NewMemoryStore(1 << 20)
	app := newImageTestDoor(t, origin, store)
	base := "/_image/?href=%2Fmedia%2F2026%2F12%2F0b6f8a4e-6d1c-4c8e-9a51-3f2a1d7c9e10.jpg&w=640&f=webp&q=85"

	for _, path := range []string{base + "&v=0123abcd", base + "&v=89abcdef", base} {
		status, header, body := request(t, app, http.MethodGet, path, nil)
		if status != http.StatusOK || string(body) != "webp" {
			t.Fatalf("GET %s = %d %q, want 200 \"webp\"", path, status, body)
		}
		if got := header.Get("Cache-Control"); got != imageCacheControl {
			t.Fatalf("GET %s Cache-Control = %q, want %q", path, got, imageCacheControl)
		}
	}
	if renders.Load() != 1 || len(store.entries) != 1 {
		t.Fatalf("renders = %d, cached entries = %d, want 1 and 1", renders.Load(), len(store.entries))
	}
	if got := forwarded.Load(); got != "f=webp&href=%2Fmedia%2F2026%2F12%2F0b6f8a4e-6d1c-4c8e-9a51-3f2a1d7c9e10.jpg&q=85&w=640" {
		t.Fatalf("renderer query = %v, want no v", got)
	}
	for _, bad := range []string{"&v=xyz", "&v=0123abcde", "&v=0123ABCD", "&v=", "&v=0123abcd&v=89abcdef"} {
		if status, _, _ := request(t, app, http.MethodGet, base+bad, nil); status != http.StatusBadRequest {
			t.Errorf("/_image/ with %q = %d, want 400", bad, status)
		}
	}
	if renders.Load() != 1 {
		t.Fatalf("renders after refused versions = %d, want 1", renders.Load())
	}
}

// A purge by address lists the versions a file had, and the endpoint answers any
// other version too.
func TestCDNPurgedByAddressKeepsAVersionedImageForAnHour(t *testing.T) {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/webp")
		_, _ = io.WriteString(w, "webp")
	}))
	t.Cleanup(origin.Close)
	const exact = "/_image/?href=%2Fmedia%2F2026%2F12%2F0b6f8a4e-6d1c-4c8e-9a51-3f2a1d7c9e10.jpg&w=640&q=85&f=webp"
	cases := []struct {
		name       string
		path       string
		shortByURL bool
	}{
		{"the spelling a purge lists", exact, false},
		{"a versioned spelling", exact + "&v=deadbeef", true},
		{"the same query reordered", "/_image/?href=%2Fmedia%2F2026%2F12%2F0b6f8a4e-6d1c-4c8e-9a51-3f2a1d7c9e10.jpg&w=640&f=webp&q=85", true},
		{"the same href unescaped", "/_image/?href=/media/2026/12/0b6f8a4e-6d1c-4c8e-9a51-3f2a1d7c9e10.jpg&w=640&q=85&f=webp", true},
		{"an added separator", exact + "&", true},
		{"an escaped path", strings.Replace(exact, "/_image/", "/%5Fimage/", 1), true},
		{"a path with a parent segment", "/a/.." + exact, true},
	}
	for _, byURL := range []bool{true, false} {
		for _, tc := range cases {
			// The spellings share a cache entry, so each one needs an empty cache.
			app, err := NewApp(Config{Origin: origin.URL, SiteURL: "https://site.test", Cache: NewMemoryStore(1 << 20), Timeout: time.Second, CDNPurgesByURL: byURL})
			if err != nil {
				t.Fatal(err)
			}
			short := byURL && tc.shortByURL
			// The second request is answered from the front door's cache.
			for _, from := range []string{"renderer", "cache"} {
				_, header, _ := request(t, app, http.MethodGet, tc.path, nil)
				if got := header.Get("Cache-Control"); strings.Contains(got, "s-maxage=3600") != short || !strings.Contains(got, "max-age=31536000") {
					t.Errorf("purged by address %v, %s (%s) from the %s: Cache-Control %q, want an hour at the CDN %v", byURL, tc.name, tc.path, from, got, short)
				}
			}
		}
	}
}

// A resized image stays fresh in the front door as long as browsers keep it.
func TestImageEndpointCachesForTheBrowserLifetime(t *testing.T) {
	origin := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/webp")
		_, _ = io.WriteString(w, "webp")
	})
	store := NewMemoryStore(1 << 20)
	app := newImageTestDoor(t, origin, store)
	request(t, app, http.MethodGet, "/_image/?href=%2Fmedia%2F2026%2F12%2F0b6f8a4e-6d1c-4c8e-9a51-3f2a1d7c9e10.jpg&w=640&f=webp&q=85", nil)
	if len(store.entries) != 1 {
		t.Fatalf("cached entries = %d, want 1", len(store.entries))
	}
	for _, element := range store.entries {
		entry := element.Value.(*memoryItem).entry
		if got := entry.ExpiresAt.Sub(entry.StoredAt); got != 31536000*time.Second {
			t.Fatalf("image fresh for %v, want the browser's max-age of a year", got)
		}
	}
}

func TestRendersAreAnonymousAndPrivateResponsesAreNotShared(t *testing.T) {
	var renders atomic.Int64
	var sawCredentials atomic.Bool
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		renders.Add(1)
		if r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
			sawCredentials.Store(true)
		}
		w.Header().Set("Content-Type", "text/html")
		switch r.URL.Path {
		case "/cookie/":
			w.Header().Set("Set-Cookie", "session=abc")
		case "/private/":
			w.Header().Set("Cache-Control", "private, max-age=0")
		}
		_, _ = io.WriteString(w, "page "+r.URL.RawQuery)
	})
	app, _ := newTestDoor(t, origin, nil, nil)
	credentials := map[string]string{"Cookie": "session=visitor", "Authorization": "Bearer secret"}

	for _, path := range []string{"/cookie/", "/private/"} {
		before := renders.Load()
		request(t, app, http.MethodGet, path, credentials)
		request(t, app, http.MethodGet, path, nil)
		if got := renders.Load() - before; got != 2 {
			t.Fatalf("%s renders = %d, want 2: a per-visitor response was shared", path, got)
		}
	}
	if sawCredentials.Load() {
		t.Fatal("the renderer received a visitor's cookie or authorization header")
	}

	// A query string never fills or reads the shared copy of the path.
	_, _, body := request(t, app, http.MethodGet, "/page/?variant=evil", nil)
	if string(body) != "page variant=evil" {
		t.Fatalf("query response = %q", body)
	}
	if _, _, body := request(t, app, http.MethodGet, "/page/", nil); string(body) != "page " {
		t.Fatalf("plain response = %q; the query variant was cached for everyone", body)
	}
}

func TestFrontDoorPassesRendererRedirectsToTheVisitor(t *testing.T) {
	var originURL string
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/blog/hello" {
			http.Redirect(w, r, originURL+"/blog/hello/?ref=x", http.StatusMovedPermanently)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("<h1>hello</h1>"))
	})
	server := httptest.NewServer(origin)
	t.Cleanup(server.Close)
	originURL = server.URL
	app, err := NewApp(Config{Origin: server.URL, Cache: NewMemoryStore(1 << 20), Redirects: fakeRedirects{}, Timeout: time.Second})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}

	status, header, _ := request(t, app, http.MethodGet, "/blog/hello", nil)
	if status != http.StatusMovedPermanently || header.Get("Location") != "/blog/hello/?ref=x" {
		t.Fatalf("GET /blog/hello = %d Location %q, want 301 to /blog/hello/?ref=x", status, header.Get("Location"))
	}
}

func TestFrontDoorRewritesRendererRedirectUnderOriginPrefix(t *testing.T) {
	var originURL string
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/internal/post" {
			http.Redirect(w, r, originURL+"/internal/post/?a=1#comments", http.StatusMovedPermanently)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	})
	server := httptest.NewServer(origin)
	t.Cleanup(server.Close)
	originURL = server.URL
	app, err := NewApp(Config{Origin: server.URL + "/internal", Cache: NewMemoryStore(1 << 20), Redirects: fakeRedirects{}, Timeout: time.Second})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}

	status, header, _ := request(t, app, http.MethodGet, "/post", nil)
	if status != http.StatusMovedPermanently || header.Get("Location") != "/post/?a=1#comments" {
		t.Fatalf("GET /post = %d Location %q, want 301 to /post/?a=1#comments", status, header.Get("Location"))
	}
}

func TestRequestLogsReportCacheStateOnEveryPath(t *testing.T) {
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("X-Cache-Tags", "site")
		_, _ = w.Write([]byte("<h1>ok</h1>"))
	}))
	t.Cleanup(server.Close)
	app, err := NewApp(Config{Origin: server.URL, Cache: NewMemoryStore(1 << 20), Redirects: fakeRedirects{}, NotFound: &fakeNotFound{}, Timeout: time.Second, LogRequests: true})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	request(t, app, http.MethodPost, "/contact/", nil)
	request(t, app, http.MethodGet, "/about/", nil)
	request(t, app, http.MethodGet, "/about/", nil)

	var states []string
	for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
		var rec map[string]any
		if json.Unmarshal([]byte(line), &rec) != nil || rec["msg"] != "request" {
			continue
		}
		state, _ := rec["cache"].(string)
		states = append(states, state)
	}
	if strings.Join(states, ",") != "bypass,miss,hit" {
		t.Fatalf("cache states = %v, want bypass, miss, hit", states)
	}
}

func TestConcurrentQueryRequestsRenderOnce(t *testing.T) {
	var renders atomic.Int64
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		renders.Add(1)
		time.Sleep(200 * time.Millisecond)
		w.Header().Set("Content-Type", "text/plain")
		_, _ = io.WriteString(w, "full list "+r.URL.RawQuery)
	})
	app, _ := newTestDoor(t, origin, nil, nil)

	const requests = 20
	var wg sync.WaitGroup
	for i := 0; i < requests; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if status, _, body := request(t, app, http.MethodGet, "/llms-full.txt?a=1", nil); status != http.StatusOK || string(body) != "full list a=1" {
				t.Errorf("concurrent query response = %d %q", status, body)
			}
		}()
	}
	wg.Wait()
	if got := renders.Load(); got != 1 {
		t.Fatalf("renders for %d identical query requests = %d, want 1", requests, got)
	}

	request(t, app, http.MethodGet, "/llms-full.txt?a=1", nil)
	if got := renders.Load(); got != 2 {
		t.Fatalf("renders after a later query request = %d, want 2: query responses must not be cached", got)
	}
}

func TestImageEndpointAllowsOnlyKnownTransforms(t *testing.T) {
	var renders atomic.Int64
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		renders.Add(1)
		w.Header().Set("Content-Type", "image/webp")
		_, _ = io.WriteString(w, r.URL.RawQuery)
	})
	app := newImageTestDoor(t, origin, nil)

	const file = "/media/2026/12/0b6f8a4e-6d1c-4c8e-9a51-3f2a1d7c9e10.png"
	const cdn = "https://cdn.test/site/2026/12/0b6f8a4e-6d1c-4c8e-9a51-3f2a1d7c9e10.png"
	a := url.QueryEscape(file)
	const rest = "&f=webp&q=85"
	for _, query := range []string{
		"href=" + a + "&w=640" + rest + "&z=1",
		"w=640" + rest,
		"href=" + a + rest,
		"href=" + a + "&w=640&q=85",
		"href=" + a + "&w=640&f=webp",
		// Only the listed widths, WebP and quality 85, with no height.
		"href=" + a + "&w=0640" + rest,
		"href=" + a + "&w=700" + rest,
		"href=" + a + "&w=900" + rest,
		"href=" + a + "&w=1200" + rest,
		"href=" + a + "&w=2048" + rest,
		"href=" + a + "&w=640&h=320" + rest,
		"href=" + a + "&w=640&f=avif&q=85",
		"href=" + a + "&w=640&f=png&q=85",
		"href=" + a + "&w=640&f=webp&q=90",
		"href=" + a + "&w=640&w=750" + rest,
		"href=" + a + "&w=640&fit=cover" + rest,
		// Only uploaded media files, as a /media/ path or under the public
		// media origin, and only in the one spelling the site writes.
		"href=" + url.QueryEscape("/media/a.png") + "&w=640" + rest,
		"href=" + url.QueryEscape("/_astro/hero.png") + "&w=640" + rest,
		"href=" + url.QueryEscape("/hero.svg") + "&w=640" + rest,
		"href=" + url.QueryEscape("media/2026/12/0b6f8a4e-6d1c-4c8e-9a51-3f2a1d7c9e10.png") + "&w=640" + rest,
		"href=" + url.QueryEscape("/media/../admin/0b6f8a4e-6d1c-4c8e-9a51-3f2a1d7c9e10.png") + "&w=640" + rest,
		"href=" + url.QueryEscape("/media/%2e%2e/admin/0b6f8a4e-6d1c-4c8e-9a51-3f2a1d7c9e10.png") + "&w=640" + rest,
		"href=" + url.QueryEscape("/media/2026/%31%32/0b6f8a4e-6d1c-4c8e-9a51-3f2a1d7c9e10.png") + "&w=640" + rest,
		"href=" + url.QueryEscape("/media//2026/12/0b6f8a4e-6d1c-4c8e-9a51-3f2a1d7c9e10.png") + "&w=640" + rest,
		"href=" + url.QueryEscape("/media/pending/2026/12/0b6f8a4e-6d1c-4c8e-9a51-3f2a1d7c9e10.png") + "&w=640" + rest,
		"href=" + url.QueryEscape("/media/2026/12/0B6F8A4E-6D1C-4C8E-9A51-3F2A1D7C9E10.png") + "&w=640" + rest,
		"href=" + url.QueryEscape("/media/2026/12/0b6f8a4e6d1c4c8e9a513f2a1d7c9e10.png") + "&w=640" + rest,
		"href=" + url.QueryEscape("/media/2026/12/0b6f8a4e-6d1c-4c8e-9a51-3f2a1d7c9e10.PNG") + "&w=640" + rest,
		"href=" + url.QueryEscape("https://site.test"+file) + "&w=640" + rest,
		"href=" + url.QueryEscape("http://api:8080"+file) + "&w=640" + rest,
		"href=" + url.QueryEscape("https://evil.example"+file) + "&w=640" + rest,
		"href=" + url.QueryEscape("http://169.254.169.254"+file) + "&w=640" + rest,
		"href=" + url.QueryEscape("//evil.example"+file) + "&w=640" + rest,
		"href=" + url.QueryEscape("file://"+file) + "&w=640" + rest,
		"href=" + url.QueryEscape(file+"?x=1") + "&w=640" + rest,
		"href=" + url.QueryEscape(file+"?") + "&w=640" + rest,
		"href=" + url.QueryEscape(file+"#x") + "&w=640" + rest,
		"href=" + url.QueryEscape("/\\evil.example"+file) + "&w=640" + rest,
		"href=" + url.QueryEscape("https://CDN.test/site/2026/12/0b6f8a4e-6d1c-4c8e-9a51-3f2a1d7c9e10.png") + "&w=640" + rest,
		"href=" + url.QueryEscape("https://cdn.test:443/site/2026/12/0b6f8a4e-6d1c-4c8e-9a51-3f2a1d7c9e10.png") + "&w=640" + rest,
		"href=" + url.QueryEscape("https://user@cdn.test/site/2026/12/0b6f8a4e-6d1c-4c8e-9a51-3f2a1d7c9e10.png") + "&w=640" + rest,
		"href=" + url.QueryEscape("https://cdn.test/other/0b6f8a4e-6d1c-4c8e-9a51-3f2a1d7c9e10.png") + "&w=640" + rest,
	} {
		if status, _, _ := request(t, app, http.MethodGet, "/_image/?"+query, nil); status != http.StatusBadRequest {
			t.Errorf("/_image/?%s = %d, want 400", query, status)
		}
	}
	if got := renders.Load(); got != 0 {
		t.Fatalf("renderer calls for refused transforms = %d, want 0", got)
	}

	status, _, body := request(t, app, http.MethodGet, "/_image/?w=640&href="+a+"&q=85&f=webp", nil)
	if status != http.StatusOK || string(body) != "f=webp&href="+a+"&q=85&w=640" {
		t.Fatalf("allowed transform = %d %q, want the canonical query forwarded", status, body)
	}
	request(t, app, http.MethodGet, "/_image/?href="+a+"&f=webp&q=85&w=640", nil)
	request(t, app, http.MethodGet, "/_image/?href=/media/2026/12/0b6f8a4e-6d1c-4c8e-9a51-3f2a1d7c9e10.png&f=webp&q=85&w=640", nil)
	if got := renders.Load(); got != 1 {
		t.Fatalf("renderer calls for one transform written three ways = %d, want 1", got)
	}
	for _, query := range []string{
		"href=" + a + "&w=1920" + rest,
		"href=" + a + "&w=828" + rest,
		"href=" + url.QueryEscape(cdn) + "&w=750" + rest,
	} {
		if status, _, _ := request(t, app, http.MethodGet, "/_image/?"+query, nil); status != http.StatusOK {
			t.Errorf("/_image/?%s = %d, want 200", query, status)
		}
	}
}

func TestImageEndpointHasOneSpelling(t *testing.T) {
	var renders atomic.Int64
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		renders.Add(1)
		w.Header().Set("Content-Type", "image/webp")
		_, _ = io.WriteString(w, "copy")
	})
	app := newImageTestDoor(t, origin, nil)
	const query = "?href=%2Fmedia%2F2026%2F12%2F0b6f8a4e-6d1c-4c8e-9a51-3f2a1d7c9e10.png&w=1919&f=avif&q=100"
	for _, path := range []string{"/%255Fimage/", "/%25255Fimage/", "/%255fimage/", "/_image", "/_image//", "/%5Fimage",
		"//_image/", "///_image/", "/a/..//_image/", "/%2F_image/", "/%2e%2e//_image/", "/%5C_image/", "//%5Fimage/", "/%0A/_image/"} {
		for _, method := range []string{http.MethodGet, http.MethodPost} {
			if status, _, _ := request(t, app, method, path+query, nil); status != http.StatusNotFound {
				t.Errorf("%s %s = %d, want 404", method, path, status)
			}
		}
	}
	// A malformed escape does not parse as a URL.
	for _, path := range []string{"/%%35Fimage/", "/%5%46image/", "/%2%355Fimage/"} {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.URL.Opaque = path + query
		resp, err := app.Test(req, fiber.TestConfig{Timeout: 3 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", path, resp.StatusCode)
		}
	}
	if got := renders.Load(); got != 0 {
		t.Fatalf("renderer calls = %d, want 0", got)
	}
	if status, _, _ := request(t, app, http.MethodGet, "/%5Fimage/?href=%2Fmedia%2F2026%2F12%2F0b6f8a4e-6d1c-4c8e-9a51-3f2a1d7c9e10.png&w=640&f=webp&q=85", nil); status != http.StatusOK {
		t.Fatalf("escaped underscore = %d, want the image endpoint's 200", status)
	}
}

// net/url encodes a path again when it holds a byte it does not accept, and an
// escaped slash then becomes a real one that the image rule never saw.
func TestTheRendererGetsThePathTheDoorChecked(t *testing.T) {
	var arrived atomic.Value
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		arrived.Store(strings.SplitN(r.RequestURI, "?", 2)[0])
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, "page")
	})
	app := newImageTestDoor(t, origin, nil)
	for path, want := range map[string]string{
		`/a\b/..%2F_image/`:                    "/a%5Cb/..%2F_image/",
		`/a"%2F..%2F_image%2F%2F..%2F`:         "/a%22%2F..%2F_image%2F%2F..%2F",
		`/preview/a"%2F..%2F..%2F_image/`:      "/preview/a%22%2F..%2F..%2F_image/",
		"/%D7%A9%D7%9C%D7%95%D7%9D/a%2Fb%20c/": "/%D7%A9%D7%9C%D7%95%D7%9D/a%2Fb%20c/",
	} {
		arrived.Store("")
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.URL.Opaque = path + "?w=640"
		resp, err := app.Test(req, fiber.TestConfig{Timeout: 3 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if got := arrived.Load(); got != want {
			t.Errorf("GET %s reached the renderer as %q, want %q", path, got, want)
		}
	}
}

func TestImageEndpointAnswersBusyPastTheRenderCap(t *testing.T) {
	var calls atomic.Int64
	release := make(chan struct{})
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		<-release
		w.Header().Set("Content-Type", "image/webp")
	})
	server := httptest.NewServer(origin)
	t.Cleanup(server.Close)
	t.Cleanup(func() { close(release) })
	app, err := NewApp(Config{Origin: server.URL, Cache: NewMemoryStore(1 << 20), Timeout: 300 * time.Millisecond})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	image := func(n int) *http.Request {
		return httptest.NewRequest(http.MethodGet, fmt.Sprintf("/_image/?href=%%2Fmedia%%2F2026%%2F12%%2F%08x-6d1c-4c8e-9a51-3f2a1d7c9e10.png&w=640&f=webp&q=85", n), nil)
	}
	var started sync.WaitGroup
	for n := range imageRenderConcurrency {
		started.Go(func() {
			if resp, err := app.Test(image(n), fiber.TestConfig{Timeout: 5 * time.Second}); err == nil {
				_ = resp.Body.Close()
			}
		})
	}
	for calls.Load() < imageRenderConcurrency {
		time.Sleep(5 * time.Millisecond)
	}
	resp, err := app.Test(image(imageRenderConcurrency), fiber.TestConfig{Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("request past the cap: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable || resp.Header.Get("Retry-After") == "" {
		t.Fatalf("request past the cap = %d (Retry-After %q), want 503 with Retry-After", resp.StatusCode, resp.Header.Get("Retry-After"))
	}
	if got := calls.Load(); got != imageRenderConcurrency {
		t.Fatalf("renderer calls = %d, want %d", got, imageRenderConcurrency)
	}
	started.Wait()
}

func TestImageEndpointCapsConcurrentRenders(t *testing.T) {
	var running, peak atomic.Int64
	release := make(chan struct{})
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		now := running.Add(1)
		for {
			old := peak.Load()
			if now <= old || peak.CompareAndSwap(old, now) {
				break
			}
		}
		<-release
		running.Add(-1)
		w.Header().Set("Content-Type", "image/webp")
		_, _ = io.WriteString(w, r.URL.RawQuery)
	})
	server := httptest.NewServer(origin)
	t.Cleanup(server.Close)
	app, err := NewApp(Config{Origin: server.URL, Cache: NewMemoryStore(1 << 20), Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	const requests = imageRenderConcurrency + 3
	var done sync.WaitGroup
	for n := range requests {
		done.Go(func() {
			path := fmt.Sprintf("/_image/?href=%%2Fmedia%%2F2026%%2F12%%2F%08x-6d1c-4c8e-9a51-3f2a1d7c9e10.png&w=640&f=webp&q=85", n)
			req := httptest.NewRequest(http.MethodGet, path, nil)
			resp, err := app.Test(req, fiber.TestConfig{Timeout: 10 * time.Second})
			if err != nil {
				t.Errorf("request %d: %v", n, err)
				return
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Errorf("request %d = %d, want 200", n, resp.StatusCode)
			}
		})
	}
	for running.Load() < imageRenderConcurrency {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
	close(release)
	done.Wait()
	if got := peak.Load(); got != imageRenderConcurrency {
		t.Fatalf("renders in flight at once = %d, want %d", got, imageRenderConcurrency)
	}
}

func TestImageEndpointLimitsRendersPerClient(t *testing.T) {
	var renders atomic.Int64
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		renders.Add(1)
		w.Header().Set("Content-Type", "image/webp")
		_, _ = io.WriteString(w, r.URL.RawQuery)
	})
	app := newImageTestDoor(t, origin, nil)
	image := func(n int) string {
		return fmt.Sprintf("/_image/?href=%%2Fmedia%%2F2026%%2F12%%2F%08x-6d1c-4c8e-9a51-3f2a1d7c9e10.png&w=640&f=webp&q=85", n)
	}
	for n := range imageRenderRate {
		if status, _, _ := request(t, app, http.MethodGet, image(n), nil); status != http.StatusOK {
			t.Fatalf("render %d = %d, want 200", n, status)
		}
	}
	status, header, _ := request(t, app, http.MethodGet, image(imageRenderRate), nil)
	if status != http.StatusTooManyRequests || header.Get("Retry-After") == "" {
		t.Fatalf("render over the budget = %d (Retry-After %q), want 429 with Retry-After", status, header.Get("Retry-After"))
	}
	if got := renders.Load(); got != imageRenderRate {
		t.Fatalf("renderer calls = %d, want %d", got, imageRenderRate)
	}
	if status, _, _ := request(t, app, http.MethodGet, image(0), nil); status != http.StatusOK {
		t.Fatalf("cached copy over the budget = %d, want 200", status)
	}
}

// newImageTestDoor serves the site at https://site.test with public media
// under https://cdn.test/site/.
func newImageTestDoor(t *testing.T, origin http.Handler, cache Store) *fiber.App {
	t.Helper()
	server := httptest.NewServer(origin)
	t.Cleanup(server.Close)
	if cache == nil {
		cache = NewMemoryStore(1 << 20)
	}
	app, err := NewApp(Config{Origin: server.URL, SiteURL: "https://site.test", Media: &fakeMediaDriver{publicURL: "https://cdn.test/site/probe"}, Cache: cache, Timeout: time.Second})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	return app
}

func TestRendererRedirectNeverPointsOffSite(t *testing.T) {
	var originURL string
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, originURL+"//evil.example/x", http.StatusFound)
	})
	server := httptest.NewServer(origin)
	t.Cleanup(server.Close)
	originURL = server.URL
	for _, base := range []string{server.URL, server.URL + "/internal"} {
		app, err := NewApp(Config{Origin: base, Cache: NewMemoryStore(1 << 20), Timeout: time.Second})
		if err != nil {
			t.Fatalf("NewApp: %v", err)
		}
		if base != server.URL {
			originURL = server.URL + "/internal"
		}
		_, header, _ := request(t, app, http.MethodGet, "/post", nil)
		if loc := header.Get("Location"); strings.HasPrefix(loc, "//") || !strings.HasPrefix(loc, "/") {
			t.Fatalf("origin %s: Location = %q, want a path on this site", base, loc)
		}
	}
}

func TestConcurrentRequestsDoNotShareAVisitorsCookie(t *testing.T) {
	var renders atomic.Int64
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := renders.Add(1)
		time.Sleep(100 * time.Millisecond)
		w.Header().Set("Content-Type", "text/html")
		w.Header().Set("Set-Cookie", fmt.Sprintf("session=%d", n))
		_, _ = io.WriteString(w, "page")
	})
	app, _ := newTestDoor(t, origin, nil, nil)

	const requests = 5
	cookies := make(chan string, requests)
	var wg sync.WaitGroup
	for i := 0; i < requests; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, header, _ := request(t, app, http.MethodGet, "/cookie-page/", nil)
			cookies <- header.Get("Set-Cookie")
		}()
	}
	wg.Wait()
	close(cookies)
	seen := map[string]bool{}
	for cookie := range cookies {
		if seen[cookie] {
			t.Fatalf("two visitors received the same Set-Cookie %q", cookie)
		}
		seen[cookie] = true
	}
}

func TestRendererReceivesPathEncodedOnce(t *testing.T) {
	var got atomic.Value
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.Store(r.RequestURI)
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "page")
	})
	app, _ := newTestDoor(t, origin, nil, nil)

	for _, path := range []string{"/%D7%A9%D7%9C/", "/a%2Fb/", "/plain/"} {
		request(t, app, http.MethodGet, path, nil)
		if uri, _ := got.Load().(string); uri != path {
			t.Errorf("renderer received %q for %q", uri, path)
		}
	}
}

func TestTaggedRendererRedirectIsCachedUntilPurged(t *testing.T) {
	var renders atomic.Int64
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		renders.Add(1)
		w.Header().Set("Location", "/de/")
		w.Header().Set("X-Cache-Tags", "site")
		w.WriteHeader(http.StatusMovedPermanently)
	})
	cache := NewMemoryStore(1 << 20)
	app, _ := newTestDoor(t, origin, cache, nil)

	for i := 0; i < 2; i++ {
		status, header, _ := request(t, app, http.MethodGet, "/de/start/", nil)
		if status != http.StatusMovedPermanently || header.Get("Location") != "/de/" || header.Get("Cache-Control") == "" {
			t.Fatalf("GET %d = %d Location %q Cache-Control %q, want cacheable 301 to /de/", i, status, header.Get("Location"), header.Get("Cache-Control"))
		}
		if header.Get("X-Cache-Tags") != "" {
			t.Fatalf("GET %d leaked X-Cache-Tags %q", i, header.Get("X-Cache-Tags"))
		}
	}
	if renders.Load() != 1 {
		t.Fatalf("renders = %d, want 1", renders.Load())
	}
	if err := cache.PurgeTags(context.Background(), []string{"site"}); err != nil {
		t.Fatal(err)
	}
	_, _, _ = request(t, app, http.MethodGet, "/de/start/", nil)
	if renders.Load() != 2 {
		t.Fatalf("renders after purge = %d, want 2", renders.Load())
	}
}

func TestImageHrefOnPublicMediaOrigin(t *testing.T) {
	const name = "/2026/12/0b6f8a4e-6d1c-4c8e-9a51-3f2a1d7c9e10.png"
	const base = "https://media.example.com/site/"
	for href, want := range map[string]bool{
		"https://media.example.com/site" + name:                                               true,
		"https://media.example.com/other" + name:                                              false,
		"https://evil.example/site" + name:                                                    false,
		"https://Media.example.com/site" + name:                                               false,
		"HTTPS://media.example.com/site" + name:                                               false,
		"https://media.example.com:443/site" + name:                                           false,
		"https://media.example.com/site/2026/%31%32/0b6f8a4e-6d1c-4c8e-9a51-3f2a1d7c9e10.png": false,
		"https://media.example.com/site/pending" + name:                                       false,
		"https://media.example.com/site/Pending" + name:                                       false,
		"https://media.example.com/site/PENDING" + name:                                       false,
		"/media" + name:                   true,
		"/media/pending" + name:           false,
		"/media/Pending" + name:           false,
		"/media/PENDING" + name:           false,
		"/media/2026/pEnDiNg/12/x" + name: false,
	} {
		if got := imageHref(href, base); got != want {
			t.Errorf("imageHref(%q) = %v, want %v", href, got, want)
		}
	}
	if imageHref("https://media.example.com/site"+name, "") {
		t.Error("a public media URL was accepted with no public origin configured")
	}
}
