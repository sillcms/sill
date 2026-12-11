package sitecache

import (
	"strings"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
)

const privateCacheControl = "private, no-store"

// privateResponses makes every response to a request that carries a session
// cookie, an Authorization header or a preview token private, whatever the
// route or the upstream set, so no browser or CDN keeps a copy and no CDN can
// file it under a purge tag. It runs before the recoverer so a panic's 500 is
// covered too.
func privateResponses(cdnTagHeader string) fiber.Handler {
	return func(c fiber.Ctx) error {
		private := c.Cookies(auth.SessionCookieName) != "" || c.Get(fiber.HeaderAuthorization) != "" ||
			strings.HasPrefix(c.Path(), "/preview/")
		err := c.Next()
		if private {
			header := &c.Response().Header
			header.Set(fiber.HeaderCacheControl, privateCacheControl)
			for _, name := range []string{"Cache-Tag", "CDN-Cache-Control", "Surrogate-Key", cdnTagHeader} {
				if name != "" {
					header.Del(name)
				}
			}
		}
		return err
	}
}
