package httpapi

import (
	"errors"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
	"gocms/api/internal/deploy"
	"gocms/api/internal/logging"
	"gocms/api/internal/settings"
)

func registerDeployRoutes(adm fiber.Router, d Deps) {
	adm.Get("/deploys", auth.Require(auth.CapDeploysManage), func(c fiber.Ctx) error {
		limit, offset, err := listPage(c)
		if err != nil {
			return err
		}
		list, err := deploy.ListRuns(c.Context(), d.Pool, limit, offset)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, list)
	})
	// Registered before /deploys/:id, which would otherwise match "live".
	adm.Get("/deploys/live", auth.Require(auth.CapDeploysManage), func(c fiber.Ctx) error {
		state, err := deploy.Live(c.Context(), d.Pool)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, state)
	})
	adm.Get("/deploys/:id", auth.Require(auth.CapDeploysManage), func(c fiber.Ctx) error {
		id, err := strconv.ParseInt(c.Params("id"), 10, 64)
		if err != nil {
			return fiber.NewError(fiber.StatusNotFound, "not found")
		}
		run, err := deploy.GetRun(c.Context(), d.Pool, id)
		if errors.Is(err, deploy.ErrRunNotFound) {
			return fiber.NewError(fiber.StatusNotFound, "not found")
		}
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, run)
	})
	adm.Post("/deploys/:id/retry", auth.Require(auth.CapDeploysManage), idempotentCreate(d), func(c fiber.Ctx) error {
		id, err := strconv.ParseInt(c.Params("id"), 10, 64)
		if err != nil {
			return fiber.NewError(fiber.StatusNotFound, "not found")
		}
		run, err := deploy.GetRun(c.Context(), d.Pool, id)
		if errors.Is(err, deploy.ErrRunNotFound) {
			return fiber.NewError(fiber.StatusNotFound, "not found")
		}
		if err != nil {
			return err
		}
		if run.Status == "running" {
			return fiber.NewError(fiber.StatusConflict, "deploy run is still running")
		}
		u, _ := auth.UserFromContext(c)
		switch run.Kind {
		case deploy.KindPublish, deploy.KindRepublish:
			err = d.Deploys.Retry(c.Context(), run.ID, run.Kind)
		case deploy.KindCacheClear:
			if !u.Has(auth.CapSettingsManage) {
				return auth.MissingCapabilityError{Capability: auth.CapSettingsManage}
			}
			_, err = d.Settings.ClearCache(c.Context(), u.ID)
			if rl, ok := errors.AsType[settings.CacheClearRateLimitError](err); ok {
				return tooManyRequests(c, 1, rl.RetryAfter, rl.Error())
			}
		default:
			return fiber.NewError(fiber.StatusConflict, "this deploy run cannot be retried")
		}
		if err != nil {
			return err
		}
		logging.FromContext(c.Context()).InfoContext(c.Context(), "deploy retried", "event", "deploy.retried", "actor_id", u.ID, "deploy_id", run.ID, "kind", run.Kind)
		return c.SendStatus(fiber.StatusAccepted)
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
