package httpapi

import (
	"bytes"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
	"gocms/api/internal/settings"
)

func registerSettingsRoutes(pub, adm fiber.Router, d Deps) {
	pub.Get("/settings", func(c fiber.Ctx) error {
		s, err := d.SiteSettings.Public(c.Context())
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, s)
	})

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
		s, err := d.Settings.Put(c.Context(), in)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, s)
	})
}
