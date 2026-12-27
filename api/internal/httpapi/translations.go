package httpapi

import (
	"strconv"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
)

type translationGroupResponse struct {
	TranslationGroup string                        `json:"translation_group"`
	Type             string                        `json:"type"`
	Languages        []translationProgressResponse `json:"languages"`
}

func registerTranslationRoutes(adm fiber.Router, d Deps) {
	adm.Get("/translations", auth.Require(auth.CapEntriesEditAny), func(c fiber.Ctx) error {
		limit, offset, err := listPage(c)
		if err != nil {
			return err
		}
		f := content.OverviewFilter{Type: c.Query("type"), Missing: c.Query("missing"), Limit: limit, Offset: offset}
		if raw := c.Query("source_changed"); raw != "" {
			changed, err := strconv.ParseBool(raw)
			if err != nil {
				return content.ValidationError{Msg: "source_changed must be true or false", Field: "source_changed"}
			}
			f.SourceChanged = &changed
		}
		list, err := d.Store.TranslationOverview(c.Context(), f)
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		out := make([]translationGroupResponse, 0, len(list))
		for _, g := range list {
			out = append(out, translationGroupResponse{TranslationGroup: g.TranslationGroup.String(), Type: g.Type,
				Languages: redactTranslationProgress(u, g.Languages)})
		}
		return sendData(c, fiber.StatusOK, out)
	})
	adm.Get("/entries/:id/translation/progress", auth.Require(auth.CapEntriesRead), func(c fiber.Ctx) error {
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
		a, err := d.Store.TranslationAlignment(c.Context(), id)
		if err != nil {
			return err
		}
		// Everything in the answer is derived from the source entry, so the
		// caller needs access to it as well.
		if !auth.CanAccessEntry(u, a.SourceAuthorID) {
			return fiber.NewError(fiber.StatusForbidden, "forbidden")
		}
		return sendData(c, fiber.StatusOK, a)
	})
	adm.Post("/entries/:id/translation/up-to-date", auth.Require(auth.CapEntriesEditOwn), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		e, err := d.Store.MarkTranslationUpToDate(c.Context(), id, u)
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: e.ID.String(), ObjectName: e.Title})
		return entryWithETag(c, e)
	})
}
