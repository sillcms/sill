package httpapi

import (
	"errors"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/entryviews"
)

// registerEntryViewRoutes serves the saved views of the entries list. Reading
// needs entries:read; writing a personal view needs preferences:manage_own,
// and a shared view also settings:manage, which the handler checks because
// the same route serves both kinds.
func registerEntryViewRoutes(adm fiber.Router, d Deps) {
	views := entryviews.NewStore(d.Pool, d.ContentModel)
	actor := func(c fiber.Ctx) entryviews.Actor {
		u, _ := auth.UserFromContext(c)
		// Has narrows a role's capabilities by the token's scopes, so a scoped
		// token without settings:manage cannot touch shared views.
		a := entryviews.Actor{ID: u.ID, ManageOwn: u.Has(auth.CapPreferencesManageOwn), ManageShared: u.Has(auth.CapSettingsManage)}
		// writeRefusedDuringImpersonation refuses these writes while viewing as a user, so
		// can_save, can_share and can_edit say so too.
		if sess, ok := auth.SessionFromContext(c); ok && sess.Impersonation != nil {
			a.ManageOwn, a.ManageShared = false, false
		}
		return a
	}
	fail := func(err error) error {
		if errors.Is(err, entryviews.ErrForbidden) {
			return fiber.NewError(fiber.StatusForbidden, "forbidden")
		}
		return err
	}
	read := auth.Require(auth.CapEntriesRead)
	write := auth.Require(auth.CapPreferencesManageOwn)

	adm.Get("/entry-views", read, func(c fiber.Ctx) error {
		limit, offset, err := listPage(c)
		if err != nil {
			return err
		}
		list, err := views.List(c.Context(), actor(c), limit, offset)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, list)
	})
	adm.Post("/entry-views", read, write, func(c fiber.Ctx) error {
		in, err := bindBody[entryviews.Input](c)
		if err != nil {
			return err
		}
		a := actor(c)
		if in.Shared && !a.ManageShared {
			return auth.MissingCapabilityError{Capability: auth.CapSettingsManage}
		}
		v, err := views.Create(c.Context(), a, in)
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: v.ID.String(), ObjectName: v.Name})
		return sendData(c, fiber.StatusCreated, v)
	})
	adm.Put("/entry-views/default", read, write, func(c fiber.Ctx) error {
		in, err := bindBody[struct {
			ViewID *uuid.UUID `json:"view_id"`
		}](c)
		if err != nil {
			return err
		}
		v, err := views.SetDefault(c.Context(), actor(c), in.ViewID)
		if err != nil {
			return err
		}
		if in.ViewID != nil {
			noteAudit(c, auditNote{ObjectID: v.ID.String(), ObjectName: v.Name})
		}
		return c.SendStatus(fiber.StatusNoContent)
	})
	adm.Get("/entry-views/columns", read, func(c fiber.Ctx) error {
		cols, err := views.Columns(c.Context(), actor(c), c.Query("type", "all"))
		if err != nil {
			return err
		}
		if cols == nil {
			cols = []entryviews.Column{}
		}
		return sendData(c, fiber.StatusOK, fiber.Map{"type": c.Query("type", "all"), "columns": cols})
	})
	adm.Put("/entry-views/columns", read, write, func(c fiber.Ctx) error {
		in, err := bindBody[struct {
			Type    string              `json:"type"`
			Columns []entryviews.Column `json:"columns"`
		}](c)
		if err != nil {
			return err
		}
		if err := views.SetColumns(c.Context(), actor(c), in.Type, in.Columns); err != nil {
			return err
		}
		return c.SendStatus(fiber.StatusNoContent)
	})
	adm.Get("/entry-views/:id", read, func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		v, err := views.Get(c.Context(), actor(c), id)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, v)
	})
	adm.Put("/entry-views/:id", read, write, func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		in, err := bindBody[entryviews.Input](c)
		if err != nil {
			return err
		}
		v, err := views.Update(c.Context(), actor(c), id, in)
		if err != nil {
			return fail(err)
		}
		action := "views.rename"
		if in.Config != nil {
			action = "views.overwrite"
		}
		noteAudit(c, auditNote{Action: action, ObjectID: v.ID.String(), ObjectName: v.Name})
		return sendData(c, fiber.StatusOK, v)
	})
	adm.Delete("/entry-views/:id", read, write, func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		v, err := views.Delete(c.Context(), actor(c), id)
		if err != nil {
			return fail(err)
		}
		noteAudit(c, auditNote{ObjectID: v.ID.String(), ObjectName: v.Name})
		return c.SendStatus(fiber.StatusNoContent)
	})
}
