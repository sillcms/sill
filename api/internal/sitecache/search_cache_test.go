package sitecache

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"gocms/api/internal/deploy"
)

func TestPublicAPISearchVariantsShareOneCacheEntry(t *testing.T) {
	var hits atomic.Int64
	var sawCredentials atomic.Bool
	app, cache := newPublicAPITestDoor(t, publicAPIUpstream(&hits, &sawCredentials), nil)

	status, header, body := request(t, app, http.MethodGet, "/api/public/v1/search?q=Hello%20%20World&lang=en&utm_source=x", nil)
	if status != http.StatusOK || !strings.Contains(string(body), `"query":"lang=en&limit=20&q=hello+world"`) {
		t.Fatalf("first search = %d %s", status, body)
	}
	if got := header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
	for _, path := range []string{
		"/api/public/v1/search?q=Hello%20%20World&lang=en&utm_source=x",
		"/api/public/v1/search?lang=en&q=+hello+world+&limit=20",
		"/api/public/v1/search?q=HELLO%09world&ref=y&lang=en",
	} {
		status, header, body := request(t, app, http.MethodGet, path, nil)
		if status != http.StatusOK || !strings.Contains(string(body), `"upstream":1`) {
			t.Fatalf("%s = %d %s, want the cached first response", path, status, body)
		}
		if got := header.Get("Cache-Control"); got != "no-store" {
			t.Fatalf("%s Cache-Control = %q, want no-store", path, got)
		}
	}
	if hits.Load() != 1 {
		t.Fatalf("upstream hits = %d, want 1", hits.Load())
	}

	for _, path := range []string{
		"/api/public/v1/search?q=hello+world&lang=en&limit=500",
		"/api/public/v1/search?q=hello+world&lang=en&limit=50",
	} {
		request(t, app, http.MethodGet, path, nil)
	}
	if hits.Load() != 2 {
		t.Fatalf("upstream hits after limit 500 and 50 = %d, want 2", hits.Load())
	}
	request(t, app, http.MethodGet, "/api/public/v1/search?q=hello+world&lang=de", nil)
	if hits.Load() != 3 {
		t.Fatalf("upstream hits after another language = %d, want 3", hits.Load())
	}

	entry, ok, _ := cache.Get(context.Background(), "/api/public/v1/search?lang=en&limit=20&q=hello+world")
	if !ok || len(entry.Tags) != 1 || entry.Tags[0] != publicAPITag {
		t.Fatalf("normalised entry = %+v/%v, want tagged %q", entry, ok, publicAPITag)
	}
}

func TestPublicAPISearchInvalidLimitIsNotCached(t *testing.T) {
	var hits atomic.Int64
	upstream := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = fmt.Fprintf(w, `{"query":%q}`, r.URL.RawQuery)
	})
	app, _ := newPublicAPITestDoor(t, upstream, nil)
	for range 2 {
		status, _, body := request(t, app, http.MethodGet, "/api/public/v1/search?q=a&lang=en&limit=abc", nil)
		if status != http.StatusUnprocessableEntity || !strings.Contains(string(body), "limit=abc") {
			t.Fatalf("invalid limit = %d %s, want the origin's 422 for the raw query", status, body)
		}
	}
	if hits.Load() != 2 {
		t.Fatalf("upstream hits = %d, want 2", hits.Load())
	}
}

