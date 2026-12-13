package sitecache

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gocms/api/internal/redirects"
)

// The origin purges the page's tag while it is still rendering, the way a
// publish that lands mid-render would: the render must not be stored as fresh.
func TestRenderThatRacedAPurgeIsNotStoredFresh(t *testing.T) {
	cache := NewMemoryStore(1 << 20)
	var renders atomic.Int64
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := renders.Add(1)
		if n == 1 {
			if err := cache.PurgeTags(context.Background(), []string{"entry:race"}); err != nil {
				t.Errorf("purge: %v", err)
			}
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("X-Cache-Tags", "entry:race")
		_, _ = fmt.Fprintf(w, "<html>render %d</html>", n)
	})
	app, _ := newTestDoor(t, origin, cache, nil)

	if status, _, body := request(t, app, http.MethodGet, "/race/", nil); status != http.StatusOK || !strings.Contains(string(body), "render 1") {
		t.Fatalf("first response = %d %q", status, body)
	}
	entry, ok, _ := cache.Get(context.Background(), "/race/")
	if !ok || !entry.Purged {
		t.Fatalf("raced render stored ok=%v purged=%v, want a purged copy", ok, entry.Purged)
	}
	if status, _, body := request(t, app, http.MethodGet, "/race/", nil); status != http.StatusOK || !strings.Contains(string(body), "render 2") {
		t.Fatalf("second response = %d %q, want a fresh render", status, body)
	}
	if status, _, body := request(t, app, http.MethodGet, "/race/", nil); status != http.StatusOK || !strings.Contains(string(body), "render 2") {
		t.Fatalf("third response = %d %q, want the cached second render", status, body)
	}
}

func TestPurgeOfAnotherTagDoesNotSpoilARender(t *testing.T) {
	store := NewMemoryStore(1 << 20)
	ctx := context.Background()
	gen, _ := store.Generation(ctx)
	if err := store.PurgeTags(ctx, []string{"entry:other"}); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := store.Set(ctx, "/mine/", Entry{Body: []byte("x"), Tags: []string{"entry:mine"}, Generation: gen, StoredAt: now, ExpiresAt: now.Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
	if entry, ok, _ := store.Get(ctx, "/mine/"); !ok || entry.Purged {
		t.Fatalf("entry ok=%v purged=%v, want fresh", ok, entry.Purged)
	}
}

func TestPurgedTagOverflowTreatsOlderRendersAsPurged(t *testing.T) {
	store := NewMemoryStore(1 << 20)
	ctx := context.Background()
	gen, _ := store.Generation(ctx)
	for i := 0; i <= maxPurgedTags; i++ {
		if err := store.PurgeTags(ctx, []string{fmt.Sprintf("entry:%d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	if len(store.purgedAt) > maxPurgedTags {
		t.Fatalf("purgedAt holds %d tags, want at most %d", len(store.purgedAt), maxPurgedTags)
	}
	now := time.Now()
	if err := store.Set(ctx, "/old/", Entry{Body: []byte("x"), Tags: []string{"entry:0"}, Generation: gen, StoredAt: now, ExpiresAt: now.Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
	if entry, _, _ := store.Get(ctx, "/old/"); !entry.Purged {
		t.Fatal("render from before the dropped purges stored fresh")
	}
}

func TestQueryEntriesCannotEvictPages(t *testing.T) {
	store := NewMemoryStore(4000)
	ctx := context.Background()
	now := time.Now()
	entry := func(size int) Entry {
		return Entry{Body: bytes.Repeat([]byte("x"), size), StoredAt: now, ExpiresAt: now.Add(time.Minute)}
	}
	if err := store.Set(ctx, "/page/", entry(1000)); err != nil {
		t.Fatal(err)
	}
	for i := range 20 {
		if err := store.Set(ctx, fmt.Sprintf("/_image/?href=a&w=%d", i+1), entry(500)); err != nil {
			t.Fatal(err)
		}
		if err := store.Set(ctx, fmt.Sprintf("/api/public/entries?page=%d", i+1), entry(500)); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok, _ := store.Get(ctx, "/page/"); !ok {
		t.Fatal("/page/ evicted by image and API query entries")
	}
	if store.queries.used > store.queries.max {
		t.Fatalf("query lane uses %d bytes, over its %d budget", store.queries.used, store.queries.max)
	}
	if _, ok, _ := store.Get(ctx, "/api/public/entries?page=20"); !ok {
		t.Fatal("newest query entry missing")
	}
}

func TestLive404FloodWritesEachPathOncePerWindow(t *testing.T) {
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	server := httptest.NewServer(origin)
	t.Cleanup(server.Close)
	var clock atomic.Int64
	start := time.Now()
	notFound := &fakeNotFound{}
	app, err := NewApp(Config{
		Origin: server.URL, Cache: NewMemoryStore(1 << 20), Redirects: fakeRedirects{},
		NotFound: notFound, Timeout: time.Second,
		Now: func() time.Time { return start.Add(time.Duration(clock.Load())) },
	})
	if err != nil {
		t.Fatal(err)
	}
	for range 20 {
		if status, _, _ := request(t, app, http.MethodGet, "/missing/", nil); status != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", status)
		}
	}
	if got := len(notFound.paths); got != 1 {
		t.Fatalf("20 hits on one path wrote %d times, want 1", got)
	}
	clock.Store(int64(notFoundWindow))
	request(t, app, http.MethodGet, "/missing/", nil)
	if got := len(notFound.paths); got != 2 {
		t.Fatalf("after the window wrote %d times, want 2", got)
	}
}

func TestNotFoundBudgetCapsDistinctPathsPerWindow(t *testing.T) {
	next := &fakeNotFound{}
	now := time.Now()
	budget := newNotFoundBudget(next, func() time.Time { return now })
	for i := range notFoundWindowPaths + 50 {
		if _, err := budget.RecordNotFound(context.Background(), redirects.NotFoundHit{Path: fmt.Sprintf("/probe-%d/", i)}); err != nil {
			t.Fatal(err)
		}
	}
	if got := len(next.paths); got != notFoundWindowPaths {
		t.Fatalf("distinct paths written = %d, want cap %d", got, notFoundWindowPaths)
	}
}

func TestMemoryStoreLanesStayWithinTheConfiguredBound(t *testing.T) {
	store := NewMemoryStore(4000)
	if total := store.pages.max + store.queries.max + store.searches.max; total > 4000 {
		t.Fatalf("pages %d + queries %d + searches %d = %d bytes, over the 4000-byte bound", store.pages.max, store.queries.max, store.searches.max, total)
	}
}
