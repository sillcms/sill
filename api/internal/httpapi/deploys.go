package httpapi

import (
	"errors"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/auth"
	"gocms/api/internal/deploy"
	"gocms/api/internal/logging"
)

func registerDeployHookRoutes(adm fiber.Router, d Deps) {
	adm.Get("/deploy-hooks", auth.Require(auth.CapDeploysManage), func(c fiber.Ctx) error {
		list, err := d.DeployHooks.List(c.Context())
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, list)
	})
	adm.Patch("/deploy-hooks/:name", auth.Require(auth.CapDeploysManage), func(c fiber.Ctx) error {
		in, err := bindBody[deploy.HookInput](c)
		if err != nil {
			return err
		}
		hook, err := d.DeployHooks.Update(c.Context(), c.Params("name"), in)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, hook)
	})
	adm.Post("/deploy-hooks/:name/run", auth.Require(auth.CapDeploysManage), func(c fiber.Ctx) error {
		u, _ := auth.UserFromContext(c)
		if err := d.DeployHooks.Run(c.Context(), c.Params("name"), &u.ID); err != nil {
			return err
		}
		return c.SendStatus(fiber.StatusAccepted)
	})
}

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
		u, _ := auth.UserFromContext(c)
		err := pgx.BeginFunc(c.Context(), d.Pool, func(tx pgx.Tx) error {
			return d.Deploys.TriggerTx(c.Context(), tx, deploy.Change{
				Kind:    deploy.KindRepublish,
				ActorID: &u.ID,
				Summary: "Republished the site",
			})
		})
		if err != nil {
			return err
		}
		logging.FromContext(c.Context()).InfoContext(c.Context(), "deploy started", "event", "deploy.triggered", "actor_id", u.ID)
		return c.SendStatus(fiber.StatusAccepted)
	})
}
