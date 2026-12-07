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
		return c.JSON(fiber.Map{"data": list})
	})
	pub.Post("/not-found", func(c fiber.Ctx) error {
		var body struct {
			Path string `json:"path"`
		}
		if err := c.Bind().Body(&body); err != nil {
			return fiber.NewError(fiber.StatusBadRequest, "invalid JSON body")
		}
		nf, err := d.Redirects.RecordNotFound(c.Context(), body.Path)
		if err != nil {
			return err
		}
		return c.Status(fiber.StatusCreated).JSON(fiber.Map{"data": nf})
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
		return c.JSON(fiber.Map{"data": list})
	})
	adm.Post("/redirects", auth.Require(auth.CapRedirectsManage), func(c fiber.Ctx) error {
		var in redirects.Input
		if err := c.Bind().Body(&in); err != nil {
			return fiber.NewError(fiber.StatusBadRequest, "invalid JSON body")
		}
		r, err := d.Redirects.Create(c.Context(), in)
		if err != nil {
			return err
		}
		return c.Status(fiber.StatusCreated).JSON(fiber.Map{"data": r})
	})
	adm.Put("/redirects/:id", auth.Require(auth.CapRedirectsManage), func(c fiber.Ctx) error {
		id, err := idParam(c)
		if err != nil {
			return err
		}
		var in redirects.Input
		if err := c.Bind().Body(&in); err != nil {
			return fiber.NewError(fiber.StatusBadRequest, "invalid JSON body")
		}
		r, err := d.Redirects.Update(c.Context(), id, in)
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"data": r})
	})
	adm.Delete("/redirects/:id", auth.Require(auth.CapRedirectsManage), func(c fiber.Ctx) error {
		id, err := idParam(c)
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
		return c.JSON(fiber.Map{"data": list})
	})
}
