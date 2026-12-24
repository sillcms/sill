package httpapi

import (
	"bytes"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
)

// registerPreferenceRoutes serves the caller's own preferences; there is no
// route that reads or writes another user's.
func registerPreferenceRoutes(adm fiber.Router, d Deps) {
	adm.Get("/me/preferences", auth.Require(auth.CapPreferencesManageOwn), func(c fiber.Ctx) error {
		u, _ := auth.UserFromContext(c)
		p, err := d.Auth.Preferences(c.Context(), u.ID)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, p)
	})
	adm.Put("/me/preferences", auth.Require(auth.CapPreferencesManageOwn), func(c fiber.Ctx) error {
		u, _ := auth.UserFromContext(c)
		in, err := auth.DecodePreferences(bytes.NewReader(c.Body()))
		if err != nil {
			return err
		}
		p, err := d.Auth.PutPreferences(c.Context(), u.ID, in)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, p)
	})
	adm.Patch("/me/preferences", auth.Require(auth.CapPreferencesManageOwn), func(c fiber.Ctx) error {
		u, _ := auth.UserFromContext(c)
		in, err := auth.DecodePreferencesPatch(bytes.NewReader(c.Body()))
		if err != nil {
			return err
		}
		p, err := d.Auth.PatchPreferences(c.Context(), u.ID, in)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, p)
	})
}
