package httpapi

import (
	"errors"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
	"gocms/api/internal/sitecache"
)

const sessionCookiePath = "/api/v1/admin"

// registerLoginRoutes must run before the authenticated admin group is
// created: that group's middleware would otherwise answer these paths with 401.
func registerLoginRoutes(app *fiber.App, d Deps) {
	perIP := auth.NewRateLimiter(20, 15*time.Minute)
	perEmail := auth.NewRateLimiter(10, 15*time.Minute)

	app.Post(sessionCookiePath+"/session", func(c fiber.Ctx) error {
		// Without the header a third-party page could log the browser into an
		// account of its choosing.
		if c.Get(auth.CSRFHeader) == "" {
			return fiber.NewError(fiber.StatusForbidden, "missing "+auth.CSRFHeader+" header")
		}
		var in struct {
			Email    string `json:"email"`
			Password string `json:"password"`
		}
		if err := c.Bind().Body(&in); err != nil {
			return fiber.NewError(fiber.StatusBadRequest, "invalid JSON body")
		}
		email := strings.ToLower(strings.TrimSpace(in.Email))
		if err := allow(c, perIP, sitecache.ClientKey(c, d.TrustedProxies)); err != nil {
			return err
		}
		if err := allow(c, perEmail, email); err != nil {
			return err
		}
		plaintext, u, err := d.Auth.Login(c.Context(), email, in.Password)
		if errors.Is(err, auth.ErrInvalidCredentials) {
			return fiber.NewError(fiber.StatusUnauthorized, "invalid email or password")
		}
		if err != nil {
			return err
		}
		perEmail.Reset(email)
		setSessionCookie(c, d, plaintext, time.Now().Add(auth.SessionLifetime))
		return c.JSON(fiber.Map{"data": u})
	})

	app.Post(sessionCookiePath+"/password-reset", func(c fiber.Ctx) error {
		if c.Get(auth.CSRFHeader) == "" {
			return fiber.NewError(fiber.StatusForbidden, "missing "+auth.CSRFHeader+" header")
		}
		var in struct {
			Token    string `json:"token"`
			Password string `json:"password"`
		}
		if err := c.Bind().Body(&in); err != nil {
			return fiber.NewError(fiber.StatusBadRequest, "invalid JSON body")
		}
		if err := allow(c, perIP, sitecache.ClientKey(c, d.TrustedProxies)); err != nil {
			return err
		}
		err := d.Auth.ResetPassword(c.Context(), in.Token, in.Password)
		if errors.Is(err, auth.ErrInvalidResetToken) {
			return fiber.NewError(fiber.StatusBadRequest, "this reset link is invalid or has expired")
		}
		if err != nil {
			return err
		}
		return c.SendStatus(fiber.StatusNoContent)
	})
}

func registerSessionRoutes(adm fiber.Router, d Deps) {
	adm.Get("/session", func(c fiber.Ctx) error {
		u, _ := auth.UserFromContext(c)
		return c.JSON(fiber.Map{"data": u})
	})
	adm.Delete("/session", func(c fiber.Ctx) error {
		if sess, ok := auth.SessionFromContext(c); ok {
			if err := d.Auth.DeleteSession(c.Context(), sess.ID); err != nil {
				return err
			}
		}
		setSessionCookie(c, d, "", time.Unix(0, 0))
		return c.SendStatus(fiber.StatusNoContent)
	})
}

func allow(c fiber.Ctx, l *auth.RateLimiter, key string) error {
	ok, wait := l.Allow(key)
	if ok {
		return nil
	}
	c.Set(fiber.HeaderRetryAfter, strconv.Itoa(int(math.Ceil(wait.Seconds()))))
	return fiber.NewError(fiber.StatusTooManyRequests, "too many attempts, try again later")
}

// A TLS-terminating proxy hands the API plain HTTP, so an https SITE_URL marks
// the cookie Secure even when this hop is not.
func setSessionCookie(c fiber.Ctx, d Deps, value string, expires time.Time) {
	c.Cookie(&fiber.Cookie{
		Name:     auth.SessionCookieName,
		Value:    value,
		Path:     sessionCookiePath,
		Expires:  expires,
		HTTPOnly: true,
		Secure:   c.Scheme() == "https" || strings.HasPrefix(d.SiteURL, "https://"),
		SameSite: fiber.CookieSameSiteLaxMode,
	})
}
