package sitecache

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"gocms/api/internal/redirects"
)

type fakeRedirectHits struct {
	mu   sync.Mutex
	hits []uuid.UUID
}

func (f *fakeRedirectHits) RecordHit(id uuid.UUID) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hits = append(f.hits, id)
}

func TestFrontDoorServesNamedParameterRedirectAndCountsHit(t *testing.T) {
	var renders atomic.Int64
	id := uuid.New()
	table := &fakeRedirectTable{items: []redirects.Redirect{
		{ID: id, SourcePath: "/news/:year/:slug/", Target: "/archive/:year/:slug/", Status: 301},
	}}
	redirectCache, err := NewRedirectCache(context.Background(), table)
	if err != nil {
		t.Fatalf("NewRedirectCache: %v", err)
	}
	origin := httptest.NewServer(htmlOrigin(&renders, ""))
	t.Cleanup(origin.Close)
	hits := &fakeRedirectHits{}
	app, err := NewApp(Config{
		Origin:       origin.URL,
		Cache:        NewMemoryStore(1 << 20),
		Redirects:    redirectCache,
		RedirectHits: hits,
		NotFound:     &fakeNotFound{},
		Timeout:      time.Second,
	})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}

	status, header, _ := request(t, app, http.MethodGet, "/news/2024/hello/", nil)
	if status != http.StatusMovedPermanently || header.Get("Location") != "/archive/2024/hello/" {
		t.Fatalf("redirect = %d location %q, want 301 to /archive/2024/hello/", status, header.Get("Location"))
	}
	if len(hits.hits) != 1 || hits.hits[0] != id {
		t.Fatalf("recorded hits = %v, want [%s]", hits.hits, id)
	}
	status, _, _ = request(t, app, http.MethodGet, "/news/2024/", nil)
	if status != http.StatusOK || len(hits.hits) != 1 {
		t.Fatalf("non-matching path = %d with hits %v, want the origin page and no new hit", status, hits.hits)
	}
}
