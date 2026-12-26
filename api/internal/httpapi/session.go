package httpapi

import (
	"errors"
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
			Email        string `json:"email"`
			Password     string `json:"password"`
			KeepSignedIn bool   `json:"keep_signed_in"`
		}
		in, err := bindBody[loginInput](c)
		if err != nil {
			return err
		}
		email := strings.ToLower(strings.TrimSpace(in.Email))
		client := sitecache.ClientKey(c, d.TrustedProxies)
		ip := rateLimit(perIP, client)
		if !ip.decision.Allowed {
			return allow(c, ip)
		}
		// Keyed by client as well as email, so a stranger's failed guesses do
		// not hold the account's owner back from another address.
		emailKey := email + " " + client
		if err := allow(c, ip, rateLimit(perEmail, emailKey)); err != nil {
			return err
		}
		meta := loginMetadata(c, d)
		meta.KeepSignedIn = in.KeepSignedIn
		meta.TrustedBrowser = c.Cookies(auth.TrustedBrowserCookieName)
		result, err := d.Auth.Login(c.Context(), email, in.Password, meta)
		if errors.Is(err, auth.ErrInvalidCredentials) {
			return fiber.NewError(fiber.StatusUnauthorized, "invalid email or password")
		}
		if errors.Is(err, auth.ErrAccountLocked) {
			return fiber.NewError(fiber.StatusTooManyRequests, "too many failed sign-ins, try again later")
		}
		if err != nil {
			return err
		}
		perEmail.Reset(emailKey)
		setSessionCookie(c, d, result.SessionToken, result.ExpiresAt)
		auth.ExpireLegacySessionCookie(c, secureSessionCookie(c, d))
		if result.SecondFactor != "" {
			return sendSecondStep(c, result)
		}
		return sendData(c, fiber.StatusOK, result.User)
	})

	if d.TwoFactorEnabled {
		app.Post("/api/v1/admin/session/two-factor", func(c fiber.Ctx) error {
			if c.Get(auth.CSRFHeader) == "" {
				return fiber.NewError(fiber.StatusForbidden, "missing "+auth.CSRFHeader+" header")
			}
			type verificationInput struct {
				Code               string `json:"code"`
				RecoveryCode       string `json:"recovery_code"`
				TrustBrowser       bool   `json:"trust_browser"`
				KeepSignedInChoice *bool  `json:"keep_signed_in"`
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
			meta := loginMetadata(c, d)
			meta.TrustBrowser = in.TrustBrowser
			meta.KeepSignedInChoice = in.KeepSignedInChoice
			result, err := d.Auth.CompleteTwoFactorLogin(c.Context(), cookie, code, recovery, meta)
			if errors.Is(err, auth.ErrInvalidTwoFactorCode) {
				return fiber.NewError(fiber.StatusUnauthorized, "invalid two-step verification code")
			}
			if err != nil {
				return err
			}
			perTwoFactor.Reset(userKey)
			setSessionCookie(c, d, result.SessionToken, result.ExpiresAt)
			auth.SetTrustedBrowserCookie(c, result, secureSessionCookie(c, d))
			auth.ExpireLegacySessionCookie(c, secureSessionCookie(c, d))
			if result.SecondFactor != "" {
				return sendSecondStep(c, result)
			}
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

	// Only the switch is public, because the sign-in page shows it as a
	// checkbox; the lifetimes stay with administrators.
	app.Get("/api/v1/admin/session/options", func(c fiber.Ctx) error {
		policy, err := d.Auth.GetSessionPolicy(c.Context())
		if err != nil {
			return err
		}
		type options struct {
			AllowKeepSignedIn bool `json:"allow_keep_signed_in"`
		}
		return sendData(c, fiber.StatusOK, options{AllowKeepSignedIn: policy.AllowKeepSignedIn})
	})

	resetPerIP := auth.NewRateLimiter(10, time.Hour)
	resetPerEmail := auth.NewRateLimiter(3, time.Hour)
	// The answer is 202 whether or not the email has an account, so the
	// route cannot be used to find out who has one.
	app.Post("/api/v1/admin/password-reset/request", func(c fiber.Ctx) error {
		if c.Get(auth.CSRFHeader) == "" {
			return fiber.NewError(fiber.StatusForbidden, "missing "+auth.CSRFHeader+" header")
		}
		type requestInput struct {
			Email string `json:"email"`
		}
		in, err := bindBody[requestInput](c)
		if err != nil {
			return err
		}
		email := strings.ToLower(strings.TrimSpace(in.Email))
		if email == "" {
			return auth.ValidationError{Msg: "email is required", Field: "email"}
		}
		ip := rateLimit(resetPerIP, sitecache.ClientKey(c, d.TrustedProxies))
		if !ip.decision.Allowed {
			return allow(c, ip)
		}
		if err := allow(c, ip, rateLimit(resetPerEmail, email)); err != nil {
			return err
		}
		err = d.Auth.RequestPasswordReset(c.Context(), email)
		if errors.Is(err, auth.ErrEmailDeliveryUnavailable) {
			return fiber.NewError(fiber.StatusServiceUnavailable, "password reset is unavailable: email delivery is not configured")
		}
		if err != nil {
			return err
		}
		return c.SendStatus(fiber.StatusAccepted)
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

// sendSecondStep answers a sign-in that still needs the second step.
func sendSecondStep(c fiber.Ctx, result auth.LoginResult) error {
	return sendData(c, fiber.StatusAccepted, fiber.Map{
		"two_factor_required":   true,
		"setup_required":        result.SecondFactor == auth.SecondFactorEnrollment,
		"method":                result.SecondFactorMethod,
		"can_trust_browser":     result.CanTrustBrowser,
		"can_use_recovery_code": result.CanUseRecoveryCode,
	})
}

// refuseOAuthToken keeps OAuth and scoped API tokens off routes that no scope covers.
func refuseOAuthToken(c fiber.Ctx) error {
	if u, ok := auth.UserFromContext(c); ok && u.Scopes != nil {
		return fiber.NewError(fiber.StatusForbidden, "scoped tokens cannot use this route")
	}
	return c.Next()
}

// registerSessionExpiryRoute mounts GET /api/v1/admin/session/expiry before
// the admin group, behind the passive session middleware: the admin asks it
// when to warn that an idle session ends, and asking must not keep it alive.
func registerSessionExpiryRoute(app *fiber.App, d Deps, secureCookie bool) {
	passiveAuth := auth.MiddlewareWithConfig(d.Auth, auth.MiddlewareConfig{SecureCookie: secureCookie, Passive: true})
	app.Get("/api/v1/admin/session/expiry", passiveAuth, func(c fiber.Ctx) error {
		sess, ok := auth.SessionFromContext(c)
		if !ok {
			return fiber.NewError(fiber.StatusNotFound, "only a browser session has an expiry")
		}
		ends, err := d.Auth.SessionEndsAt(c.Context(), sess.ID)
		if errors.Is(err, auth.ErrInvalidToken) {
			return fiber.NewError(fiber.StatusUnauthorized, "unauthorized")
		}
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, fiber.Map{"expires_at": ends})
	})
}

func registerSessionRoutes(adm fiber.Router, d Deps) {
	adm.Get("/session", func(c fiber.Ctx) error {
		u, _ := auth.UserFromContext(c)
		p, err := d.Auth.Profile(c.Context(), u.ID)
		if err != nil {
			return err
		}
		// Profile reloads the user and so loses a token's scopes; the caller in
		// context carries them. Both must allow publishing.
		p.CanPublish = p.CanPublish && (u.Has(auth.CapEntriesPublishAny) || u.Has(auth.CapEntriesPublishOwn))
		p.Capabilities = u.EffectiveCapabilities()
		p.EditsOwnPublished = u.EditsOwnPublished()
		if sess, ok := auth.SessionFromContext(c); ok {
			ends, err := d.Auth.ExtendSession(c.Context(), sess.ID)
			if errors.Is(err, auth.ErrInvalidToken) {
				return fiber.NewError(fiber.StatusUnauthorized, "unauthorized")
			}
			if err != nil {
				return err
			}
			p.SessionExpiresAt = &ends
			p.Impersonation = sess.Impersonation
		}
		if u.Scopes != nil {
			// A limited token has no need to know that a password alone opens
			// the account.
			p.TwoFactorDeadline = nil
		}
		if u.Scopes != nil || p.Impersonation != nil {
			p.PasswordChangedAt = nil
		}
		return sendData(c, fiber.StatusOK, p)
	})
	adm.Delete("/session", refuseOAuthToken, func(c fiber.Ctx) error {
		if sess, ok := auth.SessionFromContext(c); ok {
			if err := d.Auth.DeleteSession(c.Context(), sess.ID); err != nil {
				return err
			}
			if u, ok := auth.UserFromContext(c); ok {
				d.LivePreviews.ForgetSession(u.ID, sess.ID)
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
		d.LivePreviews.ForgetUserExcept(u.ID, sess.ID)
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
		d.LivePreviews.ForgetSession(u.ID, id)
		return c.SendStatus(fiber.StatusNoContent)
	})
	adm.Put("/session/password", requireSecondStep(d), func(c fiber.Ctx) error {
		u, err := sessionCookieUser(c)
		if err != nil {
			return err
		}
		sess, _ := auth.SessionFromContext(c)
		type changeInput struct {
			CurrentPassword string `json:"current_password"`
			NewPassword     string `json:"new_password"`
		}
		in, err := bindBody[changeInput](c)
		if err != nil {
			return err
		}
		if err := verifyCurrentPassword(c, d, u.ID, in.CurrentPassword); err != nil {
			return err
		}
		err = d.Auth.ChangePassword(c.Context(), u.ID, sess.ID, in.CurrentPassword, in.NewPassword)
		if errors.Is(err, auth.ErrInvalidCredentials) {
			return fiber.NewError(fiber.StatusUnauthorized, "invalid password")
		}
		if err != nil {
			return err
		}
		return c.SendStatus(fiber.StatusNoContent)
	})
	registerLoginHistoryRoutes(adm, d)
	registerTrustedBrowserRoutes(adm, d)
	perUserCheck := auth.NewRateLimiter(120, 15*time.Minute)
	adm.Post("/password-check", refuseOAuthToken, func(c fiber.Ctx) error {
		u, _ := auth.UserFromContext(c)
		type checkInput struct {
			Password string `json:"password"`
		}
		in, err := bindBody[checkInput](c)
		if err != nil {
			return err
		}
		if err := allow(c, rateLimit(perUserCheck, u.ID.String())); err != nil {
			return err
		}
		check, err := d.Auth.CheckPassword(c.Context(), in.Password, auth.PasswordOwner{Name: u.Name, Email: u.Email})
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, check)
	})
	adm.Get("/security/session-policy", auth.Require(auth.CapSettingsManage), func(c fiber.Ctx) error {
		policy, err := d.Auth.GetSessionPolicy(c.Context())
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, policy)
	})
	adm.Put("/security/session-policy", auth.Require(auth.CapSettingsManage), refuseScopedSettings, requireSecondStep(d), func(c fiber.Ctx) error {
		type policyInput struct {
			IdleTimeoutSeconds      int   `json:"idle_timeout_seconds"`
			AbsoluteLifetimeSeconds int   `json:"absolute_lifetime_seconds"`
			AllowKeepSignedIn       *bool `json:"allow_keep_signed_in"`
		}
		in, err := bindBody[policyInput](c)
		if err != nil {
			return err
		}
		policy, err := d.Auth.PutSessionPolicy(c.Context(), in.IdleTimeoutSeconds, in.AbsoluteLifetimeSeconds, in.AllowKeepSignedIn)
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
		// The count of a role with one person is about that person (see
		// hideSecondStep), and the rest tells what a stolen password still needs.
		if u, _ := auth.UserFromContext(c); u.Scopes != nil {
			policy.People = []auth.RoleSecondSteps{}
			policy.AllowedMethods, policy.AllowTrustedBrowsers = nil, nil
		}
		return sendData(c, fiber.StatusOK, policy)
	})
	adm.Put("/security/two-factor-policy", auth.Require(auth.CapSettingsManage), refuseScopedSettings, requireSecondStep(d), func(c fiber.Ctx) error {
		if !d.TwoFactorEnabled {
			return fiber.NewError(fiber.StatusNotFound, "not found")
		}
		type policyInput struct {
			RequiredRoles        []string `json:"required_roles"`
			GraceDays            *int     `json:"grace_days"`
			AllowedMethods       []string `json:"allowed_methods"`
			AllowTrustedBrowsers *bool    `json:"allow_trusted_browsers"`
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
		policy, err := d.Auth.PutTwoFactorPolicy(c.Context(), auth.TwoFactorPolicyInput{RequiredRoles: roles, GraceDays: in.GraceDays,
			AllowedMethods: in.AllowedMethods, AllowTrustedBrowsers: in.AllowTrustedBrowsers})
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, policy)
	})
	// Any signed-in user may read the summary, so a password form can say what
	// will be accepted; the full policy stays with administrators.
	adm.Get("/security/password-policy", func(c fiber.Ctx) error {
		policy, err := d.Auth.GetPasswordPolicy(c.Context())
		if err != nil {
			return err
		}
		if u, _ := auth.UserFromContext(c); !u.Has(auth.CapSettingsManage) {
			return sendData(c, fiber.StatusOK, policy.Summary())
		}
		return sendData(c, fiber.StatusOK, policy)
	})
	adm.Put("/security/password-policy", auth.Require(auth.CapSettingsManage), refuseScopedSettings, requireSecondStep(d), func(c fiber.Ctx) error {
		in, err := bindBody[auth.PasswordPolicyInput](c)
		if err != nil {
			return err
		}
		policy, err := d.Auth.PutPasswordPolicy(c.Context(), in)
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
	setRateLimitHeaders(c, report.max, report.decision)
	if blocked == -1 {
		return nil
	}
	return refuseRateLimited(c, checks[blocked].decision.RetryAfter, "too many attempts, try again later")
}

// A TLS-terminating proxy hands the API plain HTTP, so an https SITE_URL marks
// the cookie Secure even when this hop is not.
func setSessionCookie(c fiber.Ctx, d Deps, value string, expires time.Time) {
	auth.SetSessionCookie(c, value, expires, secureSessionCookie(c, d))
}

func secureSessionCookie(c fiber.Ctx, d Deps) bool {
	return c.Scheme() == "https" || strings.HasPrefix(d.SiteURL, "https://")
}
