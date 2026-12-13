package httpapi

import (
	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
	"gocms/api/internal/integrations"
)

func registerIntegrationRoutes(adm fiber.Router, d Deps) {
	adm.Get("/integrations", auth.Require(auth.CapIntegrationsRead), func(c fiber.Ctx) error {
		dir, err := d.Integrations.Directory(c.Context(), integrations.Filter{Status: c.Query("status"), Category: c.Query("category")})
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, dir)
	})
}
