package httpapi

import (
	"bytes"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
	"gocms/api/internal/redirects"
	"gocms/api/internal/settings"
)

func registerSettingsRoutes(adm fiber.Router, d Deps) {
	adm.Get("/settings", auth.Require(auth.CapSettingsManage), func(c fiber.Ctx) error {
		s, err := d.Settings.Get(c.Context())
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, s)
	})
	adm.Put("/settings", auth.Require(auth.CapSettingsManage), func(c fiber.Ctx) error {
		in, err := settings.DecodeInput(bytes.NewReader(c.Body()))
		if err != nil {
			return err
		}
		// Turning Require approval off opens the publish gate, so like approve
		// it is a person's act at the admin: a token or an agent gets 403
		// (https://github.com/sillcms/sill/issues/430).
		if _, err := sessionCookieUser(c); err != nil {
			in.RefuseApprovalOff = err
		}
		u, _ := auth.UserFromContext(c)
		s, err := d.Settings.Put(c.Context(), u.ID, in)
		if err != nil {
			return err
		}
		homeRedirects := s.HomeRedirects
		if !u.Has(auth.CapRedirectsManage) {
			homeRedirects = []redirects.HomeRedirect{}
		}
		return c.JSON(fiber.Map{"data": s, "home_redirects": homeRedirects})
	})
}
