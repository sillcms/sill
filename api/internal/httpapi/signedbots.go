package httpapi

import (
	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
	"gocms/api/internal/botauth"
)

// registerSignedBotRoutes lists the verified Web Bot Auth bots seen on the
// public site in the last 30 days. Read-only: the rows are written by the
// front door and pruned by their age.
func registerSignedBotRoutes(adm fiber.Router, d Deps) {
	bots := botauth.NewSeenStore(d.Pool)
	adm.Get("/signed-bots", auth.Require(auth.CapSettingsManage), func(c fiber.Ctx) error {
		limit, err := listLimit(c)
		if err != nil {
			return err
		}
		list, err := bots.List(c.Context(), limit)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, list)
	})
}
