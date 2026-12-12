package httpapi

import (
	"context"
	"strconv"
	"strings"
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

func registerHealthRoutes(adm fiber.Router, d Deps) {
	isStatic := func(ctx context.Context) (bool, error) {
		mode, err := d.Settings.RenderMode(ctx)
		return mode == settings.RenderStatic, err
	}
	checker := health.Checker{Pool: d.Pool, CachePing: d.CachePing, Static: isStatic}

	adm.Get("/health", auth.Require(auth.CapEntriesRead), func(c fiber.Ctx) error {
		c.Set(fiber.HeaderCacheControl, "no-store")
		return sendData(c, fiber.StatusOK, fiber.Map{"checks": checker.Run(c.Context())})
	})
	adm.Get("/sitemap", auth.Require(auth.CapEntriesRead), func(c fiber.Ctx) error {
		ctx := c.Context()
		entries, err := d.Store.SitemapEntryPages(ctx)
		if err != nil {
			return err
		}
		archives, err := d.Terms.SitemapArchivePages(ctx)
		if err != nil {
			return err
		}
		out := sitemapStatus{URL: strings.TrimRight(d.SiteURL, "/") + "/sitemap-index.xml", PageCount: entries + archives}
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
