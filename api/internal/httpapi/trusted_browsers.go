package httpapi

import (
	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
)

// registerTrustedBrowserRoutes serves only the caller's own browsers. A sign-in
// adds one (see registerLoginRoutes).
func registerTrustedBrowserRoutes(adm fiber.Router, d Deps) {
	const path = "/security/trusted-browsers"

	adm.Get(path, refuseOAuthToken, func(c fiber.Ctx) error {
		if sess, ok := auth.SessionFromContext(c); ok && sess.Impersonation != nil {
			return errViewingAs
		}
		u, _ := auth.UserFromContext(c)
		limit, offset, err := listPage(c)
		if err != nil {
			return err
		}
		browsers, err := d.Auth.ListTrustedBrowsers(c.Context(), u.ID, c.Cookies(auth.TrustedBrowserCookieName), limit, offset)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, browsers)
	})
	adm.Delete(path, refuseOAuthToken, func(c fiber.Ctx) error {
		u, _ := auth.UserFromContext(c)
		if err := d.Auth.RemoveTrustedBrowsers(c.Context(), u.ID); err != nil {
			return err
		}
		return c.SendStatus(fiber.StatusNoContent)
	})
	adm.Delete(path+"/:id", refuseOAuthToken, func(c fiber.Ctx) error {
		u, _ := auth.UserFromContext(c)
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		if err := d.Auth.RemoveTrustedBrowser(c.Context(), u.ID, id); err != nil {
			return err
		}
		return c.SendStatus(fiber.StatusNoContent)
	})
}
