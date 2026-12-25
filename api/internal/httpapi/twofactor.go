package httpapi

import (
	"errors"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/sitecache"
)

func registerTwoFactorRoutes(app *fiber.App, d Deps) {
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
		u, sess, err := twoFactorUser(c, d)
		if err != nil {
			return err
		}
		if sess != nil && c.Get(auth.CSRFHeader) == "" {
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
		if err := allowReauthentication(c, d, u.ID); err != nil {
			return err
		}
		ok, err := d.Auth.VerifyPassword(c.Context(), u.ID, in.Password, loginMetadata(c, d))
		if err != nil {
			return err
		}
		if !ok {
			return fiber.NewError(fiber.StatusUnauthorized, "invalid password")
		}
		d.Reauth.Reset(u.ID.String())
		enrollment, err := d.Auth.StartTwoFactorEnrollment(c.Context(), u.ID)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, enrollment)
	})
	app.Post(base+"/verify", func(c fiber.Ctx) error {
		u, sess, err := twoFactorUser(c, d)
		if err != nil {
			return err
		}
		if sess != nil && c.Get(auth.CSRFHeader) == "" {
			return fiber.NewError(fiber.StatusForbidden, "missing "+auth.CSRFHeader+" header")
		}
		type verificationInput struct {
			Code string `json:"code"`
		}
		in, err := bindBody[verificationInput](c)
		if err != nil {
			return err
		}
		if err := allowReauthentication(c, d, u.ID); err != nil {
			return err
		}
		if err := d.Auth.CompleteTwoFactorEnrollment(c.Context(), u.ID, sess.ID, in.Code); errors.Is(err, auth.ErrInvalidTwoFactorCode) {
			return fiber.NewError(fiber.StatusUnauthorized, "invalid two-step verification code")
		} else if err != nil {
			return err
		}
		d.Reauth.Reset(u.ID.String())
		return c.SendStatus(fiber.StatusNoContent)
	})
	app.Post(base+"/recovery-codes", func(c fiber.Ctx) error {
		u, sess, err := twoFactorUser(c, d)
		if err != nil {
			return err
		}
		if sess != nil && c.Get(auth.CSRFHeader) == "" {
			return fiber.NewError(fiber.StatusForbidden, "missing "+auth.CSRFHeader+" header")
		}
		if err := requireTwoFactorProof(c, d, u.ID); err != nil {
			return err
		}
		codes, err := d.Auth.RegenerateRecoveryCodes(c.Context(), u.ID)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, fiber.Map{"recovery_codes": codes})
	})
	app.Delete(base, func(c fiber.Ctx) error {
		u, sess, err := twoFactorUser(c, d)
		if err != nil {
			return err
		}
		if sess != nil && c.Get(auth.CSRFHeader) == "" {
			return fiber.NewError(fiber.StatusForbidden, "missing "+auth.CSRFHeader+" header")
		}
		if err := requireTwoFactorProof(c, d, u.ID); err != nil {
			return err
		}
		if err := d.Auth.DisableTwoFactor(c.Context(), u.ID, sess.ID); err != nil {
			return err
		}
		return c.SendStatus(fiber.StatusNoContent)
	})
}

func allowReauthentication(c fiber.Ctx, d Deps, userID uuid.UUID) error {
	if err := allow(c, rateLimit(d.Reauth, userID.String())); err != nil {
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

func requireTwoFactorProof(c fiber.Ctx, d Deps, userID uuid.UUID) error {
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
	if in.Password != "" {
		return verifyCurrentPassword(c, d, userID, in.Password)
	}
	if err := allowReauthentication(c, d, userID); err != nil {
		return err
	}
	meta := loginMetadata(c, d)
	if err := d.Auth.ConsumeTwoFactorCode(c.Context(), userID, in.Code, meta); errors.Is(err, auth.ErrInvalidTwoFactorCode) {
		return fiber.NewError(fiber.StatusUnauthorized, "invalid two-step verification code")
	} else if err != nil {
		return err
	}
	d.Reauth.Reset(userID.String())
	return nil
}

// twoFactorUser authenticates a browser session cookie, including a
// pending-enrollment session so a role-required user can finish setup.
func twoFactorUser(c fiber.Ctx, d Deps) (*auth.User, *auth.Session, error) {
	if c.Get(fiber.HeaderAuthorization) != "" {
		return nil, nil, fiber.NewError(fiber.StatusForbidden, "a browser session cookie is required")
	}
	cookie := c.Cookies(auth.SessionCookieName)
	if cookie == "" {
		return nil, nil, fiber.NewError(fiber.StatusUnauthorized, "unauthorized")
	}
	u, sess, err := d.Auth.ResolveSession(c.Context(), cookie)
	if err == nil {
		sendRenewedSession(c, d, sess)
		if !typedBy(c, u, sess) {
			return nil, nil, errUserChanged
		}
		if sess.Impersonation != nil && !auth.SafeMethod(c.Method()) {
			return nil, nil, errViewingAs
		}
		return u, sess, nil
	}
	if !errors.Is(err, auth.ErrInvalidToken) {
		return nil, nil, err
	}
	u, sess, err = d.Auth.ResolvePendingSecondFactor(c.Context(), cookie)
	if err == nil && sess.SecondFactorState == "pending_enrollment" {
		if !typedBy(c, u, sess) {
			return nil, nil, errUserChanged
		}
		return u, sess, nil
	}
	if err != nil && !errors.Is(err, auth.ErrInvalidToken) {
		return nil, nil, err
	}
	return nil, nil, fiber.NewError(fiber.StatusUnauthorized, "unauthorized")
}
