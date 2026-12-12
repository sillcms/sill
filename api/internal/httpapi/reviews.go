package httpapi

import (
	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
)

// registerReviewRoutes adds the editorial review routes. Each needs only
// entries:edit_own on the route, and approve a browser session; the store decides who may submit, decide or
// withdraw a round from the locked rows.
func registerReviewRoutes(adm fiber.Router, d Deps) {
	adm.Post("/entries/:id/review", auth.Require(auth.CapEntriesEditOwn), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		in, err := bindBody[content.ReviewInput](c)
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		r, err := d.Store.SubmitForReview(c.Context(), id, in, u)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, r)
	})
	adm.Post("/entries/:id/review/approve", auth.Require(auth.CapEntriesEditOwn), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		// Approval opens the public site while it requires approval, so it is
		// a person's act at the admin: a token or an agent gets 403
		// (https://github.com/sillcms/sill/issues/364).
		u, err := sessionCookieUser(c)
		if err != nil {
			return err
		}
		type approveInput struct {
			ExpectedVersion      int  `json:"expected_version"`
			ExpectedTermsVersion *int `json:"expected_terms_version"`
		}
		in, err := bindBody[approveInput](c)
		if err != nil {
			return err
		}
		r, err := d.Store.ApproveReview(c.Context(), id, in.ExpectedVersion, in.ExpectedTermsVersion, u)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, r)
	})
	adm.Post("/entries/:id/review/request-changes", auth.Require(auth.CapEntriesEditOwn), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		type requestChangesInput struct {
			Note string `json:"note"`
		}
		in, err := bindBody[requestChangesInput](c)
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		r, err := d.Store.RequestChanges(c.Context(), id, in.Note, u)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, r)
	})
	adm.Delete("/entries/:id/review", auth.Require(auth.CapEntriesEditOwn), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		r, err := d.Store.WithdrawReview(c.Context(), id, u)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, r)
	})
}
