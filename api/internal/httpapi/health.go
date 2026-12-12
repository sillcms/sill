package httpapi

import (
	"context"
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

// sitemapCounter caches the sitemap page count. The mutex is held while
// counting, so concurrent requests wait for one scan instead of each running
// their own.
type sitemapCounter struct {
	mu    sync.Mutex
	n     int64
	until time.Time
	d     Deps
}

func (c *sitemapCounter) count(ctx context.Context) (int64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if time.Now().Before(c.until) {
		return c.n, nil
	}
	s, err := c.d.Settings.Get(ctx)
	if err != nil {
		return 0, err
	}
	t := s.SEOTemplates
	entries, err := c.d.Store.SitemapEntryPages(ctx, t.Post.Noindex, t.Page.Noindex)
	if err != nil {
		return 0, err
	}
	archives, err := c.d.Terms.SitemapArchivePages(ctx, t.Category.Noindex, t.Tag.Noindex)
	if err != nil {
		return 0, err
	}
	c.n, c.until = entries+archives, time.Now().Add(sitemapCountTTL)
	return c.n, nil
}

func registerHealthRoutes(adm fiber.Router, d Deps) {
	isStatic := func(ctx context.Context) (bool, error) {
		mode, err := d.Settings.RenderMode(ctx)
		return mode == settings.RenderStatic, err
	}
	checker := health.Checker{Pool: d.Pool, CachePing: d.CachePing, CacheOff: d.CacheOff, Static: isStatic}
	pages := &sitemapCounter{d: d}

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
