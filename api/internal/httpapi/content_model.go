package httpapi

import (
	"strconv"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
)

// The model is Go code, so this read is its only route.
func registerContentModelRoutes(adm fiber.Router, d Deps) {
	adm.Get("/content-model", auth.Require(auth.CapEntriesRead), func(c fiber.Ctx) error {
		manifest := d.ContentModel.Manifest()
		c.Set(fiber.HeaderETag, strconv.Quote(manifest.ModelHash))
		// A client may keep its copy but asks before each use, so a sign-out or
		// a server with a new model takes effect at once.
		c.Set(fiber.HeaderCacheControl, "private, no-cache")
		if c.Fresh() {
			return c.SendStatus(fiber.StatusNotModified)
		}
		return sendData(c, fiber.StatusOK, manifest)
	})
}
