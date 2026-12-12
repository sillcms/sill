package httpapi

import (
	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
)

func registerSetupRoutes(adm fiber.Router, d Deps) {
	adm.Get("/setup", auth.Require(auth.CapEntriesRead), func(c fiber.Ctx) error {
		u, _ := auth.UserFromContext(c)
		s, err := d.Settings.Setup(c.Context(), u.ID)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, s)
	})
	adm.Post("/setup/dismiss", auth.Require(auth.CapSettingsManage), func(c fiber.Ctx) error {
		u, _ := auth.UserFromContext(c)
		if err := d.Settings.DismissSetup(c.Context()); err != nil {
			return err
		}
		s, err := d.Settings.Setup(c.Context(), u.ID)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, s)
	})
}
