package httpapi

import (
	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
	"gocms/api/internal/menus"
)

func registerMenuRoutes(adm fiber.Router, d Deps) {
	adm.Get("/menus", auth.Require(auth.CapMenusManage), func(c fiber.Ctx) error {
		list, err := d.Menus.List(c.Context())
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, list)
	})
	adm.Get("/menus/:id", auth.Require(auth.CapMenusManage), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		menu, err := d.Menus.Get(c.Context(), id)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, menu)
	})
	adm.Put("/menus/:location/:lang", auth.Require(auth.CapMenusManage), func(c fiber.Ctx) error {
		in, err := bindBody[menus.Input](c)
		if err != nil {
			return err
		}
		menu, err := d.Menus.Put(c.Context(), c.Params("location"), c.Params("lang"), in)
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: menu.ID.String(), ObjectName: menu.Name})
		return sendData(c, fiber.StatusOK, menu)
	})
	adm.Post("/menus/:location/:lang", auth.Require(auth.CapMenusManage), func(c fiber.Ctx) error {
		in, err := bindBody[menus.Input](c)
		if err != nil {
			return err
		}
		menu, err := d.Menus.Create(c.Context(), c.Params("location"), c.Params("lang"), in)
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: menu.ID.String(), ObjectName: menu.Name})
		return sendData(c, fiber.StatusCreated, menu)
	})
	adm.Post("/menus/:location/:lang/copy-from/:source_lang", auth.Require(auth.CapMenusManage), func(c fiber.Ctx) error {
		menu, err := d.Menus.CopyFrom(c.Context(), c.Params("location"), c.Params("lang"), c.Params("source_lang"))
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: menu.ID.String(), ObjectName: menu.Name})
		return sendData(c, fiber.StatusCreated, menu)
	})
	adm.Delete("/menus/:id", auth.Require(auth.CapMenusManage), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		menu, err := d.Menus.Delete(c.Context(), id)
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: menu.ID.String(), ObjectName: menu.Name})
		return c.SendStatus(fiber.StatusNoContent)
	})
}
