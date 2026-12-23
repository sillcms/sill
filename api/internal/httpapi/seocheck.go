package httpapi

import (
	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
	"gocms/api/internal/seocheck"
)

// seoCheckRate is the site checks one user may run a minute. Each one reads
// every published entry, about 0.2 s of database time on a site with 5,000.
const seoCheckRate = 30

// registerSeoCheckRoutes serves the site check. It lists published entries in
// active languages, the ones the site serves. A caller who may not edit any
// entry sees only their own, as in the entry list.
func registerSeoCheckRoutes(adm fiber.Router, d Deps) {
	store := seocheck.NewStore(d.Pool, d.SiteSettings, d.SiteName)
	limit := limitBy(newRateLimiter(seoCheckRate), byUser, "too many site checks; try again shortly")
	adm.Get("/seo-check", auth.Require(auth.CapEntriesRead), limit, func(c fiber.Ctx) error {
		limit, offset, err := listPage(c)
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		f := seocheck.Filter{Flag: c.Query("flag"), Lang: c.Query("lang"), Type: c.Query("type"), Limit: limit, Offset: offset}
		if !u.Has(auth.CapEntriesEditAny) {
			f.AuthorID = &u.ID
		}
		report, err := store.Check(c.Context(), f)
		if err != nil {
			return err
		}
		return c.JSON(report)
	})
}
