package httpapi

import (
	"errors"
	"time"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
	"gocms/api/internal/deploy"
	"gocms/api/internal/logging"
)

func registerDeployRoutes(adm fiber.Router, d Deps) {
	adm.Get("/deploys", auth.Require(auth.CapDeploysManage), func(c fiber.Ctx) error {
		list, err := deploy.Recent(c.Context(), d.Pool)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, list)
	})
	// deploys:manage includes running a deploy, so tokens scoped to it before
	// deploys:run existed keep working. Editors may publish 10 times a minute,
	// counted per API instance; administrators are not limited.
	perEditor := auth.NewRateLimiter(10, time.Minute)
	adm.Post("/deploys", auth.RequireAny(auth.CapDeploysRun, auth.CapDeploysManage), func(c fiber.Ctx) error {
		u, _ := auth.UserFromContext(c)
		if !u.Has(auth.CapDeploysManage) {
			if ok, retryAfter := perEditor.Allow(u.ID.String()); !ok {
				return tooManyRequests(c, 10, retryAfter, "too many deploys; try again in a minute")
			}
		}
		return c.Next()
	}, idempotentCreate(d), func(c fiber.Ctx) error {
		if err := d.Deploys.Trigger(c.Context()); err != nil {
			if errors.Is(err, deploy.ErrHookNotConfigured) {
				return fiber.NewError(fiber.StatusConflict, err.Error())
			}
			return err
		}
		u, _ := auth.UserFromContext(c)
		logging.FromContext(c.Context()).InfoContext(c.Context(), "deploy started", "event", "deploy.triggered", "actor_id", u.ID)
		return c.SendStatus(fiber.StatusAccepted)
	})
}
