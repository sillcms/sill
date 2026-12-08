package httpapi

import (
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/auth"
)

func registerRevisionRoutes(_ fiber.Router, adm fiber.Router, d Deps) {
	adm.Get("/entries/:id/revisions", auth.Require(auth.CapEntriesRead), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		if err := canAccessRevisionEntry(c, d, id, false); err != nil {
			return err
		}
		list, err := d.Store.ListRevisions(c.Context(), id)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, list)
	})
	adm.Get("/entries/:id/revisions/:rev", auth.Require(auth.CapEntriesRead), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		if err := canAccessRevisionEntry(c, d, id, false); err != nil {
			return err
		}
		rev, err := uuidParam(c, "rev")
		if err != nil {
			return err
		}
		r, err := d.Store.GetRevision(c.Context(), id, rev)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, r)
	})
	adm.Post("/entries/:id/revisions/:rev/restore", auth.Require(auth.CapEntriesEditOwn), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		if err := canAccessRevisionEntry(c, d, id, true); err != nil {
			return err
		}
		rev, err := uuidParam(c, "rev")
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		e, err := d.Store.RestoreRevision(c.Context(), id, rev, u)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, e)
	})
}

func canAccessRevisionEntry(c fiber.Ctx, d Deps, id uuid.UUID, edit bool) error {
	e, err := d.Store.Get(c.Context(), id)
	if err != nil {
		return err
	}
	u, _ := auth.UserFromContext(c)
	allowed := auth.CanAccessEntry(u, e.AuthorID)
	if edit {
		allowed = auth.CanEditEntry(u, e.AuthorID, e.Status)
	}
	if !allowed {
		return fiber.NewError(fiber.StatusForbidden, "forbidden")
	}
	return nil
}
