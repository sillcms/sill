package httpapi

import (
	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
	"gocms/api/internal/seocheck"
)

// registerSeoCheckRoutes serves the site check. It lists published entries
// only, which every caller with the entries read capability can already see
// on the public site.
func registerSeoCheckRoutes(adm fiber.Router, d Deps) {
	store := seocheck.NewStore(d.Pool, d.SiteSettings)
	adm.Get("/seo-check", auth.Require(auth.CapEntriesRead), func(c fiber.Ctx) error {
		limit, offset, err := listPage(c)
		if err != nil {
			return err
		}
		report, err := store.Check(c.Context(), seocheck.Filter{
			Flag: c.Query("flag"), Lang: c.Query("lang"), Type: c.Query("type"), Limit: limit, Offset: offset,
		})
		if err != nil {
			return err
		}
		return c.JSON(report)
	})
}
