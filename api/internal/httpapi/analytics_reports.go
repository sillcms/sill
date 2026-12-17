package httpapi

import (
	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/analytics"
	"gocms/api/internal/auth"
)

// analyticsSite returns the connected site id, or the 409 problem when no site
// is connected or the operator set no API key.
func analyticsSite(c fiber.Ctx, d Deps) (string, error) {
	site, err := d.Analytics.Site(c.Context())
	if err != nil {
		return "", err
	}
	if site == "" || !d.AnalyticsAPIKeySet {
		return "", analytics.ErrNotConnected
	}
	return site, nil
}

// registerAnalyticsReportRoutes serves the stored visit reports. Neither route
// calls the provider: the hourly sync job fills the tables they read.
func registerAnalyticsReportRoutes(adm fiber.Router, d Deps) {
	adm.Get("/analytics/summary", auth.Require(auth.CapIntegrationsRead), func(c fiber.Ctx) error {
		site, err := analyticsSite(c, d)
		if err != nil {
			return err
		}
		summary, err := d.Analytics.Summary(c.Context(), site)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, summary)
	})
	adm.Get("/analytics/top-pages", auth.Require(auth.CapIntegrationsRead), func(c fiber.Ctx) error {
		limit, err := listLimit(c)
		if err != nil {
			return err
		}
		site, err := analyticsSite(c, d)
		if err != nil {
			return err
		}
		pages, err := d.Analytics.TopPages(c.Context(), site, limit)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, pages)
	})
}
