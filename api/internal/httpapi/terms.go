package httpapi

import (
	"strconv"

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
		f := terms.AdminFilter{Taxonomy: c.Query("taxonomy"), Lang: c.Query("lang"), Q: c.Query("q"),
			Limit: limit, Offset: offset}
		if raw := c.Query("unused"); raw != "" {
			if f.Unused, err = strconv.ParseBool(raw); err != nil {
				return terms.ValidationError{Msg: "unused must be true or false", Field: "unused"}
			}
		}
		list, total, err := d.Terms.ListAdmin(c.Context(), f)
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"data": list, "total": total})
	})
	type termIDsInput struct {
		TermIDs []uuid.UUID `json:"term_ids"`
	}
	adm.Post("/terms/move", auth.Require(auth.CapTermsManage), func(c fiber.Ctx) error {
		in, err := bindBody[termIDsInput](c)
		if err != nil {
			return err
		}
		if err := d.Terms.Move(c.Context(), in.TermIDs); err != nil {
			return err
		}
		noteAudit(c, auditNote{Changes: len(in.TermIDs)})
		return c.SendStatus(fiber.StatusNoContent)
	})
	adm.Post("/terms/bulk-delete", auth.Require(auth.CapTermsManage), func(c fiber.Ctx) error {
		in, err := bindBody[termIDsInput](c)
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		if err := d.Terms.BulkDelete(c.Context(), in.TermIDs, u.Has(auth.CapRedirectsManage)); err != nil {
			return err
		}
		noteAudit(c, auditNote{Changes: len(in.TermIDs)})
		return c.SendStatus(fiber.StatusNoContent)
	})
	adm.Post("/terms/bulk-translate", auth.Require(auth.CapTermsManage), func(c fiber.Ctx) error {
		type translateInput struct {
			TermIDs []uuid.UUID `json:"term_ids"`
			Lang    string      `json:"lang"`
		}
		in, err := bindBody[translateInput](c)
		if err != nil {
			return err
		}
		created, err := d.Terms.BulkTranslate(c.Context(), in.TermIDs, in.Lang)
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{Changes: len(created)})
		return sendData(c, fiber.StatusOK, created)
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
		noteAudit(c, auditNote{ObjectID: term.ID.String(), ObjectName: term.Name})
		return sendData(c, fiber.StatusCreated, terms.ForAdmin(term))
	})
	adm.Get("/terms/:id", auth.Require(auth.CapTermsManage), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		term, err := d.Terms.Get(c.Context(), id)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, terms.ForAdmin(term))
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
		noteAudit(c, auditNote{ObjectID: term.ID.String(), ObjectName: term.Name})
		return c.Status(fiber.StatusOK).JSON(fiber.Map{"data": terms.ForAdmin(term), "redirect": redirect})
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
		noteAudit(c, auditNote{ObjectName: result.Term.Name, Changes: int(result.EntriesMoved)})
		return sendData(c, fiber.StatusOK, result)
	})
	adm.Delete("/terms/:id", auth.Require(auth.CapTermsManage), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		term, err := d.Terms.Delete(c.Context(), id, u.Has(auth.CapRedirectsManage))
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: term.ID.String(), ObjectName: term.Name})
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
		return sendEntryTerms(c, list)
	})
	adm.Put("/entries/:id/terms", auth.Require(auth.CapEntriesEditOwn), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		type entryTermsInput struct {
			TermIDs []uuid.UUID `json:"term_ids"`
			Version string      `json:"version"`
		}
		in, err := bindBody[entryTermsInput](c)
		if err != nil {
			return err
		}
		if in.TermIDs == nil {
			return terms.ValidationError{Msg: "term_ids is required", Field: "term_ids"}
		}
		u, _ := auth.UserFromContext(c)
		if err := d.Terms.SetEntryTermsBy(c.Context(), id, in.TermIDs, in.Version, u); err != nil {
			return err
		}
		list, err := d.Terms.EntryTerms(c.Context(), id)
		if err != nil {
			return err
		}
		return sendEntryTerms(c, list)
	})
}

// sendEntryTerms answers with an entry's terms and the version a later PUT
// sends to be refused if they changed meanwhile.
func sendEntryTerms(c fiber.Ctx, list []terms.Term) error {
	ids := make([]uuid.UUID, len(list))
	for i, t := range list {
		ids[i] = t.ID
	}
	return c.JSON(fiber.Map{"data": list, "version": terms.TermsVersion(ids)})
}
