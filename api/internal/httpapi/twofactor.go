package httpapi

import (
	"errors"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/sitecache"
)

func registerTwoFactorRoutes(app *fiber.App, d Deps) {
	perUser := auth.NewRateLimiter(10, 15*time.Minute)
	base := "/api/v1/admin/security/two-factor"

	app.Get(base, func(c fiber.Ctx) error {
		u, _, err := twoFactorUser(c, d)
		if err != nil {
			return err
		}
		status, err := d.Auth.TwoFactorStatus(c.Context(), u.ID)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, status)
	})
	app.Post(base, func(c fiber.Ctx) error {
		u, cookieAuth, err := twoFactorUser(c, d)
		if err != nil {
			return err
		}
		if cookieAuth && c.Get(auth.CSRFHeader) == "" {
			return fiber.NewError(fiber.StatusForbidden, "missing "+auth.CSRFHeader+" header")
		}
		type enrollmentInput struct {
			Password string `json:"password"`
		}
		in, err := bindBody[enrollmentInput](c)
		if err != nil {
			return err
		}
		if in.Password == "" {
			return auth.ValidationError{Msg: "password is required", Field: "password"}
		}
		if err := allowReauthentication(c, d, perUser, u.ID); err != nil {
			return err
		}
		ok, err := d.Auth.VerifyPassword(c.Context(), u.ID, in.Password, loginMetadata(c, d))
		if err != nil {
			return err
		}
		if !ok {
			return fiber.NewError(fiber.StatusUnauthorized, "invalid password")
		}
		perUser.Reset(u.ID.String())
		enrollment, err := d.Auth.StartTwoFactorEnrollment(c.Context(), u.ID)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, enrollment)
	})
	app.Post(base+"/verify", func(c fiber.Ctx) error {
		u, cookieAuth, err := twoFactorUser(c, d)
		if err != nil {
			return err
		}
		if cookieAuth && c.Get(auth.CSRFHeader) == "" {
			return fiber.NewError(fiber.StatusForbidden, "missing "+auth.CSRFHeader+" header")
		}
		type verificationInput struct {
			Code string `json:"code"`
		}
		in, err := bindBody[verificationInput](c)
		if err != nil {
			return err
		}
		if err := allow(c, rateLimit(perUser, u.ID.String())); err != nil {
			return err
		}
		if err := d.Auth.CompleteTwoFactorEnrollment(c.Context(), u.ID, in.Code); errors.Is(err, auth.ErrInvalidTwoFactorCode) {
			return fiber.NewError(fiber.StatusUnauthorized, "invalid two-step verification code")
		} else if err != nil {
			return err
		}
		perUser.Reset(u.ID.String())
		return c.SendStatus(fiber.StatusNoContent)
	})
	app.Post(base+"/recovery-codes", func(c fiber.Ctx) error {
		u, cookieAuth, err := twoFactorUser(c, d)
		if err != nil {
			return err
		}
		if cookieAuth && c.Get(auth.CSRFHeader) == "" {
			return fiber.NewError(fiber.StatusForbidden, "missing "+auth.CSRFHeader+" header")
		}
		if err := requireTwoFactorProof(c, d, u.ID, perUser); err != nil {
			return err
		}
		codes, err := d.Auth.RegenerateRecoveryCodes(c.Context(), u.ID)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, fiber.Map{"recovery_codes": codes})
	})
	app.Delete(base, func(c fiber.Ctx) error {
		u, cookieAuth, err := twoFactorUser(c, d)
		if err != nil {
			return err
		}
		if cookieAuth && c.Get(auth.CSRFHeader) == "" {
			return fiber.NewError(fiber.StatusForbidden, "missing "+auth.CSRFHeader+" header")
		}
		if err := requireTwoFactorProof(c, d, u.ID, perUser); err != nil {
			return err
		}
		if err := d.Auth.DisableTwoFactor(c.Context(), u.ID); err != nil {
			return err
		}
		return c.SendStatus(fiber.StatusNoContent)
	})
}

func allowReauthentication(c fiber.Ctx, d Deps, perUser *auth.RateLimiter, userID uuid.UUID) error {
	if err := allow(c, rateLimit(perUser, userID.String())); err != nil {
		return err
	}
	failures, err := d.Auth.CountFailedTwoFactorAttempts(c.Context(), userID, twoFactorAttemptWindow)
	if err != nil {
		return err
	}
	if failures >= 10 {
		return tooManyTwoFactorAttempts(c)
	}
	return nil
}

// loginMetadata is the client address, rate-limit client key and user agent
// recorded with a sign-in attempt.
func loginMetadata(c fiber.Ctx, d Deps) auth.LoginMetadata {
	return auth.LoginMetadata{
		IPAddress: sitecache.ClientIP(c, d.TrustedProxies),
		ClientKey: sitecache.ClientKey(c, d.TrustedProxies),
		UserAgent: c.Get(fiber.HeaderUserAgent),
	}
}

func requireTwoFactorProof(c fiber.Ctx, d Deps, userID uuid.UUID, perUser *auth.RateLimiter) error {
	type proofInput struct {
		Password string `json:"password"`
		Code     string `json:"code"`
	}
	in, err := bindBody[proofInput](c)
	if err != nil {
		return err
	}
	if (in.Password == "") == (in.Code == "") {
		return auth.ValidationError{Msg: "provide exactly one of password or code", Field: "password"}
	}
	if err := allowReauthentication(c, d, perUser, userID); err != nil {
		return err
	}
	meta := loginMetadata(c, d)
	if in.Password != "" {
		ok, err := d.Auth.VerifyPassword(c.Context(), userID, in.Password, meta)
		if err != nil {
			return err
		}
		if !ok {
			return fiber.NewError(fiber.StatusUnauthorized, "invalid password")
		}
		perUser.Reset(userID.String())
		return nil
	}
	if err := d.Auth.ConsumeTwoFactorCode(c.Context(), userID, in.Code, meta); errors.Is(err, auth.ErrInvalidTwoFactorCode) {
		return fiber.NewError(fiber.StatusUnauthorized, "invalid two-step verification code")
	} else if err != nil {
		return err
	}
	perUser.Reset(userID.String())
	return nil
}

// twoFactorUser authenticates a browser session cookie, including a
// pending-enrollment session so a role-required user can finish setup.
func twoFactorUser(c fiber.Ctx, d Deps) (*auth.User, bool, error) {
	if c.Get(fiber.HeaderAuthorization) != "" {
		return nil, false, fiber.NewError(fiber.StatusForbidden, "a browser session cookie is required")
	}
	cookie := c.Cookies(auth.SessionCookieName)
	if cookie == "" {
		return nil, false, fiber.NewError(fiber.StatusUnauthorized, "unauthorized")
	}
	u, sess, err := d.Auth.ResolveSession(c.Context(), cookie)
	if err == nil {
		if sess.Impersonation != nil && !auth.SafeMethod(c.Method()) {
			return nil, false, errViewingAs
		}
		return u, true, nil
	}
	if !errors.Is(err, auth.ErrInvalidToken) {
		return nil, false, err
	}
	u, sess, err = d.Auth.ResolvePendingSecondFactor(c.Context(), cookie)
	if err == nil && sess.SecondFactorState == "pending_enrollment" {
		return u, true, nil
	}
	if err != nil && !errors.Is(err, auth.ErrInvalidToken) {
		return nil, false, err
	}
	return nil, false, fiber.NewError(fiber.StatusUnauthorized, "unauthorized")
}
