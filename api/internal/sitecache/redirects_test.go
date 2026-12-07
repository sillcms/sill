package sitecache

import (
	"context"
	"errors"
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
