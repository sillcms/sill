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
		type loginInput struct {
			Email    string `json:"email"`
			Password string `json:"password"`
		}
		in, err := bindBody[loginInput](c)
		if err != nil {
			return err
		}
		email := strings.ToLower(strings.TrimSpace(in.Email))
		ip := rateLimit(perIP, sitecache.ClientKey(c, d.TrustedProxies))
		if !ip.decision.Allowed {
			return allow(c, ip)
		}
		if err := allow(c, ip, rateLimit(perEmail, email)); err != nil {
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
		return sendData(c, fiber.StatusOK, u)
	})

	app.Post(sessionCookiePath+"/password-reset", func(c fiber.Ctx) error {
		if c.Get(auth.CSRFHeader) == "" {
			return fiber.NewError(fiber.StatusForbidden, "missing "+auth.CSRFHeader+" header")
		}
		type resetInput struct {
			Token    string `json:"token"`
			Password string `json:"password"`
		}
		in, err := bindBody[resetInput](c)
		if err != nil {
			return err
		}
		if err := allow(c, rateLimit(perIP, sitecache.ClientKey(c, d.TrustedProxies))); err != nil {
			return err
		}
		err = d.Auth.ResetPassword(c.Context(), in.Token, in.Password)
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
		return sendData(c, fiber.StatusOK, u)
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

type rateLimitState struct {
	max      int
	decision auth.RateLimitDecision
}

func rateLimit(l *auth.RateLimiter, key string) rateLimitState {
	return rateLimitState{max: l.Max, decision: l.Decide(key)}
}

func allow(c fiber.Ctx, checks ...rateLimitState) error {
	report := checks[0]
	blocked := -1
	for i, check := range checks {
		if check.decision.Remaining < report.decision.Remaining ||
			(check.decision.Remaining == report.decision.Remaining && check.max < report.max) {
			report = check
		}
		if !check.decision.Allowed {
			blocked = i
		}
	}
	c.Set("RateLimit-Limit", strconv.Itoa(report.max))
	c.Set("RateLimit-Remaining", strconv.Itoa(report.decision.Remaining))
	c.Set("RateLimit-Reset", strconv.Itoa(int(math.Ceil(report.decision.ResetAfter.Seconds()))))
	if blocked == -1 {
		return nil
	}
	c.Set(fiber.HeaderRetryAfter, strconv.Itoa(int(math.Ceil(checks[blocked].decision.RetryAfter.Seconds()))))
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
