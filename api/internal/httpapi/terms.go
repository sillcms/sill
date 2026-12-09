package httpapi

import (
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/terms"
)

func registerTermRoutes(adm fiber.Router, d Deps) {
	adm.Get("/terms", auth.Require(auth.CapTermsManage), func(c fiber.Ctx) error {
		limit, offset, err := listPage(c)
		if err != nil {
			return err
		}
		list, err := d.Terms.List(c.Context(), c.Query("taxonomy"), c.Query("lang"), limit, offset)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, list)
	})
	adm.Post("/terms", auth.Require(auth.CapTermsManage), idempotentCreate(d), func(c fiber.Ctx) error {
		in, err := bindBody[terms.Input](c)
		if err != nil {
			return err
		}
		term, err := d.Terms.Create(c.Context(), in)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusCreated, term)
	})
	adm.Put("/terms/:id", auth.Require(auth.CapTermsManage), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		in, err := bindBody[terms.Input](c)
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		term, redirect, err := d.Terms.Update(c.Context(), id, in, u.Has(auth.CapRedirectsManage))
		if err != nil {
			return err
		}
		return c.Status(fiber.StatusOK).JSON(fiber.Map{"data": term, "redirect": redirect})
	})
	adm.Post("/terms/:id/merge", auth.Require(auth.CapTermsManage), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		type mergeInput struct {
			IntoID uuid.UUID `json:"into_id"`
		}
		in, err := bindBody[mergeInput](c)
		if err != nil {
			return err
		}
		if in.IntoID == uuid.Nil {
			return terms.ValidationError{Msg: "into_id is required", Field: "into_id"}
		}
		u, _ := auth.UserFromContext(c)
		result, err := d.Terms.Merge(c.Context(), id, in.IntoID, u.Has(auth.CapRedirectsManage))
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, result)
	})
	adm.Delete("/terms/:id", auth.Require(auth.CapTermsManage), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		if err := d.Terms.Delete(c.Context(), id); err != nil {
			return err
		}
		return c.SendStatus(fiber.StatusNoContent)
	})

	adm.Get("/entries/:id/terms", auth.Require(auth.CapEntriesRead), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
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
		return sendData(c, fiber.StatusOK, list)
	})
	adm.Put("/entries/:id/terms", auth.Require(auth.CapEntriesEditOwn), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		type entryTermsInput struct {
			TermIDs []uuid.UUID `json:"term_ids"`
		}
		in, err := bindBody[entryTermsInput](c)
		if err != nil {
			return err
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
		return sendData(c, fiber.StatusOK, list)
	})
}
