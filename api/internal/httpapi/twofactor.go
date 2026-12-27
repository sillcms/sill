package httpapi

import (
	"bytes"
	"encoding/json"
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
		if err := requirePasswordProof(c, d, u.ID, sess); err != nil {
			return err
		}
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
		if err := requireTwoFactorProof(c, d, u.ID, sess); err != nil {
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
		if err := requireTwoFactorProof(c, d, u.ID, sess); err != nil {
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

const trustedSecondProofDetail = "enter a current authenticator code or use a passkey"

type twoFactorProofInput struct {
	Password string          `json:"password"`
	Code     string          `json:"code"`
	Passkey  json.RawMessage `json:"passkey"`
}

func hasPasskeyProof(raw json.RawMessage) bool {
	return len(raw) != 0 && !bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

// requireTwoFactorProof keeps the password-or-code proof every sensitive
// two-step change has. A session the trusted browser signed in skipped that
// step, so there the password comes first and a code or a passkey follows.
func requireTwoFactorProof(c fiber.Ctx, d Deps, userID uuid.UUID, sess *auth.Session) error {
	in, err := bindBody[twoFactorProofInput](c)
	if err != nil {
		return err
	}
	passkey := hasPasskeyProof(in.Passkey)
	if sess.Method != "trusted_browser" {
		if passkey || (in.Password == "") == (in.Code == "") {
			return auth.ValidationError{Msg: "provide exactly one of password or code", Field: "password"}
		}
		if in.Password != "" {
			return verifyCurrentPassword(c, d, userID, in.Password)
		}
		return verifyCodeProof(c, d, userID, in.Code)
	}
	return verifyTrustedProof(c, d, userID, in)
}

// requirePasswordProof asks for the password before a change to the methods a
// person signs in with. A session from a trusted browser proves both steps.
func requirePasswordProof(c fiber.Ctx, d Deps, userID uuid.UUID, sess *auth.Session) error {
	in, err := bindBody[twoFactorProofInput](c)
	if err != nil {
		return err
	}
	return verifyPasswordProof(c, d, userID, sess, in)
}

func verifyPasswordProof(c fiber.Ctx, d Deps, userID uuid.UUID, sess *auth.Session, in twoFactorProofInput) error {
	if sess.Method == "trusted_browser" {
		return verifyTrustedProof(c, d, userID, in)
	}
	if in.Password == "" || in.Code != "" || hasPasskeyProof(in.Passkey) {
		return auth.ValidationError{Msg: "password is required", Field: "password"}
	}
	return verifyCurrentPassword(c, d, userID, in.Password)
}

// verifyTrustedProof checks the password and then a code or a passkey. Someone who
// has neither any more proves themselves with the password alone, as at sign-in.
func verifyTrustedProof(c fiber.Ctx, d Deps, userID uuid.UUID, in twoFactorProofInput) error {
	passkey := hasPasskeyProof(in.Passkey)
	if in.Password == "" {
		return auth.ValidationError{Msg: "password is required", Field: "password"}
	}
	if in.Code != "" && passkey {
		return auth.ValidationError{Msg: "provide exactly one of code or passkey", Field: "code"}
	}
	if err := allowReauthentication(c, d, userID); err != nil {
		return err
	}
	if err := checkCurrentPassword(c, d, userID, in.Password); err != nil {
		return err
	}
	var err error
	switch {
	case in.Code != "":
		err = checkCodeProof(c, d, userID, in.Code)
	case passkey:
		err = checkPasskeyProof(c, d, userID, in.Passkey)
	default:
		var can bool
		if can, err = d.Auth.CanProveSecondStep(c.Context(), userID); err == nil && can {
			err = fiber.NewError(fiber.StatusUnauthorized, trustedSecondProofDetail)
		}
	}
	if err != nil {
		return err
	}
	d.Reauth.Reset(userID.String())
	return nil
}

func verifyCodeProof(c fiber.Ctx, d Deps, userID uuid.UUID, code string) error {
	if err := allowReauthentication(c, d, userID); err != nil {
		return err
	}
	if err := checkCodeProof(c, d, userID, code); err != nil {
		return err
	}
	d.Reauth.Reset(userID.String())
	return nil
}

func checkCodeProof(c fiber.Ctx, d Deps, userID uuid.UUID, code string) error {
	meta := loginMetadata(c, d)
	if err := d.Auth.ConsumeTwoFactorCode(c.Context(), userID, code, meta); errors.Is(err, auth.ErrInvalidTwoFactorCode) {
		return fiber.NewError(fiber.StatusUnauthorized, "invalid two-step verification code")
	} else if err != nil {
		return err
	}
	return nil
}

func checkPasskeyProof(c fiber.Ctx, d Deps, userID uuid.UUID, proof json.RawMessage) error {
	meta := loginMetadata(c, d)
	owner, _, err := d.Auth.FinishPasskeyLogin(c.Context(), proof, meta)
	if errors.Is(err, auth.ErrPasskeyLoginLimited) {
		return tooManyTwoFactorAttempts(c)
	}
	if err != nil {
		return passkeyHTTPError(err)
	}
	if owner != userID {
		if err := d.Auth.RecordRefusedPasskey(c.Context(), userID, meta); err != nil {
			return err
		}
		return fiber.NewError(fiber.StatusUnauthorized, "this passkey belongs to another account")
	}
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
		noteAudit(c, auditNote{Actor: u})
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
		noteAudit(c, auditNote{Actor: u})
		return u, sess, nil
	}
	if err != nil && !errors.Is(err, auth.ErrInvalidToken) {
		return nil, nil, err
	}
	return nil, nil, fiber.NewError(fiber.StatusUnauthorized, "unauthorized")
}
