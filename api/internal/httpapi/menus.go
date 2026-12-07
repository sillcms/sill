package httpapi

import (
	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
	"gocms/api/internal/menus"
)

func registerMenuRoutes(pub, adm fiber.Router, d Deps) {
	pub.Get("/menus/:location/:lang", func(c fiber.Ctx) error {
		menu, err := d.Menus.Public(c.Context(), c.Params("location"), c.Params("lang"))
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"data": menu})
	})

	adm.Get("/menus", auth.Require(auth.CapMenusManage), func(c fiber.Ctx) error {
		list, err := d.Menus.List(c.Context())
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"data": list})
	})
	adm.Get("/menus/:id", auth.Require(auth.CapMenusManage), func(c fiber.Ctx) error {
		id, err := idParam(c)
		if err != nil {
			return err
		}
		menu, err := d.Menus.Get(c.Context(), id)
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"data": menu})
	})
	adm.Put("/menus/:location/:lang", auth.Require(auth.CapMenusManage), func(c fiber.Ctx) error {
		var in menus.Input
		if err := c.Bind().Body(&in); err != nil {
			return fiber.NewError(fiber.StatusBadRequest, "invalid JSON body")
		}
		menu, err := d.Menus.Put(c.Context(), c.Params("location"), c.Params("lang"), in)
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"data": menu})
	})
	adm.Delete("/menus/:id", auth.Require(auth.CapMenusManage), func(c fiber.Ctx) error {
		id, err := idParam(c)
		if err != nil {
			return err
		}
		if err := d.Menus.Delete(c.Context(), id); err != nil {
			return err
		}
		return c.SendStatus(fiber.StatusNoContent)
	})
}
