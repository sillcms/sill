package sitecache

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"gocms/api/internal/deploy"
)

// searchPageOrigin renders like the Astro search page: no-store, no cache tags.
func searchPageOrigin(renders *atomic.Int64) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := renders.Add(1)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = fmt.Fprintf(w, "<html>render %d path=%s query=%s</html>", n, r.URL.Path, r.URL.RawQuery)
	})
}

func TestSearchPageRendersOncePerNormalisedQuery(t *testing.T) {
	var renders atomic.Int64
	store := NewMemoryStore(1 << 20)
	app, _ := newTestDoor(t, searchPageOrigin(&renders), store, nil)

	status, header, body := request(t, app, http.MethodGet, "/search/?q=Hello%20%20World&utm_source=x", nil)
	if status != http.StatusOK || !strings.Contains(string(body), "render 1 path=/search/ query=q=hello+world<") {
		t.Fatalf("first search = %d %s, want the renderer to get only the normalised q", status, body)
	}
	if got := header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
	for _, path := range []string{
		"/search/?q=Hello%20%20World&utm_source=x",
		"/search/?q=+hello+world+",
		"/search/?ref=y&q=HELLO%09world",
	} {
		status, header, body := request(t, app, http.MethodGet, path, nil)
		if status != http.StatusOK || !strings.Contains(string(body), "render 1 ") {
			t.Fatalf("%s = %d %s, want the cached first render", path, status, body)
		}
		if got := header.Get("Cache-Control"); got != "no-store" {
			t.Fatalf("%s Cache-Control = %q, want no-store", path, got)
		}
	}
	if renders.Load() != 1 {
		t.Fatalf("renders = %d, want 1", renders.Load())
	}

	status, _, body = request(t, app, http.MethodGet, "/fr/search/?q=hello+world", nil)
	if status != http.StatusOK || !strings.Contains(string(body), "path=/fr/search/") || renders.Load() != 2 {
		t.Fatalf("other language = %d %s, renders %d; want its own render", status, body, renders.Load())
	}

	key := "/search/?q=hello+world"
	entry, ok, _ := store.Get(context.Background(), key)
	if !ok || !slices.Contains(entry.Tags, publicAPITag) {
		t.Fatalf("cached search page = %+v/%v, want tagged %q", entry, ok, publicAPITag)
	}
	if _, inSearchLane := store.entries[key]; !inSearchLane || store.entries[key].Value.(*memoryItem).lane != &store.searches {
		t.Fatalf("%s is not in the searches lane", key)
	}
}

func TestSearchPageWithoutQueryIsThePlainForm(t *testing.T) {
	var renders atomic.Int64
	app, _ := newTestDoor(t, searchPageOrigin(&renders), nil, nil)
	status, _, body := request(t, app, http.MethodGet, "/search/?q=%20&utm_source=x", nil)
	if status != http.StatusOK || !strings.Contains(string(body), "query=<") {
		t.Fatalf("blank q = %d %s, want the form rendered without a query", status, body)
	}
	for range publicAPISearchRate + 1 {
		if status, _, body := request(t, app, http.MethodGet, "/search/", nil); status != http.StatusOK {
			t.Fatalf("plain form = %d %s, want 200 outside the search budget", status, body)
		}
	}
}

func TestSearchPageMissesShareTheSearchAPIBudget(t *testing.T) {
	var renders atomic.Int64
	app, _ := newTestDoor(t, searchPageOrigin(&renders), nil, nil)

	cached := "/search/?q=cached"
	if status, _, body := request(t, app, http.MethodGet, cached, nil); status != http.StatusOK {
		t.Fatalf("first search = %d %s", status, body)
	}
	for i := 1; i < publicAPISearchRate; i++ {
		if status, _, body := request(t, app, http.MethodGet, fmt.Sprintf("/search/?q=word%d", i), nil); status != http.StatusOK {
			t.Fatalf("search miss %d = %d %s, want 200 within the budget", i, status, body)
		}
	}

	status, header, body := request(t, app, http.MethodGet, "/search/?q=one+more", nil)
	if status != http.StatusTooManyRequests || header.Get("Retry-After") == "" {
		t.Fatalf("search miss over budget = %d %v %s, want 429 with Retry-After", status, header, body)
	}
	if header.Get("Cache-Control") != "no-store" || !strings.Contains(header.Get("Content-Type"), "text/html") {
		t.Fatalf("429 headers = %v, want an uncacheable HTML page", header)
	}
	if renders.Load() != publicAPISearchRate {
		t.Fatalf("renders = %d, want %d: an over-budget search must not reach the renderer", renders.Load(), publicAPISearchRate)
	}
	if status, _, body := request(t, app, http.MethodGet, cached, nil); status != http.StatusOK || !strings.Contains(string(body), "render 1 ") {
		t.Fatalf("cached search over budget = %d %s, want the cached page", status, body)
	}
}

