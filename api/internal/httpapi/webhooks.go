package httpapi

import (
	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
	"gocms/api/internal/webhooks"
)

func registerWebhookRoutes(adm fiber.Router, d Deps) {
	adm.Get("/webhooks", auth.Require(auth.CapWebhooksManage), func(c fiber.Ctx) error {
		limit, offset, err := listPage(c)
		if err != nil {
			return err
		}
		list, err := d.Webhooks.List(c.Context(), limit, offset)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, list)
	})
	adm.Post("/webhooks", auth.Require(auth.CapWebhooksManage), idempotentCreate(d), func(c fiber.Ctx) error {
		in, err := bindBody[webhooks.Input](c)
		if err != nil {
			return err
		}
		e, err := d.Webhooks.Create(c.Context(), in)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusCreated, e)
	})
	adm.Delete("/webhooks/:id", auth.Require(auth.CapWebhooksManage), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		if err := d.Webhooks.Delete(c.Context(), id); err != nil {
			return err
		}
		return c.SendStatus(fiber.StatusNoContent)
	})
}
