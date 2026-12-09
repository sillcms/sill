package httpapi

import (
	"errors"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/sitecache"
)

const twoFactorAttemptWindow = 15 * time.Minute

// registerLoginRoutes must run before the authenticated admin group is
// created: that group's middleware would otherwise answer these paths with 401.
func registerLoginRoutes(app *fiber.App, d Deps) {
	perIP := auth.NewRateLimiter(20, 15*time.Minute)
	perEmail := auth.NewRateLimiter(10, 15*time.Minute)
	perTwoFactor := auth.NewRateLimiter(10, twoFactorAttemptWindow)

	app.Post("/api/v1/admin/session", func(c fiber.Ctx) error {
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
		result, err := d.Auth.Login(c.Context(), email, in.Password, auth.LoginMetadata{
			IPAddress: sitecache.ClientIP(c, d.TrustedProxies),
			UserAgent: c.Get(fiber.HeaderUserAgent),
		})
		if errors.Is(err, auth.ErrInvalidCredentials) {
			return fiber.NewError(fiber.StatusUnauthorized, "invalid email or password")
		}
		if err != nil {
			return err
		}
		perEmail.Reset(email)
		setSessionCookie(c, d, result.SessionToken, result.ExpiresAt)
		auth.ExpireLegacySessionCookie(c, secureSessionCookie(c, d))
		if result.SecondFactor != "" {
			return sendData(c, fiber.StatusAccepted, fiber.Map{
				"two_factor_required": true,
				"setup_required":      result.SecondFactor == auth.SecondFactorEnrollment,
			})
		}
		return sendData(c, fiber.StatusOK, result.User)
	})

	if d.TwoFactorEnabled {
		app.Post("/api/v1/admin/session/two-factor", func(c fiber.Ctx) error {
			if c.Get(auth.CSRFHeader) == "" {
				return fiber.NewError(fiber.StatusForbidden, "missing "+auth.CSRFHeader+" header")
			}
			type verificationInput struct {
				Code         string `json:"code"`
				RecoveryCode string `json:"recovery_code"`
			}
			in, err := bindBody[verificationInput](c)
			if err != nil {
				return err
			}
			if (in.Code == "") == (in.RecoveryCode == "") {
				return auth.ValidationError{Msg: "provide exactly one of code or recovery_code", Field: "code"}
			}
			ip := rateLimit(perIP, sitecache.ClientKey(c, d.TrustedProxies))
			if !ip.decision.Allowed {
				return allow(c, ip)
			}
			cookie := c.Cookies(auth.SessionCookieName)
			if cookie == "" {
				return fiber.NewError(fiber.StatusUnauthorized, "unauthorized")
			}
			u, _, err := d.Auth.ResolvePendingSecondFactor(c.Context(), cookie)
			if errors.Is(err, auth.ErrInvalidToken) {
				return fiber.NewError(fiber.StatusUnauthorized, "unauthorized")
			}
			if err != nil {
				return err
			}
			userKey := u.ID.String()
			if err := allow(c, ip, rateLimit(perTwoFactor, userKey)); err != nil {
				return err
			}
			failures, err := d.Auth.CountFailedTwoFactorAttempts(c.Context(), u.ID, twoFactorAttemptWindow)
			if err != nil {
				return err
			}
			if failures >= 10 {
				return tooManyTwoFactorAttempts(c)
			}
			code := in.Code
			recovery := false
			if in.RecoveryCode != "" {
				code = in.RecoveryCode
				recovery = true
			}
			result, err := d.Auth.CompleteTwoFactorLogin(c.Context(), cookie, code, recovery, auth.LoginMetadata{
				IPAddress: sitecache.ClientIP(c, d.TrustedProxies),
				UserAgent: c.Get(fiber.HeaderUserAgent),
			})
			if errors.Is(err, auth.ErrInvalidTwoFactorCode) {
				return fiber.NewError(fiber.StatusUnauthorized, "invalid two-step verification code")
			}
			if err != nil {
				return err
			}
			perTwoFactor.Reset(userKey)
			setSessionCookie(c, d, result.SessionToken, result.ExpiresAt)
			auth.ExpireLegacySessionCookie(c, secureSessionCookie(c, d))
			return sendData(c, fiber.StatusOK, result.User)
		})
	}

	app.Get("/api/v1/admin/password-reset/requirements", func(c fiber.Ctx) error {
		policy, err := d.Auth.GetPasswordPolicy(c.Context())
		if err != nil {
			return err
		}
		type requirements struct {
			MinLength int `json:"min_length"`
			MaxLength int `json:"max_length"`
		}
		return sendData(c, fiber.StatusOK, requirements{MinLength: policy.MinLength, MaxLength: auth.MaxPasswordLength})
	})

	app.Post("/api/v1/admin/password-reset", func(c fiber.Ctx) error {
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

// refuseOAuthToken keeps OAuth and scoped API tokens off routes that no scope covers.
func refuseOAuthToken(c fiber.Ctx) error {
	if u, ok := auth.UserFromContext(c); ok && u.Scopes != nil {
		return fiber.NewError(fiber.StatusForbidden, "scoped tokens cannot use this route")
	}
	return c.Next()
}

func registerSessionRoutes(adm fiber.Router, d Deps) {
	adm.Get("/session", func(c fiber.Ctx) error {
		u, _ := auth.UserFromContext(c)
		p, err := d.Auth.Profile(c.Context(), u.ID)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, p)
	})
	adm.Delete("/session", refuseOAuthToken, func(c fiber.Ctx) error {
		if sess, ok := auth.SessionFromContext(c); ok {
			if err := d.Auth.DeleteSession(c.Context(), sess.ID); err != nil {
				return err
			}
		}
		setSessionCookie(c, d, "", time.Unix(0, 0))
		auth.ExpireLegacySessionCookie(c, secureSessionCookie(c, d))
		return c.SendStatus(fiber.StatusNoContent)
	})
	adm.Get("/sessions", refuseOAuthToken, func(c fiber.Ctx) error {
		u, _ := auth.UserFromContext(c)
		var currentID uuid.UUID
		if sess, ok := auth.SessionFromContext(c); ok {
			currentID = sess.ID
		}
		limit, offset, err := listPage(c)
		if err != nil {
			return err
		}
		sessions, err := d.Auth.ListSessions(c.Context(), u.ID, currentID, limit, offset)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, sessions)
	})
	adm.Delete("/sessions", refuseOAuthToken, func(c fiber.Ctx) error {
		u, _ := auth.UserFromContext(c)
		sess, ok := auth.SessionFromContext(c)
		if !ok {
			return fiber.NewError(fiber.StatusBadRequest, "a session cookie is required to sign out other sessions")
		}
		if err := d.Auth.RevokeOtherSessions(c.Context(), u.ID, sess.ID); err != nil {
			return err
		}
		return c.SendStatus(fiber.StatusNoContent)
	})
	adm.Delete("/sessions/:id", refuseOAuthToken, func(c fiber.Ctx) error {
		u, _ := auth.UserFromContext(c)
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		if err := d.Auth.RevokeSession(c.Context(), u.ID, id); err != nil {
			return err
		}
		return c.SendStatus(fiber.StatusNoContent)
	})
	adm.Get("/login-history", refuseOAuthToken, func(c fiber.Ctx) error {
		u, _ := auth.UserFromContext(c)
		limit, offset, err := listPage(c)
		if err != nil {
			return err
		}
		history, err := d.Auth.ListLoginHistory(c.Context(), u.ID, limit, offset)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, history)
	})
	adm.Get("/security/session-policy", auth.Require(auth.CapSettingsManage), func(c fiber.Ctx) error {
		policy, err := d.Auth.GetSessionPolicy(c.Context())
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, policy)
	})
	adm.Put("/security/session-policy", auth.Require(auth.CapSettingsManage), func(c fiber.Ctx) error {
		type policyInput struct {
			IdleTimeoutSeconds      int `json:"idle_timeout_seconds"`
			AbsoluteLifetimeSeconds int `json:"absolute_lifetime_seconds"`
		}
		in, err := bindBody[policyInput](c)
		if err != nil {
			return err
		}
		policy, err := d.Auth.PutSessionPolicy(c.Context(), in.IdleTimeoutSeconds, in.AbsoluteLifetimeSeconds)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, policy)
	})
	adm.Get("/security/two-factor-policy", auth.Require(auth.CapSettingsManage), func(c fiber.Ctx) error {
		policy, err := d.Auth.GetTwoFactorPolicy(c.Context())
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, policy)
	})
	adm.Put("/security/two-factor-policy", auth.Require(auth.CapSettingsManage), func(c fiber.Ctx) error {
		if !d.TwoFactorEnabled {
			return fiber.NewError(fiber.StatusNotFound, "not found")
		}
		type policyInput struct {
			RequiredRoles []string `json:"required_roles"`
		}
		in, err := bindBody[policyInput](c)
		if err != nil {
			return err
		}
		roles := make([]auth.Role, 0, len(in.RequiredRoles))
		for _, text := range in.RequiredRoles {
			role, err := auth.ParseRole(text)
			if err != nil {
				return err
			}
			roles = append(roles, role)
		}
		policy, err := d.Auth.PutTwoFactorPolicy(c.Context(), roles)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, policy)
	})
	adm.Get("/security/password-policy", auth.Require(auth.CapSettingsManage), func(c fiber.Ctx) error {
		policy, err := d.Auth.GetPasswordPolicy(c.Context())
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, policy)
	})
	adm.Put("/security/password-policy", auth.Require(auth.CapSettingsManage), func(c fiber.Ctx) error {
		type policyInput struct {
			MinLength   int  `json:"min_length"`
			BreachCheck bool `json:"breach_check"`
		}
		in, err := bindBody[policyInput](c)
		if err != nil {
			return err
		}
		policy, err := d.Auth.PutPasswordPolicy(c.Context(), in.MinLength, in.BreachCheck)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, policy)
	})
}

func tooManyTwoFactorAttempts(c fiber.Ctx) error {
	c.Set("RateLimit-Limit", "10")
	c.Set("RateLimit-Remaining", "0")
	c.Set("RateLimit-Reset", strconv.Itoa(int(twoFactorAttemptWindow.Seconds())))
	c.Set(fiber.HeaderRetryAfter, strconv.Itoa(int(twoFactorAttemptWindow.Seconds())))
	return fiber.NewError(fiber.StatusTooManyRequests, "too many attempts, try again later")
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
	auth.SetSessionCookie(c, value, expires, secureSessionCookie(c, d))
}

func secureSessionCookie(c fiber.Ctx, d Deps) bool {
	return c.Scheme() == "https" || strings.HasPrefix(d.SiteURL, "https://")
}
