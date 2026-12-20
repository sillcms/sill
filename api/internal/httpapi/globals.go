package httpapi

import (
	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
	"gocms/api/internal/globals"
)

// registerGlobalRoutes serves the Globals screen and the block picker. Any
// editor may read the fields to insert one in a text block; only
// settings:manage may change them.
func registerGlobalRoutes(adm fiber.Router, d Deps) {
	read := auth.RequireAny(auth.CapSettingsManage, auth.CapEntriesEditOwn, auth.CapEntriesEditAny)
	manage := auth.Require(auth.CapSettingsManage)
	adm.Get("/globals", read, func(c fiber.Ctx) error {
		list, err := d.Globals.List(c.Context())
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, list)
	})
	adm.Get("/globals/:id", read, func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		g, err := d.Globals.Get(c.Context(), id)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, g)
	})
	adm.Get("/globals/:id/usage", manage, func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		g, err := d.Globals.Get(c.Context(), id)
		if err != nil {
			return err
		}
		uses, err := d.Globals.Usage(c.Context(), g.Key)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, uses)
	})
	adm.Post("/globals", manage, func(c fiber.Ctx) error {
		in, err := bindBody[globals.Input](c)
		if err != nil {
			return err
		}
		g, err := d.Globals.Create(c.Context(), in)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusCreated, g)
	})
	adm.Put("/globals/:id", manage, func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		in, err := bindBody[globals.Input](c)
		if err != nil {
			return err
		}
		g, err := d.Globals.Update(c.Context(), id, in)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, g)
	})
	adm.Delete("/globals/:id", manage, func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		if err := d.Globals.Delete(c.Context(), id); err != nil {
			return err
		}
		return c.SendStatus(fiber.StatusNoContent)
	})
}
