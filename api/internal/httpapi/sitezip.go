package httpapi

import (
	"errors"
	"time"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
	"gocms/api/internal/deploy"
)

func registerSiteZipRoutes(adm fiber.Router, d Deps) {
	guard := auth.RequireAny(auth.CapDeploysRun, auth.CapDeploysManage)
	adm.Get("/site-zip", guard, func(c fiber.Ctx) error {
		if d.SiteZips == nil {
			return fiber.NewError(fiber.StatusServiceUnavailable, "site files are not configured")
		}
		st, err := d.SiteZips.Status(c.Context())
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		st.FailedPage = failedPageFor(u, st.FailedPage)
		return sendData(c, fiber.StatusOK, st)
	})

	perEditor := auth.NewRateLimiter(10, time.Minute)
	adm.Post("/site-zip", guard, func(c fiber.Ctx) error {
		u, _ := auth.UserFromContext(c)
		if !u.Has(auth.CapDeploysManage) {
			if ok, retryAfter := perEditor.Allow(u.ID.String()); !ok {
				return tooManyRequests(c, 10, retryAfter, "too many deploys; try again in a minute")
			}
		}
		return c.Next()
	}, idempotentCreate(d), func(c fiber.Ctx) error {
		if d.SiteZips == nil {
			return fiber.NewError(fiber.StatusServiceUnavailable, "site files are not configured")
		}
		st, err := d.SiteZips.Create(c.Context())
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: "site.zip"})
		return sendData(c, fiber.StatusAccepted, st)
	})

	adm.Get("/site-zip/download", guard, func(c fiber.Ctx) error {
		if d.SiteZips == nil {
			return fiber.NewError(fiber.StatusServiceUnavailable, "site files are not configured")
		}
		st, file, err := d.SiteZips.Open(c.Context())
		if errors.Is(err, deploy.ErrSiteZipNotReady) {
			return fiber.NewError(fiber.StatusConflict, "site files are not ready to download")
		}
		if err != nil {
			return err
		}
		c.Set(fiber.HeaderContentType, "application/zip")
		c.Set(fiber.HeaderContentDisposition, `attachment; filename="site.zip"`)
		c.Set(fiber.HeaderCacheControl, "no-store")
		c.Set("X-Content-Type-Options", "nosniff")
		return c.SendStream(file, int(st.SizeBytes))
	})
}