func TestSearchPageAndSearchAPIDrawOnOneBudget(t *testing.T) {
	var renders, hits atomic.Int64
	var sawCredentials atomic.Bool
	api := publicAPIUpstream(&hits, &sawCredentials)
	app, _ := newPublicAPITestDoor(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, publicAPIPrefix) {
			api.ServeHTTP(w, r)
			return
		}
		searchPageOrigin(&renders).ServeHTTP(w, r)
	}), nil)
	for i := range publicAPISearchRate {
		if status, _, body := request(t, app, http.MethodGet, fmt.Sprintf("/api/public/v1/search?q=word%d&lang=en", i), nil); status != http.StatusOK {
			t.Fatalf("API search %d = %d %s", i, status, body)
		}
	}
	if status, _, _ := request(t, app, http.MethodGet, "/search/?q=page", nil); status != http.StatusTooManyRequests || renders.Load() != 0 {
		t.Fatalf("page search after API budget = %d, renders %d; want 429 and no render", status, renders.Load())
	}
}

func TestSearchPageBusyRenderIsNotCached(t *testing.T) {
	var renders atomic.Int64
	app, _ := newTestDoor(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		renders.Add(1)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte("<html>busy</html>"))
	}), nil, nil)
	for range 2 {
		status, header, _ := request(t, app, http.MethodGet, "/search/?q=x", nil)
		if status != http.StatusServiceUnavailable || header.Get("Cache-Control") != "no-store" {
			t.Fatalf("busy search = %d, Cache-Control %q", status, header.Get("Cache-Control"))
		}
	}
	if renders.Load() != 2 {
		t.Fatalf("renders = %d, want 2: a busy page is not cached", renders.Load())
	}
}

func TestNonSearchPathsKeepTheirQueryAndCaching(t *testing.T) {
	var renders atomic.Int64
	app, _ := newTestDoor(t, searchPageOrigin(&renders), nil, nil)
	for range 2 {
		status, _, body := request(t, app, http.MethodGet, "/hello/?q=Hello%20%20World&x=1", nil)
		if status != http.StatusOK || !strings.Contains(string(body), "query=q=Hello%20%20World&x=1<") {
			t.Fatalf("non-search page = %d %s, want the raw query passed on", status, body)
		}
	}
	if renders.Load() != 2 {
		t.Fatalf("renders = %d, want 2: a query on another path is still never cached", renders.Load())
	}
	for range publicAPISearchRate + 1 {
		request(t, app, http.MethodGet, "/searchable/?q=x", nil)
	}
	if status, _, _ := request(t, app, http.MethodGet, "/search/?q=still+allowed", nil); status != http.StatusOK {
		t.Fatalf("search after other query pages = %d, want 200: other paths do not spend the budget", status)
	}
}

func TestPublishPurgesCachedSearchPage(t *testing.T) {
	pool := notifyTestPool(t)
	channel := "sitecache_purge_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	var renders atomic.Int64
	store := NewMemoryStore(1 << 20)
	app, _ := newTestDoor(t, searchPageOrigin(&renders), store, nil)
	path := "/search/?q=hello"
	request(t, app, http.MethodGet, path, nil)
	request(t, app, http.MethodGet, path, nil)
	if renders.Load() != 1 {
		t.Fatalf("renders before publish = %d, want 1", renders.Load())
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	listener := &NotifyListener{Pool: pool, Store: store, Channel: channel}
	go func() { _ = listener.Run(ctx) }()
	publisher := CachePublisher{Pool: pool, Channel: channel}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if err := publisher.Publish(ctx, deploy.PublishEvent{Tags: []string{"entry:changed"}}); err != nil {
			t.Fatalf("publish: %v", err)
		}
		if entry, ok, _ := store.Get(context.Background(), path); ok && entry.Purged {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	status, _, body := request(t, app, http.MethodGet, path, nil)
	if status != http.StatusOK || renders.Load() != 2 {
		t.Fatalf("search page after publish = %d %s, renders %d; want a fresh render", status, body, renders.Load())
	}
}
