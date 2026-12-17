package httpapi

import (
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/releases"
)

type releaseInput struct {
	Name string `json:"name"`
}

func registerReleaseRoutes(adm fiber.Router, d Deps) {
	adm.Get("/releases", auth.Require(auth.CapEntriesRead), func(c fiber.Ctx) error {
		limit, offset, err := listPage(c)
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		list, counts, err := d.Releases.List(c.Context(), limit, offset, u)
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"data": list, "counts": counts})
	})
	adm.Post("/releases", auth.Require(auth.CapEntriesEditOwn), idempotentCreate(d), func(c fiber.Ctx) error {
		in, err := bindBody[releaseInput](c)
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		release, err := d.Releases.Create(c.Context(), in.Name, u)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusCreated, release)
	})
	adm.Get("/releases/:id", auth.Require(auth.CapEntriesRead), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		release, err := d.Releases.Get(c.Context(), id, u)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, release)
	})
	adm.Patch("/releases/:id", auth.Require(auth.CapEntriesEditOwn), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		in, err := bindBody[releaseInput](c)
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		release, err := d.Releases.Update(c.Context(), id, in.Name, u)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, release)
	})
	adm.Delete("/releases/:id", auth.Require(auth.CapEntriesEditOwn), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		if err := d.Releases.Delete(c.Context(), id, u); err != nil {
			return err
		}
		return c.SendStatus(fiber.StatusNoContent)
	})
	adm.Post("/releases/:id/entries", auth.Require(auth.CapEntriesEditOwn), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		type input struct {
			EntryID uuid.UUID `json:"entry_id"`
		}
		in, err := bindBody[input](c)
		if err != nil {
			return err
		}
		if in.EntryID == uuid.Nil {
			return releases.ValidationError{Msg: "entry_id is required", Field: "entry_id"}
		}
		u, _ := auth.UserFromContext(c)
		release, err := d.Releases.AddEntry(c.Context(), id, in.EntryID, u)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, release)
	})
	adm.Delete("/releases/:id/entries/:entryId", auth.Require(auth.CapEntriesEditOwn), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		entryID, err := uuidParam(c, "entryId")
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		if err := d.Releases.RemoveEntry(c.Context(), id, entryID, u); err != nil {
			return err
		}
		return c.SendStatus(fiber.StatusNoContent)
	})
	adm.Post("/releases/:id/publish", auth.Require(auth.CapEntriesPublishOwn), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		type input struct {
			SkipFailed bool `json:"skip_failed"`
		}
		var in input
		if len(c.Body()) > 0 {
			if in, err = bindBody[input](c); err != nil {
				return err
			}
		}
		u, _ := auth.UserFromContext(c)
		if !in.SkipFailed {
			release, err := d.Releases.Publish(c.Context(), id, u)
			if err != nil {
				return err
			}
			return sendData(c, fiber.StatusOK, release)
		}
		release, skipped, err := d.Releases.PublishAvailable(c.Context(), id, u)
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"data": release, "skipped": skipped})
	})
	adm.Post("/releases/:id/schedule", auth.Require(auth.CapEntriesPublishOwn), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		type input struct {
			PublishAt *time.Time `json:"publish_at"`
		}
		in, err := bindBody[input](c)
		if err != nil {
			return err
		}
		if in.PublishAt == nil {
			return releases.ValidationError{Msg: "publish_at is required", Field: "publish_at"}
		}
		u, _ := auth.UserFromContext(c)
		release, err := d.Releases.Schedule(c.Context(), id, *in.PublishAt, u)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, release)
	})
	adm.Post("/releases/:id/unschedule", auth.Require(auth.CapEntriesPublishOwn), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		release, err := d.Releases.Unschedule(c.Context(), id, u)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, release)
	})
}
