package auth

import (
	"time"

	"github.com/gofiber/fiber/v3"
)

// SessionCookiePath scopes the cookie to the admin API.
const SessionCookiePath = "/api/v1/admin"

// SetSessionCookie sends the session cookie with the CMS's standard attributes.
func SetSessionCookie(c fiber.Ctx, value string, expires time.Time, secure bool) {
	c.Cookie(&fiber.Cookie{
		Name:     SessionCookieName,
		Value:    value,
		Path:     SessionCookiePath,
		Expires:  expires,
		HTTPOnly: true,
		Secure:   secure,
		SameSite: fiber.CookieSameSiteLaxMode,
	})
}