func TestPublishPurgesCachedSearch(t *testing.T) {
	pool := notifyTestPool(t)
	channel := "sitecache_purge_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	var hits atomic.Int64
	var sawCredentials atomic.Bool
	app, cache := newPublicAPITestDoor(t, publicAPIUpstream(&hits, &sawCredentials), nil)
	path := "/api/public/v1/search?q=hello&lang=en"
	request(t, app, http.MethodGet, path, nil)
	request(t, app, http.MethodGet, path, nil)
	if hits.Load() != 1 {
		t.Fatalf("upstream hits before publish = %d, want 1", hits.Load())
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	listener := &NotifyListener{Pool: pool, Store: cache, Channel: channel}
	go func() { _ = listener.Run(ctx) }()
	publisher := CachePublisher{Pool: pool, Channel: channel}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if err := publisher.Publish(ctx, deploy.PublishEvent{Tags: []string{"entry:changed"}}); err != nil {
			t.Fatalf("publish: %v", err)
		}
		if entry, ok, _ := cache.Get(context.Background(), "/api/public/v1/search?lang=en&limit=20&q=hello"); ok && entry.Purged {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	status, _, body := request(t, app, http.MethodGet, path, nil)
	if status != http.StatusOK || hits.Load() != 2 {
		t.Fatalf("search after publish = %d %s, upstream hits %d; want a fresh fetch", status, body, hits.Load())
	}
}

func TestSearchFloodCannotEvictOtherQueryEntries(t *testing.T) {
	store := NewMemoryStore(64 << 10)
	ctx := context.Background()
	now := time.Now()
	entry := Entry{Body: bytes.Repeat([]byte("x"), 1000), StoredAt: now, ExpiresAt: now.Add(time.Minute)}
	kept := []string{"/_image/?href=a.jpg&w=640", "/api/public/v1/entries?lang=en"}
	for _, key := range kept {
		if err := store.Set(ctx, key, entry); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 200 {
		if err := store.Set(ctx, fmt.Sprintf("/api/public/v1/search?lang=en&limit=20&q=w%d", i), entry); err != nil {
			t.Fatal(err)
		}
	}
	for _, key := range kept {
		if _, ok, _ := store.Get(ctx, key); !ok {
			t.Fatalf("%s evicted by a flood of searches", key)
		}
	}
	if store.searches.used > store.searches.max {
		t.Fatalf("search lane uses %d bytes, over its %d budget", store.searches.used, store.searches.max)
	}
	if _, ok, _ := store.Get(ctx, "/api/public/v1/search?lang=en&limit=20&q=w199"); !ok {
		t.Fatal("newest search missing")
	}
}

func TestPublicAPISearchMissesHaveTheirOwnBudget(t *testing.T) {
	var hits atomic.Int64
	var sawCredentials atomic.Bool
	app, _ := newPublicAPITestDoor(t, publicAPIUpstream(&hits, &sawCredentials), nil)

	cached := "/api/public/v1/search?q=cached&lang=en"
	if status, _, body := request(t, app, http.MethodGet, cached, nil); status != http.StatusOK {
		t.Fatalf("first search = %d %s", status, body)
	}
	for i := 1; i < publicAPISearchRate; i++ {
		path := fmt.Sprintf("/api/public/v1/search?q=word%d&lang=en", i)
		if status, _, body := request(t, app, http.MethodGet, path, nil); status != http.StatusOK {
			t.Fatalf("search miss %d = %d %s, want 200 within the budget", i, status, body)
		}
	}

	status, header, body := request(t, app, http.MethodGet, "/api/public/v1/search?q=one+more&lang=en", nil)
	if status != http.StatusTooManyRequests || !strings.Contains(string(body), `"code":"rate_limited"`) {
		t.Fatalf("search miss over budget = %d %s, want 429 rate_limited", status, body)
	}
	if header.Get("RateLimit-Limit") != fmt.Sprint(publicAPISearchRate) || header.Get("Retry-After") == "" {
		t.Fatalf("429 headers = %v, want the search budget and a Retry-After", header)
	}
	if hits.Load() != publicAPISearchRate {
		t.Fatalf("upstream hits = %d, want %d", hits.Load(), publicAPISearchRate)
	}

	if status, _, body := request(t, app, http.MethodGet, cached, nil); status != http.StatusOK || !strings.Contains(string(body), `"upstream":1`) {
		t.Fatalf("cached search over budget = %d %s, want the cached response", status, body)
	}
	if status, _, body := request(t, app, http.MethodGet, "/api/public/v1/entries?lang=en", nil); status != http.StatusOK {
		t.Fatalf("entries after search budget = %d %s, want the general budget untouched", status, body)
	}
}

func TestPublicAPISearchErrorsAreNotStoredDownstream(t *testing.T) {
	upstream := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/problem+json")
		w.Header().Set("Cache-Control", "public, max-age=60")
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = w.Write([]byte(`{"status":422}`))
	})
	app, _ := newPublicAPITestDoor(t, upstream, nil)
	status, header, _ := request(t, app, http.MethodGet, "/api/public/v1/search?q=a&lang=en", nil)
	if status != http.StatusUnprocessableEntity || header.Get("Cache-Control") != publicAPISearchCacheControl {
		t.Fatalf("origin error = %d, Cache-Control %q", status, header.Get("Cache-Control"))
	}

	down, _ := newPublicAPITestDoor(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		panic(http.ErrAbortHandler)
	}), nil)
	status, header, _ = request(t, down, http.MethodGet, "/api/public/v1/search?q=a&lang=en", nil)
	if status != http.StatusBadGateway || header.Get("Cache-Control") != publicAPISearchCacheControl {
		t.Fatalf("origin down = %d, Cache-Control %q", status, header.Get("Cache-Control"))
	}
}
