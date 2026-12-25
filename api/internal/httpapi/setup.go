package httpapi

import (
	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
)

func registerSetupRoutes(adm fiber.Router, d Deps) {
	sendSetup := func(c fiber.Ctx) error {
		u, _ := auth.UserFromContext(c)
		var twoStep *bool
		if u.Scopes == nil {
			has, err := d.Auth.HasSecondStep(c.Context(), u.ID)
			if err != nil {
				return err
			}
			twoStep = &has
		}
		s, err := d.Settings.Setup(c.Context(), twoStep)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, s)
	}
	adm.Get("/setup", auth.Require(auth.CapEntriesRead), sendSetup)
	adm.Post("/setup/dismiss", auth.Require(auth.CapSettingsManage), func(c fiber.Ctx) error {
		if err := d.Settings.DismissSetup(c.Context()); err != nil {
			return err
		}
		return sendSetup(c)
	})
}
