package httpapi

import (
	"errors"
	"strconv"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
	"gocms/api/internal/deploy"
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
	adm.Post("/deploys", auth.Require(auth.CapDeploysManage), idempotentCreate(d), func(c fiber.Ctx) error {
		if err := d.Deploys.Trigger(c.Context()); err != nil {
			if errors.Is(err, deploy.ErrHookNotConfigured) {
				return fiber.NewError(fiber.StatusConflict, err.Error())
			}
			return err
		}
		return c.SendStatus(fiber.StatusAccepted)
	})
}
