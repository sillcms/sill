package auth

import (
	"net/http"
	"time"

	"github.com/gofiber/fiber/v3"
)

// SessionCookiePath lets the cookie reach both the admin API and the OAuth authorization endpoint.
const SessionCookiePath = "/"

const legacySessionCookiePath = "/api/v1/admin"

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

// ExpireLegacySessionCookie removes the admin-API-scoped session cookie without
// replacing the root-scoped one. Fiber replaces a cookie by name, so the second
// Set-Cookie header is appended rather than written with c.Cookie.
func ExpireLegacySessionCookie(c fiber.Ctx, secure bool) {
	cookie := (&http.Cookie{
		Name:     SessionCookieName,
		Path:     legacySessionCookiePath,
		Expires:  time.Unix(0, 0),
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	}).String()
	c.Response().Header.Add(fiber.HeaderSetCookie, cookie)
}
