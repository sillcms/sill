package httpapi

import (
	"errors"
	"strconv"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/auth"
	"gocms/api/internal/deploy"
	"gocms/api/internal/settings"
)

func registerDeployRoutes(adm fiber.Router, d Deps) {
	adm.Get("/deploys", auth.Require(auth.CapDeploysManage), func(c fiber.Ctx) error {
		limit, offset, err := listPage(c)
		if err != nil {
			return err
		}
		list, err := deploy.List(c.Context(), d.Pool, limit, offset)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, list)
	})
	adm.Post("/deploys", auth.Require(auth.CapDeploysManage), idempotentCreate(d), func(c fiber.Ctx) error {
		u, _ := auth.UserFromContext(c)
		return startDeploy(c, d, deploy.Change{Kind: deploy.KindRepublish, ActorID: &u.ID, Summary: "Republished the site"})
	})
	// Registered before /deploys/:id, which would otherwise match "live".
	adm.Get("/deploys/live", auth.Require(auth.CapDeploysManage), func(c fiber.Ctx) error {
		live, err := deploy.Live(c.Context(), d.Pool)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, live)
	})
	adm.Get("/deploys/:id", auth.Require(auth.CapDeploysManage), func(c fiber.Ctx) error {
		id, err := deployIDParam(c)
		if err != nil {
			return err
		}
		run, err := deploy.Get(c.Context(), d.Pool, id)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, run)
	})
	adm.Post("/deploys/:id/retry", auth.Require(auth.CapDeploysManage), idempotentCreate(d), func(c fiber.Ctx) error {
		id, err := deployIDParam(c)
		if err != nil {
			return err
		}
		run, err := deploy.Get(c.Context(), d.Pool, id)
		if err != nil {
			return err
		}
		if run.Status == "running" {
			return deploy.ErrStillRunning
		}
		u, _ := auth.UserFromContext(c)
		if run.Kind == deploy.KindCacheClear {
			// Clearing the cache needs settings:manage, as POST /cache/clear does.
			if !u.Has(auth.CapSettingsManage) {
				return auth.MissingCapabilityError{Capability: auth.CapSettingsManage}
			}
			// The clear keeps its once-a-minute limit and its record of who cleared last.
			ctx := deploy.WithChange(c.Context(), deploy.Change{Kind: deploy.KindCacheClear, Summary: deploy.RetrySummary(run)})
			_, err := d.Settings.ClearCache(ctx, u.ID)
			if rl, ok := errors.AsType[settings.CacheClearRateLimitError](err); ok {
				return tooManyRequests(c, rl.RetryAfter, rl.Error())
			}
			if err != nil {
				return err
			}
			return c.SendStatus(fiber.StatusAccepted)
		}
		change, err := deploy.RetryChange(run, u.ID)
		if err != nil {
			return err
		}
		return startDeploy(c, d, change)
	})
}

// deployActor puts the signed-in user on the request context, so every write
// the request makes names them in the deploy history.
func deployActor(c fiber.Ctx) error {
	if u, ok := auth.UserFromContext(c); ok {
		c.SetContext(deploy.WithActor(c.Context(), u.ID))
	}
	return c.Next()
}

func startDeploy(c fiber.Ctx, d Deps, change deploy.Change) error {
	err := pgx.BeginFunc(c.Context(), d.Pool, func(tx pgx.Tx) error {
		return d.Deploys.StartTx(c.Context(), tx, change)
	})
	if err != nil {
		return err
	}
	return c.SendStatus(fiber.StatusAccepted)
}

// deployIDParam reads the :id of a deploy run, a positive integer.
func deployIDParam(c fiber.Ctx) (int64, error) {
	id, err := strconv.ParseInt(c.Params("id"), 10, 64)
	if err != nil || id <= 0 {
		return 0, fiber.NewError(fiber.StatusBadRequest, "invalid id")
	}
	return id, nil
}
