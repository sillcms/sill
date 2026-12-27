package httpapi

import (
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/releases"
)

type releaseInput struct {
	Name string `json:"name"`
}

// manageableLinks returns whose links on the release the caller may list and
// turn off: nil for everyone's, else the caller's own. ErrNotFound means there
// is no such release.
func manageableLinks(c fiber.Ctx, d Deps, releaseID uuid.UUID) (*uuid.UUID, error) {
	u, _ := auth.UserFromContext(c)
	manager, err := d.Releases.CanManageLinks(c.Context(), releaseID, u)
	if err != nil || manager {
		return nil, err
	}
	return &u.ID, nil
}

func registerReleaseRoutes(adm fiber.Router, d Deps) {
	adm.Get("/releases", auth.Require(auth.CapEntriesRead), func(c fiber.Ctx) error {
		limit, offset, err := listPage(c)
		if err != nil {
			return err
		}
		var only []string
		if raw := c.Query("status"); raw != "" {
			only = strings.Split(raw, ",")
		}
		u, _ := auth.UserFromContext(c)
		list, counts, err := d.Releases.List(c.Context(), only, limit, offset, u)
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
		noteAudit(c, auditNote{ObjectID: release.ID.String(), ObjectName: release.Name})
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
		noteAudit(c, auditNote{ObjectID: release.ID.String(), ObjectName: release.Name})
		return sendData(c, fiber.StatusOK, release)
	})
	adm.Delete("/releases/:id", auth.Require(auth.CapEntriesEditOwn), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		release, err := d.Releases.Delete(c.Context(), id, u)
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: release.ID.String(), ObjectName: release.Name})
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
		release, created, err := d.Releases.AddEntry(c.Context(), id, in.EntryID, u)
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"data": release, "created": created})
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
	adm.Get("/releases/:id/entries/:entryId/compare", auth.Require(auth.CapEntriesRead), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		entryID, err := uuidParam(c, "entryId")
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		comparison, err := d.Releases.Compare(c.Context(), id, entryID, u)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, comparison)
	})
	adm.Put("/releases/:id/entries/:entryId", auth.Require(auth.CapEntriesEditOwn), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		entryID, err := uuidParam(c, "entryId")
		if err != nil {
			return err
		}
		type input struct {
			Use string `json:"use"`
		}
		in, err := bindBody[input](c)
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		release, err := d.Releases.Use(c.Context(), id, entryID, in.Use, u)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, release)
	})
	adm.Post("/releases/:id/preview", auth.RequireAny(auth.CapEntriesPublishOwn, auth.CapEntriesPublishAny, auth.CapEntriesEditOwn, auth.CapEntriesEditAny), idempotentCreate(d), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		type input struct {
			ExpiresAt *time.Time `json:"expires_at"`
		}
		var in input
		if len(c.Body()) > 0 {
			if in, err = bindBody[input](c); err != nil {
				return err
			}
		}
		u, _ := auth.UserFromContext(c)
		if err := d.Releases.CheckPreview(c.Context(), id, u); err != nil {
			return err
		}
		link, token, err := d.Previews.CreateForRelease(c.Context(), id, u, in.ExpiresAt)
		if err != nil {
			return err
		}
		url := absolutePublicURL(publicAPISiteURL(d.SiteURL), "/preview/"+token+"/")
		noteAudit(c, auditNote{ObjectID: link.ID.String()})
		return sendData(c, fiber.StatusCreated, createdPreviewLink{Link: link, Token: token, URL: url})
	})
	adm.Get("/releases/:id/preview-links", auth.Require(auth.CapEntriesRead), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		only, err := manageableLinks(c, d, id)
		if err != nil {
			return err
		}
		limit, offset, err := listPage(c)
		if err != nil {
			return err
		}
		opens, err := d.Releases.PreviewLinkOpens(c.Context(), id)
		if err != nil {
			return err
		}
		list, err := d.Previews.ListForRelease(c.Context(), id, limit, offset, only, opens)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, list)
	})
	adm.Delete("/releases/:id/preview-links/:linkId", auth.Require(auth.CapEntriesEditOwn), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		linkID, err := uuidParam(c, "linkId")
		if err != nil {
			return err
		}
		only, err := manageableLinks(c, d, id)
		if err != nil {
			return err
		}
		link, err := d.Previews.RevokeForRelease(c.Context(), id, linkID, only)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, link)
	})
	adm.Post("/releases/:id/publish", auth.Require(auth.CapEntriesPublishOwn), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		type input struct {
			SkipFailed        bool       `json:"skip_failed"`
			ExpectedUpdatedAt *time.Time `json:"expected_updated_at"`
		}
		var in input
		if len(c.Body()) > 0 {
			if in, err = bindBody[input](c); err != nil {
				return err
			}
		}
		u, _ := auth.UserFromContext(c)
		if !in.SkipFailed {
			release, err := d.Releases.Publish(c.Context(), id, in.ExpectedUpdatedAt, u)
			if err != nil {
				return err
			}
			return sendData(c, fiber.StatusOK, release)
		}
		release, skipped, err := d.Releases.PublishAvailable(c.Context(), id, in.ExpectedUpdatedAt, u)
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
			PublishAt         *time.Time `json:"publish_at"`
			ExpectedUpdatedAt *time.Time `json:"expected_updated_at"`
		}
		in, err := bindBody[input](c)
		if err != nil {
			return err
		}
		if in.PublishAt == nil {
			return releases.ValidationError{Msg: "publish_at is required", Field: "publish_at"}
		}
		u, _ := auth.UserFromContext(c)
		release, err := d.Releases.Schedule(c.Context(), id, *in.PublishAt, in.ExpectedUpdatedAt, u)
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
