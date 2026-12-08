package sitecache

import (
	"context"
	"sort"
	"strings"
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

	mu       sync.RWMutex
	byPath   map[string]redirects.Redirect
	patterns []redirectPattern
}

type redirectPattern struct {
	prefix   string
	redirect redirects.Redirect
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
	patterns := []redirectPattern{}
	for _, redirect := range list {
		if redirects.IsPatternSource(redirect.SourcePath) {
			patterns = append(patterns, redirectPattern{
				prefix:   strings.TrimSuffix(redirect.SourcePath, "*"),
				redirect: redirect,
			})
			continue
		}
		byPath[redirect.SourcePath] = redirect
	}
	sort.SliceStable(patterns, func(i, j int) bool {
		if len(patterns[i].prefix) == len(patterns[j].prefix) {
			return patterns[i].prefix < patterns[j].prefix
		}
		return len(patterns[i].prefix) > len(patterns[j].prefix)
	})
	c.mu.Lock()
	c.byPath = byPath
	c.patterns = patterns
	c.mu.Unlock()
	return nil
}

// GetBySourcePath implements RedirectLookup without touching the database.
func (c *RedirectCache) GetBySourcePath(_ context.Context, path string) (redirects.Redirect, error) {
	c.mu.RLock()
	redirect, ok := c.byPath[path]
	if !ok {
		for _, pattern := range c.patterns {
			if strings.HasPrefix(path, pattern.prefix) {
				splat := strings.TrimPrefix(path, pattern.prefix)
				target, valid := redirects.ExpandPatternTarget(pattern.redirect.Target, splat)
				if !valid {
					break
				}
				redirect = pattern.redirect
				redirect.Target = target
				ok = true
				break
			}
		}
	}
	c.mu.RUnlock()
	if !ok {
		return redirects.Redirect{}, redirects.ErrNotFound
	}
	if sendsLocation(redirect.Status) && redirects.TargetMatchesPath(redirect.Target, path) {
		return redirects.Redirect{}, redirects.ErrNotFound
	}
	return redirect, nil
}

func sendsLocation(status int) bool {
	return status == 301 || status == 302 || status == 307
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
