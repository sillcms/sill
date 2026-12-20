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
	views := entryviews.NewStore(d.Pool)
	actor := func(c fiber.Ctx) entryviews.Actor {
		u, _ := auth.UserFromContext(c)
		return entryviews.Actor{ID: u.ID, ManageShared: u.Has(auth.CapSettingsManage)}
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
		list, err := views.List(c.Context(), actor(c))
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
		return sendData(c, fiber.StatusCreated, v)
	})
	adm.Put("/entry-views/default", read, write, func(c fiber.Ctx) error {
		in, err := bindBody[struct {
			ViewID *uuid.UUID `json:"view_id"`
		}](c)
		if err != nil {
			return err
		}
		if err := views.SetDefault(c.Context(), actor(c), in.ViewID); err != nil {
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
		return sendData(c, fiber.StatusOK, v)
	})
	adm.Delete("/entry-views/:id", read, write, func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		if err := views.Delete(c.Context(), actor(c), id); err != nil {
			return fail(err)
		}
		return c.SendStatus(fiber.StatusNoContent)
	})
}
