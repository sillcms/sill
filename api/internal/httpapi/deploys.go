package httpapi

import (
	"errors"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
	"gocms/api/internal/deploy"
)

func registerDeployRoutes(adm fiber.Router, d Deps) {
	adm.Get("/deploys", auth.Require(auth.CapDeploysManage), func(c fiber.Ctx) error {
		list, err := deploy.Recent(c.Context(), d.Pool)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, list)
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
