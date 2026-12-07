package sitecache

import (
	"context"
	"sync"
	"time"

	"gocms/api/internal/redirects"
)

// RedirectTable is implemented by redirects.Store.
type RedirectTable interface {
	List(ctx context.Context) ([]redirects.Redirect, error)
}

// RedirectCache keeps the small redirect table in memory. Reload retains the
// last good snapshot when the database read fails.
type RedirectCache struct {
	source         RedirectTable
	ReloadInterval time.Duration

	mu     sync.RWMutex
	byPath map[string]redirects.Redirect
}

// NewRedirectCache loads the initial snapshot before the front door starts.
func NewRedirectCache(ctx context.Context, source RedirectTable) (*RedirectCache, error) {
	cache := &RedirectCache{source: source, ReloadInterval: time.Minute}
	if err := cache.Reload(ctx); err != nil {
		return nil, err
	}
	return cache, nil
}

func (c *RedirectCache) Reload(ctx context.Context) error {
	list, err := c.source.List(ctx)
	if err != nil {
		return err
	}
	byPath := make(map[string]redirects.Redirect, len(list))
	for _, redirect := range list {
		byPath[redirect.SourcePath] = redirect
	}
	c.mu.Lock()
	c.byPath = byPath
	c.mu.Unlock()
	return nil
}

// GetBySourcePath implements RedirectLookup without touching the database.
func (c *RedirectCache) GetBySourcePath(_ context.Context, path string) (redirects.Redirect, error) {
	c.mu.RLock()
	redirect, ok := c.byPath[path]
	c.mu.RUnlock()
	if !ok {
		return redirects.Redirect{}, redirects.ErrNotFound
	}
	return redirect, nil
}

// Run reloads as a safety net in case a PostgreSQL notification is missed.
// Reload errors leave the previous snapshot in place and are reported to report.
func (c *RedirectCache) Run(ctx context.Context, report func(error)) {
	interval := c.ReloadInterval
	if interval <= 0 {
		interval = time.Minute
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := c.Reload(ctx); err != nil && ctx.Err() == nil && report != nil {
				report(err)
			}
		}
	}
}
