package httpapi

import (
	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
)

// registerHomeRoutes serves the admin home. It runs before
// registerEntryRoutes so /entries/counts is not read as an entry id.
func registerHomeRoutes(adm fiber.Router, d Deps) {
	adm.Get("/entries/counts", auth.Require(auth.CapEntriesRead), func(c fiber.Ctx) error {
		u, _ := auth.UserFromContext(c)
		counts, err := d.Store.CountPipeline(c.Context(), c.Query("lang"), auth.OwnEntriesOnly(u))
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, counts)
	})
	adm.Get("/me/assignments", auth.Require(auth.CapEntriesRead), func(c fiber.Ctx) error {
		u, _ := auth.UserFromContext(c)
		list, err := d.Store.Assignments(c.Context(), u.ID, auth.OwnEntriesOnly(u), u.Has(auth.CapMediaUpload))
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, list)
	})
}
