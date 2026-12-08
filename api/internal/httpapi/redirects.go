package httpapi

import (
	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
	"gocms/api/internal/redirects"
)

func registerRedirectRoutes(pub, adm fiber.Router, d Deps) {
	pub.Get("/redirects", func(c fiber.Ctx) error {
		list, err := d.Redirects.List(c.Context())
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, list)
	})
	pub.Post("/not-found", func(c fiber.Ctx) error {
		type notFoundInput struct {
			Path string `json:"path"`
		}
		body, err := bindBody[notFoundInput](c)
		if err != nil {
			return err
		}
		nf, err := d.Redirects.RecordNotFound(c.Context(), body.Path)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusCreated, nf)
	})

	adm.Get("/redirects", auth.Require(auth.CapRedirectsManage), func(c fiber.Ctx) error {
		limit, offset, err := listPage(c)
		if err != nil {
			return err
		}
		list, err := d.Redirects.ListPage(c.Context(), limit, offset)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, list)
	})
	adm.Get("/redirects/suggestions", auth.Require(auth.CapRedirectsManage), func(c fiber.Ctx) error {
		limit, err := listLimit(c)
		if err != nil {
			return err
		}
		list, err := d.Redirects.Suggestions(c.Context(), limit)
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"data": list})
	})
	adm.Post("/redirects", auth.Require(auth.CapRedirectsManage), idempotentCreate(d), func(c fiber.Ctx) error {
		in, err := bindBody[redirects.Input](c)
		if err != nil {
			return err
		}
		r, err := d.Redirects.Create(c.Context(), in)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusCreated, r)
	})
	adm.Put("/redirects/:id", auth.Require(auth.CapRedirectsManage), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		in, err := bindBody[redirects.Input](c)
		if err != nil {
			return err
		}
		r, err := d.Redirects.Update(c.Context(), id, in)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, r)
	})
	adm.Delete("/redirects/:id", auth.Require(auth.CapRedirectsManage), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		if err := d.Redirects.Delete(c.Context(), id); err != nil {
			return err
		}
		return c.SendStatus(fiber.StatusNoContent)
	})
	adm.Get("/not-found", auth.Require(auth.CapRedirectsManage), func(c fiber.Ctx) error {
		list, err := d.Redirects.ListNotFound(c.Context())
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, list)
	})
}
