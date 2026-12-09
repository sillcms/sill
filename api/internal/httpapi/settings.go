package httpapi

import (
	"bytes"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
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
		u, _ := auth.UserFromContext(c)
		s, err := d.Settings.Put(c.Context(), u.ID, in)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, s)
	})
}
