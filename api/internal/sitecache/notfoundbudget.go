package sitecache

import (
	"context"
	"sync"
	"time"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/redirects"
)

// Each path is written to not_found_log at most once per window, and at most
// notFoundWindowPaths distinct paths per window, so a flood of 404s costs the
// database a bounded number of writes. Repeat hits inside a window are not
// counted; the log ranks paths, it is not an exact counter.
const (
	notFoundWindow      = time.Minute
	notFoundWindowPaths = 1000
)

type notFoundBudget struct {
	next NotFoundRecorder
	now  func() time.Time

	mu          sync.Mutex
	windowStart time.Time
	seen        map[string]struct{}
}

func newNotFoundBudget(next NotFoundRecorder, now func() time.Time) *notFoundBudget {
	return &notFoundBudget{next: next, now: now, seen: make(map[string]struct{})}
}

func (b *notFoundBudget) RecordNotFound(ctx context.Context, hit redirects.NotFoundHit) (redirects.NotFound, error) {
	if !b.allow(hit.Path) {
		return redirects.NotFound{Path: hit.Path}, nil
	}
	return b.next.RecordNotFound(ctx, hit)
}

func notFoundHit(c fiber.Ctx, path string) redirects.NotFoundHit {
	return redirects.NotFoundHit{
		Path:     path,
		Referrer: c.Get(fiber.HeaderReferer),
		Bot:      redirects.LooksLikeBot(c.Get(fiber.HeaderUserAgent)),
	}
}

func (b *notFoundBudget) allow(path string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.now()
	if now.Sub(b.windowStart) >= notFoundWindow || now.Before(b.windowStart) {
		b.windowStart = now
		clear(b.seen)
	}
	if _, ok := b.seen[path]; ok || len(b.seen) >= notFoundWindowPaths {
		return false
	}
	b.seen[path] = struct{}{}
	return true
}
