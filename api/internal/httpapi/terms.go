package httpapi

import (
	"strconv"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/terms"
)

func termListPage(c fiber.Ctx) (int, int, error) {
	limit, offset := 0, 0
	if raw := c.Query("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			return 0, 0, terms.ValidationError{Msg: "limit must be a positive integer", Field: "limit"}
		}
		limit = n
	}
	if raw := c.Query("offset"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			return 0, 0, terms.ValidationError{Msg: "offset must be a non-negative integer", Field: "offset"}
		}
		offset = n
	}
	return limit, offset, nil
}

func registerTermRoutes(pub, adm fiber.Router, d Deps) {
	pub.Get("/terms", func(c fiber.Ctx) error {
		limit, offset, err := termListPage(c)
		if err != nil {
			return err
		}
		list, err := d.Terms.ListPublic(c.Context(), c.Query("taxonomy"), c.Query("lang"), limit, offset)
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"data": list})
	})
	pub.Get("/terms/:taxonomy/:lang/:slug/entries", func(c fiber.Ctx) error {
		limit, offset, err := termListPage(c)
		if err != nil {
			return err
		}
		term, err := d.Terms.GetPublic(c.Context(), c.Params("taxonomy"), c.Params("lang"), c.Params("slug"))
		if err != nil {
			return err
		}
		list, err := d.Terms.ListEntries(c.Context(), term.ID, limit, offset)
		if err != nil {
			return err
		}
		translations, err := d.Terms.Translations(c.Context(), term)
		if err != nil {
			return err
		}
		count, err := d.Terms.PublishedCount(c.Context(), term)
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"data": list, "term": terms.CountedTerm{Term: term, Count: count}, "translations": translations})
	})
	pub.Get("/terms/:taxonomy/:lang/:slug", func(c fiber.Ctx) error {
		term, err := d.Terms.GetPublic(c.Context(), c.Params("taxonomy"), c.Params("lang"), c.Params("slug"))
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"data": term})
	})

	adm.Get("/terms", auth.Require(auth.CapTermsManage), func(c fiber.Ctx) error {
		limit, offset, err := termListPage(c)
		if err != nil {
			return err
		}
		list, err := d.Terms.List(c.Context(), c.Query("taxonomy"), c.Query("lang"), limit, offset)
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"data": list})
	})
	adm.Post("/terms", auth.Require(auth.CapTermsManage), func(c fiber.Ctx) error {
		var in terms.Input
		if err := c.Bind().Body(&in); err != nil {
			return fiber.NewError(fiber.StatusBadRequest, "invalid JSON body")
		}
		term, err := d.Terms.Create(c.Context(), in)
		if err != nil {
			return err
		}
		return c.Status(fiber.StatusCreated).JSON(fiber.Map{"data": term})
	})
	adm.Put("/terms/:id", auth.Require(auth.CapTermsManage), func(c fiber.Ctx) error {
		id, err := idParam(c)
		if err != nil {
			return err
		}
		var in terms.Input
		if err := c.Bind().Body(&in); err != nil {
			return fiber.NewError(fiber.StatusBadRequest, "invalid JSON body")
		}
		term, err := d.Terms.Update(c.Context(), id, in)
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"data": term})
	})
	adm.Delete("/terms/:id", auth.Require(auth.CapTermsManage), func(c fiber.Ctx) error {
		id, err := idParam(c)
		if err != nil {
			return err
		}
		if err := d.Terms.Delete(c.Context(), id); err != nil {
			return err
		}
		return c.SendStatus(fiber.StatusNoContent)
	})

	adm.Get("/entries/:id/terms", auth.Require(auth.CapEntriesRead), func(c fiber.Ctx) error {
		id, err := idParam(c)
		if err != nil {
			return err
		}
		entry, err := d.Store.Get(c.Context(), id)
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		if !auth.CanAccessEntry(u, entry.AuthorID) {
			return fiber.NewError(fiber.StatusForbidden, "forbidden")
		}
		list, err := d.Terms.EntryTerms(c.Context(), id)
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"data": list})
	})
	adm.Put("/entries/:id/terms", auth.Require(auth.CapEntriesEditOwn), func(c fiber.Ctx) error {
		id, err := idParam(c)
		if err != nil {
			return err
		}
		var in struct {
			TermIDs []uuid.UUID `json:"term_ids"`
		}
		if err := c.Bind().Body(&in); err != nil {
			return fiber.NewError(fiber.StatusBadRequest, "invalid JSON body")
		}
		if in.TermIDs == nil {
			return terms.ValidationError{Msg: "term_ids is required", Field: "term_ids"}
		}
		entry, err := d.Store.Get(c.Context(), id)
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		if !auth.CanEditEntry(u, entry.AuthorID, entry.Status) {
			return fiber.NewError(fiber.StatusForbidden, "forbidden")
		}
		if err := d.Terms.SetEntryTerms(c.Context(), id, in.TermIDs); err != nil {
			return err
		}
		list, err := d.Terms.EntryTerms(c.Context(), id)
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"data": list})
	})
}
