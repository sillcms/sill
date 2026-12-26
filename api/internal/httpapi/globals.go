package httpapi

import (
	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
	"gocms/api/internal/globals"
)

// registerGlobalRoutes serves the Globals screen and the block picker. Any
// editor may read the public fields to insert one in a text block; only
// settings:manage may see hidden fields or change any of them.
func registerGlobalRoutes(adm fiber.Router, d Deps) {
	read := auth.RequireAny(auth.CapSettingsManage, auth.CapEntriesEditOwn, auth.CapEntriesEditAny)
	manage := auth.Require(auth.CapSettingsManage)
	adm.Get("/globals", read, func(c fiber.Ctx) error {
		limit, offset, err := listPage(c)
		if err != nil {
			return err
		}
		list, err := d.Globals.List(c.Context(), c.Query("after"), limit, offset, seesHiddenGlobals(c))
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
		if !g.Public && !seesHiddenGlobals(c) {
			return fiber.NewError(fiber.StatusNotFound, "not found")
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
		noteAudit(c, auditNote{ObjectID: g.ID.String(), ObjectName: g.Label})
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
		noteAudit(c, auditNote{ObjectID: g.ID.String(), ObjectName: g.Label})
		return sendData(c, fiber.StatusOK, g)
	})
	adm.Delete("/globals/:id", manage, func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		g, err := d.Globals.Delete(c.Context(), id)
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: g.ID.String(), ObjectName: g.Label})
		return c.SendStatus(fiber.StatusNoContent)
	})
}

// seesHiddenGlobals reports whether the caller may read globals that are not
// public. An editor without settings:manage gets the same fields the public
// site shows, so a hidden value never reaches the picker.
func seesHiddenGlobals(c fiber.Ctx) bool {
	u, ok := auth.UserFromContext(c)
	return ok && u.Has(auth.CapSettingsManage)
}
