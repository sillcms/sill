package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/deploy"
	"gocms/api/internal/health"
	"gocms/api/internal/settings"
)

type sitemapStatus struct {
	URL         string     `json:"url"`
	PageCount   int64      `json:"page_count"`
	LastBuiltAt *time.Time `json:"last_built_at"`
}

// sitemapCountTTL is how long the admin sitemap status reuses a page count.
// Counting scans every published entry and term, so admin requests share one
// count a minute instead of scanning on each request.
const sitemapCountTTL = time.Minute

// sitemapCountTimeout bounds one count's database work.
const sitemapCountTimeout = 10 * time.Second

var errSitemapCountPanicked = errors.New("sitemap count panicked")

// sitemapCounter caches the sitemap page count and runs at most one count at
// a time. The mutex guards only the cached value and the count in flight; the
// count itself runs without it, under its own deadline, so a slow scan never
// blocks a caller past that caller's own context.
type sitemapCounter struct {
	mu      sync.Mutex
	n       int64
	until   time.Time
	call    *sitemapCount
	scan    func(context.Context) (int64, error)
	timeout time.Duration
}

type sitemapCount struct {
	done chan struct{}
	n    int64
	err  error
}

func newSitemapCounter(d Deps) *sitemapCounter {
	return &sitemapCounter{timeout: sitemapCountTimeout, scan: func(ctx context.Context) (int64, error) {
		s, err := d.Settings.Get(ctx)
		if err != nil {
			return 0, err
		}
		t := s.SEOTemplates
		entries, err := d.Store.SitemapEntryPages(ctx, t.Post.Noindex, t.Page.Noindex)
		if err != nil {
			return 0, err
		}
		archives, err := d.Terms.SitemapArchivePages(ctx, t.Category.Noindex, t.Tag.Noindex)
		if err != nil {
			return 0, err
		}
		return entries + archives, nil
	}}
}

// count returns the cached count, or joins the count in flight, starting one
// if none is running. It returns ctx's error if ctx ends first; the count
// keeps running for the callers still waiting and fills the cache.
func (c *sitemapCounter) count(ctx context.Context) (int64, error) {
	c.mu.Lock()
	if time.Now().Before(c.until) {
		n := c.n
		c.mu.Unlock()
		return n, nil
	}
	call := c.call
	if call == nil {
		call = &sitemapCount{done: make(chan struct{})}
		c.call = call
		go c.run(context.WithoutCancel(ctx), call)
	}
	c.mu.Unlock()
	select {
	case <-call.done:
		return call.n, call.err
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

func (c *sitemapCounter) run(ctx context.Context, call *sitemapCount) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	// Deferred so a panicking scan still releases its waiters and the next
	// request can start a new count.
	defer func() {
		if r := recover(); r != nil {
			slog.ErrorContext(ctx, "sitemap count panicked", "panic", r)
		}
		c.mu.Lock()
		c.call = nil
		if call.err == nil {
			c.n, c.until = call.n, time.Now().Add(sitemapCountTTL)
		}
		c.mu.Unlock()
		close(call.done)
	}()
	call.err = errSitemapCountPanicked
	call.n, call.err = c.scan(ctx)
}

func registerHealthRoutes(adm fiber.Router, d Deps) {
	isStatic := func(ctx context.Context) (bool, error) {
		mode, err := d.Settings.RenderMode(ctx)
		return mode == settings.RenderStatic, err
	}
	checker := health.Checker{Pool: d.Pool, CachePing: d.CachePing, CacheOff: d.CacheOff, Static: isStatic}
	pages := newSitemapCounter(d)

	adm.Get("/health", auth.Require(auth.CapEntriesRead), func(c fiber.Ctx) error {
		c.Set(fiber.HeaderCacheControl, "no-store")
		return sendData(c, fiber.StatusOK, fiber.Map{"checks": checker.Run(c.Context())})
	})
	adm.Get("/sitemap", auth.Require(auth.CapEntriesRead), func(c fiber.Ctx) error {
		ctx := c.Context()
		count, err := pages.count(ctx)
		if err != nil {
			return err
		}
		out := sitemapStatus{URL: strings.TrimRight(d.SiteURL, "/") + "/sitemap-index.xml", PageCount: count}
		static, err := isStatic(ctx)
		if err != nil {
			return err
		}
		if static {
			if out.LastBuiltAt, err = deploy.LastSucceeded(ctx, d.Pool); err != nil {
				return err
			}
		}
		return sendData(c, fiber.StatusOK, out)
	})
	adm.Get("/metrics/summary", auth.Require(auth.CapEntriesRead), func(c fiber.Ctx) error {
		days := 7
		if raw := c.Query("days"); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil {
				return content.ValidationError{Msg: "days must be 1 to 90", Field: "days"}
			}
			days = n
		}
		summary, err := d.Store.PublishedPosts(c.Context(), days)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, summary)
	})
}
