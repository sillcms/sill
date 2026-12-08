package httpapi

import (
	"strconv"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
)

// registerPublicEntryRoutes serves the legacy /api/v1/public reads the Astro
// build uses.
func registerPublicEntryRoutes(pub fiber.Router, d Deps) {
	pub.Get("/languages", func(c fiber.Ctx) error {
		langs, err := d.Store.Languages(c.Context())
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, langs)
	})
	pub.Get("/entries", func(c fiber.Ctx) error {
		if c.Query("limit") != "" || c.Query("offset") != "" {
			limit, offset, err := listPage(c)
			if err != nil {
				return err
			}
			list, err := d.Store.ListPublishedPage(c.Context(), c.Query("lang"), c.Query("type"), limit, offset)
			if err != nil {
				return err
			}
			counts, err := d.Store.PublishedCounts(c.Context(), c.Query("type"))
			if err != nil {
				return err
			}
			return c.JSON(fiber.Map{"data": list, "counts": counts})
		}
		list, err := d.Store.ListPublished(c.Context(), c.Query("lang"), c.Query("type"))
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, list)
	})
	pub.Get("/entries/:type/:lang/:slug", func(c fiber.Ctx) error {
		e, tr, termList, err := d.Store.GetPublished(c.Context(), c.Params("type"), c.Params("lang"), c.Params("slug"))
		if err != nil {
			return err
		}
		localized := []content.Entry{e}
		if err := resolveEntryMedia(c.Context(), d.Media, localized, c.Params("lang")); err != nil {
			return err
		}
		return c.JSON(fiber.Map{"data": localized[0], "translations": tr, "terms": termList})
	})
}

type translationProgressResponse struct {
	Lang              string     `json:"lang"`
	EntryExists       bool       `json:"entry_exists"`
	EntryID           *uuid.UUID `json:"entry_id,omitempty"`
	TranslationStatus string     `json:"translation_status,omitempty"`
	SourceChanged     *bool      `json:"source_changed,omitempty"`
}

func redactTranslationProgress(u *auth.User, list []content.TranslationProgress) []translationProgressResponse {
	out := make([]translationProgressResponse, 0, len(list))
	for _, item := range list {
		progress := translationProgressResponse{Lang: item.Lang, EntryExists: item.EntryID != nil}
		if item.EntryID == nil || auth.CanAccessEntry(u, item.AuthorID) {
			sourceChanged := item.SourceChanged
			progress.EntryID = item.EntryID
			progress.TranslationStatus = item.TranslationStatus
			progress.SourceChanged = &sourceChanged
		}
		out = append(out, progress)
	}
	return out
}

func registerEntryRoutes(adm fiber.Router, d Deps) {
	adm.Get("/entries", auth.Require(auth.CapEntriesRead), func(c fiber.Ctx) error {
		limit, offset, err := listPage(c)
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		f := content.ListFilter{Type: c.Query("type"), Lang: c.Query("lang"), Status: c.Query("status"), Q: c.Query("q"),
			Limit: limit, Offset: offset}
		if raw := c.Query("translation_group"); raw != "" {
			group, err := uuid.Parse(raw)
			if err != nil {
				return content.ValidationError{Msg: "translation_group must be a UUID", Field: "translation_group"}
			}
			f.TranslationGroup = &group
		}
		if raw := c.Query("scheduled_change"); raw != "" {
			scheduled, err := strconv.ParseBool(raw)
			if err != nil {
				return content.ValidationError{Msg: "scheduled_change must be true or false", Field: "scheduled_change"}
			}
			f.ScheduledChange = &scheduled
		}
		if !u.Has(auth.CapEntriesEditAny) {
			f.AuthorID = &u.ID
		}
		list, err := d.Store.ListAll(c.Context(), f)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, list)
	})
	adm.Get("/entries/:id", auth.Require(auth.CapEntriesRead), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		e, err := d.Store.GetForEdit(c.Context(), id)
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		if !auth.CanAccessEntry(u, e.AuthorID) {
			return fiber.NewError(fiber.StatusForbidden, "forbidden")
		}
		return entryWithETag(c, e)
	})
	adm.Get("/entries/:id/translations", auth.Require(auth.CapEntriesRead), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		e, err := d.Store.Get(c.Context(), id)
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		if !auth.CanAccessEntry(u, e.AuthorID) {
			return fiber.NewError(fiber.StatusForbidden, "forbidden")
		}
		list, err := d.Store.TranslationStatuses(c.Context(), e.TranslationGroup)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, redactTranslationProgress(u, list))
	})
	adm.Post("/entries", auth.Require(auth.CapEntriesCreate), idempotentCreate(d), func(c fiber.Ctx) error {
		in, err := bindBody[content.Input](c)
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		e, err := d.Store.Create(c.Context(), in, u)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusCreated, e)
	})
	adm.Put("/entries/:id", auth.Require(auth.CapEntriesEditOwn), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		version, err := ifMatchVersion(c)
		if err != nil {
			return err
		}
		in, err := bindBody[content.Input](c)
		if err != nil {
			return err
		}
		current, err := d.Store.Get(c.Context(), id)
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		if !auth.CanEditEntry(u, current.AuthorID, current.Status) {
			return fiber.NewError(fiber.StatusForbidden, "forbidden")
		}
		opts := content.SaveOptions{IfVersion: version, Autosave: c.Query("autosave") == "1"}
		e, err := d.Store.Save(c.Context(), id, in, u, opts)
		if err != nil {
			return err
		}
		return entryWithETag(c, e)
	})
	adm.Post("/entries/:id/status", auth.Require(auth.CapEntriesPublishOwn), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		type statusInput struct {
			Status    string     `json:"status"`
			PublishAt *time.Time `json:"publish_at"`
		}
		body, err := bindBody[statusInput](c)
		if err != nil {
			return err
		}
		current, err := d.Store.Get(c.Context(), id)
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		if !auth.CanPublishEntry(u, current.AuthorID) {
			return fiber.NewError(fiber.StatusForbidden, "forbidden")
		}
		e, err := d.Store.SetStatus(c.Context(), id, body.Status, body.PublishAt)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, e)
	})
	adm.Delete("/entries/:id", auth.Require(auth.CapEntriesDeleteOwn), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		current, err := d.Store.Get(c.Context(), id)
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		if !auth.CanDeleteEntry(u, current.AuthorID, current.Status) {
			return fiber.NewError(fiber.StatusForbidden, "forbidden")
		}
		if err := d.Store.Delete(c.Context(), id, u); err != nil {
			return err
		}
		return c.SendStatus(fiber.StatusNoContent)
	})
}
