package sitecache

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"testing"
	"time"

	"gocms/api/internal/redirects"
)

type fakeRedirectTable struct {
	mu    sync.Mutex
	items []redirects.Redirect
	err   error
}

func (f *fakeRedirectTable) List(context.Context) ([]redirects.Redirect, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	return append([]redirects.Redirect(nil), f.items...), nil
}

func (f *fakeRedirectTable) set(items ...redirects.Redirect) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.items = append([]redirects.Redirect(nil), items...)
}

func TestRedirectCacheLoadsAndReloadsSnapshot(t *testing.T) {
	table := &fakeRedirectTable{}
	cache, err := NewRedirectCache(context.Background(), table)
	if err != nil {
		t.Fatalf("NewRedirectCache: %v", err)
	}
	if _, err := cache.GetBySourcePath(context.Background(), "/old/"); !errors.Is(err, redirects.ErrNotFound) {
		t.Fatalf("empty cache lookup error = %v, want ErrNotFound", err)
	}

	table.set(redirects.Redirect{SourcePath: "/old/", Target: "/new/", Status: 301})
	if err := cache.Reload(context.Background()); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	got, err := cache.GetBySourcePath(context.Background(), "/old/")
	if err != nil || got.Target != "/new/" || got.Status != 301 {
		t.Fatalf("cached redirect = %+v, %v", got, err)
	}

	table.mu.Lock()
	table.err = errors.New("database down")
	table.mu.Unlock()
	if err := cache.Reload(context.Background()); err == nil {
		t.Fatal("Reload succeeded despite source error")
	}
	got, err = cache.GetBySourcePath(context.Background(), "/old/")
	if err != nil || got.Target != "/new/" {
		t.Fatalf("reload failure lost last good snapshot: %+v, %v", got, err)
	}
}

func TestRedirectCachePatternMatching(t *testing.T) {
	table := &fakeRedirectTable{items: []redirects.Redirect{
		{SourcePath: "/old/exact/", Target: "/exact-wins/", Status: 301},
		{SourcePath: "/old/*", Target: "/new/:splat", Status: 301},
		{SourcePath: "/old/deep/*", Target: "/deep/:splat", Status: 302},
		{SourcePath: "/other/*", Target: "/fixed/", Status: 307},
	}}
	cache, err := NewRedirectCache(context.Background(), table)
	if err != nil {
		t.Fatalf("NewRedirectCache: %v", err)
	}
	tests := []struct {
		path   string
		target string
		status int
		found  bool
	}{
		{path: "/old/exact/", target: "/exact-wins/", status: 301, found: true},
		{path: "/old/foo/", target: "/new/foo/", status: 301, found: true},
		{path: "/old/deep/foo/", target: "/deep/foo/", status: 302, found: true},
		{path: "/other/foo/", target: "/fixed/", status: 307, found: true},
		{path: "/elsewhere/"},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			got, err := cache.GetBySourcePath(context.Background(), tt.path)
			if !tt.found {
				if !errors.Is(err, redirects.ErrNotFound) {
					t.Fatalf("lookup error = %v, want ErrNotFound", err)
				}
				return
			}
			if err != nil || got.Target != tt.target || got.Status != tt.status {
				t.Fatalf("lookup = %+v, %v; want target %q status %d", got, err, tt.target, tt.status)
			}
		})
	}
}

func TestRedirectCacheRefusesUnsafeSplatTarget(t *testing.T) {
	table := &fakeRedirectTable{items: []redirects.Redirect{
		{SourcePath: "/old/*", Target: "/new/:splat", Status: 301},
	}}
	cache, err := NewRedirectCache(context.Background(), table)
	if err != nil {
		t.Fatalf("NewRedirectCache: %v", err)
	}
	if _, err := cache.GetBySourcePath(context.Background(), "/old/bad path"); !errors.Is(err, redirects.ErrNotFound) {
		t.Fatalf("unsafe expanded target error = %v, want ErrNotFound", err)
	}
}

func TestRedirectCacheRefusesSelfRedirect(t *testing.T) {
	tests := []struct {
		name     string
		redirect redirects.Redirect
		path     string
	}{
		{"exact", redirects.Redirect{SourcePath: "/old/", Target: "/old/", Status: 301}, "/old/"},
		{"exact with query", redirects.Redirect{SourcePath: "/old/", Target: "/old/?x=1", Status: 301}, "/old/"},
		{"pattern fixed target", redirects.Redirect{SourcePath: "/blog/*", Target: "/blog/x", Status: 301}, "/blog/x"},
		{"pattern splat target", redirects.Redirect{SourcePath: "/blog/*", Target: "/blog/:splat", Status: 301}, "/blog/x"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			table := &fakeRedirectTable{items: []redirects.Redirect{tt.redirect}}
			cache, err := NewRedirectCache(context.Background(), table)
			if err != nil {
				t.Fatalf("NewRedirectCache: %v", err)
			}
			if _, err := cache.GetBySourcePath(context.Background(), tt.path); !errors.Is(err, redirects.ErrNotFound) {
				t.Fatalf("self redirect lookup error = %v, want ErrNotFound", err)
			}
		})
	}
}

func TestRedirectCacheSafetyNetReloads(t *testing.T) {
	table := &fakeRedirectTable{}
	cache, err := NewRedirectCache(context.Background(), table)
	if err != nil {
		t.Fatalf("NewRedirectCache: %v", err)
	}
	cache.ReloadInterval = 5 * time.Millisecond
	table.set(redirects.Redirect{SourcePath: "/later/", Target: "/now/", Status: 302})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go cache.Run(ctx, nil)
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if got, err := cache.GetBySourcePath(context.Background(), "/later/"); err == nil && got.Target == "/now/" {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("safety-net reload did not pick up the new redirect")
}

func BenchmarkRedirectCacheLookup(b *testing.B) {
	items := make([]redirects.Redirect, 0, 200)
	for i := 0; i < 200; i++ {
		items = append(items, redirects.Redirect{SourcePath: "/old-" + strconv.Itoa(i) + "/", Target: "/new/", Status: 301})
	}
	items[0] = redirects.Redirect{SourcePath: "/old/", Target: "/new/", Status: 301}
	table := &fakeRedirectTable{items: items}
	cache, err := NewRedirectCache(context.Background(), table)
	if err != nil {
		b.Fatalf("NewRedirectCache: %v", err)
	}
	b.ReportAllocs()
	for b.Loop() {
		redirect, err := cache.GetBySourcePath(context.Background(), "/old/")
		if err != nil {
			b.Fatal(err)
		}
		if redirect.Target != "/new/" {
			b.Fatalf("target = %q", redirect.Target)
		}
	}
}
