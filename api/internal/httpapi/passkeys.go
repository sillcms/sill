package httpapi

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
	"gocms/api/internal/sitecache"
)

// registerPasskeyRoutes must run before the authenticated admin group is
// created: passkey registration is deliberately browser-session-only.
func registerPasskeyRoutes(app *fiber.App, d Deps) {
	perUser := auth.NewRateLimiter(10, 15*time.Minute)
	perIP := auth.NewRateLimiter(20, 15*time.Minute)
	base := "/api/v1/admin/security/passkeys"

	app.Post("/api/v1/admin/session/passkey/begin", func(c fiber.Ctx) error {
		if !d.PasskeysEnabled {
			return fiber.NewError(fiber.StatusNotFound, "not found")
		}
		ip := rateLimit(perIP, sitecache.ClientKey(c, d.TrustedProxies))
		if err := allow(c, ip); err != nil {
			return err
		}
		assertion, err := d.Auth.BeginPasskeyLogin(c.Context())
		if err != nil {
			return passkeyHTTPError(err)
		}
		return sendData(c, fiber.StatusOK, assertion)
	})

	app.Post("/api/v1/admin/session/passkey/finish", func(c fiber.Ctx) error {
		if !d.PasskeysEnabled {
			return fiber.NewError(fiber.StatusNotFound, "not found")
		}
		if c.Get(auth.CSRFHeader) == "" {
			return fiber.NewError(fiber.StatusForbidden, "missing "+auth.CSRFHeader+" header")
		}
		ip := rateLimit(perIP, sitecache.ClientKey(c, d.TrustedProxies))
		if err := allow(c, ip); err != nil {
			return err
		}
		if len(c.Body()) == 0 {
			return auth.ValidationError{Msg: "credential is required", Field: "credential"}
		}
		userID, passkeyID, err := d.Auth.FinishPasskeyLogin(c.Context(), c.Body(), loginMetadata(c, d))
		if errors.Is(err, auth.ErrPasskeyLoginLimited) {
			return tooManyTwoFactorAttempts(c)
		}
		if err != nil {
			return passkeyHTTPError(err)
		}
		perUser.Reset(userID.String())
		result, err := d.Auth.CompletePasskeyLogin(c.Context(), userID, passkeyID, loginMetadata(c, d))
		if err != nil {
			return passkeyHTTPError(err)
		}
		setSessionCookie(c, d, result.SessionToken, result.ExpiresAt)
		auth.ExpireLegacySessionCookie(c, secureSessionCookie(c, d))
		return sendData(c, fiber.StatusOK, result.User)
	})

	app.Get(base, func(c fiber.Ctx) error {
		if !d.PasskeysEnabled {
			return fiber.NewError(fiber.StatusNotFound, "not found")
		}
		u, _, err := passkeyUser(c, d)
		if err != nil {
			return err
		}
		passkeys, err := d.Auth.ListPasskeys(c.Context(), u.ID)
		if err != nil {
			return passkeyHTTPError(err)
		}
		return sendData(c, fiber.StatusOK, passkeys)
	})

	app.Post(base+"/register/begin", func(c fiber.Ctx) error {
		if !d.PasskeysEnabled {
			return fiber.NewError(fiber.StatusNotFound, "not found")
		}
		u, sess, err := passkeyUser(c, d)
		if err != nil {
			return err
		}
		if c.Get(auth.CSRFHeader) == "" {
			return fiber.NewError(fiber.StatusForbidden, "missing "+auth.CSRFHeader+" header")
		}
		type beginInput struct {
			Password string `json:"password"`
		}
		in, err := bindBody[beginInput](c)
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
		creation, err := d.Auth.BeginPasskeyRegistration(c.Context(), u.ID, sess.ID)
		if err != nil {
			return passkeyHTTPError(err)
		}
		return sendData(c, fiber.StatusOK, creation)
	})

	app.Post(base+"/register/finish", func(c fiber.Ctx) error {
		if !d.PasskeysEnabled {
			return fiber.NewError(fiber.StatusNotFound, "not found")
		}
		u, sess, err := passkeyUser(c, d)
		if err != nil {
			return err
		}
		if c.Get(auth.CSRFHeader) == "" {
			return fiber.NewError(fiber.StatusForbidden, "missing "+auth.CSRFHeader+" header")
		}
		type finishInput struct {
			Name       string          `json:"name"`
			Credential json.RawMessage `json:"credential"`
		}
		in, err := bindBody[finishInput](c)
		if err != nil {
			return err
		}
		if len(in.Credential) == 0 {
			return auth.ValidationError{Msg: "credential is required", Field: "credential"}
		}
		passkey, err := d.Auth.FinishPasskeyRegistration(c.Context(), u.ID, sess.ID, in.Name, in.Credential)
		if err != nil {
			return passkeyHTTPError(err)
		}
		return sendData(c, fiber.StatusCreated, passkey)
	})

	app.Patch(base+"/:id", func(c fiber.Ctx) error {
		if !d.PasskeysEnabled {
			return fiber.NewError(fiber.StatusNotFound, "not found")
		}
		u, _, err := passkeyUser(c, d)
		if err != nil {
			return err
		}
		if c.Get(auth.CSRFHeader) == "" {
			return fiber.NewError(fiber.StatusForbidden, "missing "+auth.CSRFHeader+" header")
		}
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		type renameInput struct {
			Name string `json:"name"`
		}
		in, err := bindBody[renameInput](c)
		if err != nil {
			return err
		}
		passkey, err := d.Auth.RenamePasskey(c.Context(), u.ID, id, in.Name)
		if err != nil {
			return passkeyHTTPError(err)
		}
		return sendData(c, fiber.StatusOK, passkey)
	})

	app.Delete(base+"/:id", func(c fiber.Ctx) error {
		if !d.PasskeysEnabled {
			return fiber.NewError(fiber.StatusNotFound, "not found")
		}
		u, _, err := passkeyUser(c, d)
		if err != nil {
			return err
		}
		if c.Get(auth.CSRFHeader) == "" {
			return fiber.NewError(fiber.StatusForbidden, "missing "+auth.CSRFHeader+" header")
		}
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		type deleteInput struct {
			Password string `json:"password"`
		}
		in, err := bindBody[deleteInput](c)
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
		if err := d.Auth.DeletePasskey(c.Context(), u.ID, id); err != nil {
			return passkeyHTTPError(err)
		}
		return c.SendStatus(fiber.StatusNoContent)
	})
}

// passkeyUser authenticates only the browser session cookie. Bearer API and
// OAuth tokens cannot bootstrap a credential that later bypasses them.
func passkeyUser(c fiber.Ctx, d Deps) (*auth.User, *auth.Session, error) {
	if c.Get(fiber.HeaderAuthorization) != "" {
		return nil, nil, fiber.NewError(fiber.StatusForbidden, "a browser session cookie is required")
	}
	cookie := c.Cookies(auth.SessionCookieName)
	if cookie == "" {
		return nil, nil, fiber.NewError(fiber.StatusUnauthorized, "unauthorized")
	}
	u, sess, err := d.Auth.ResolveSession(c.Context(), cookie)
	if errors.Is(err, auth.ErrInvalidToken) {
		return nil, nil, fiber.NewError(fiber.StatusUnauthorized, "unauthorized")
	}
	if err != nil {
		return nil, nil, err
	}
	if sess.RefreshedToken != "" {
		setSessionCookie(c, d, sess.RefreshedToken, sess.ExpiresAt)
		auth.ExpireLegacySessionCookie(c, secureSessionCookie(c, d))
	}
	if sess.Impersonation != nil && !auth.SafeMethod(c.Method()) {
		return nil, nil, errViewingAs
	}
	return u, sess, nil
}

func passkeyHTTPError(err error) error {
	switch {
	case errors.Is(err, auth.ErrPasskeyChallenge):
		return fiber.NewError(fiber.StatusUnauthorized, "passkey challenge invalid, used or expired")
	case errors.Is(err, auth.ErrPasskeyVerification), errors.Is(err, auth.ErrPasskeyCloned), errors.Is(err, auth.ErrInvalidCredentials):
		return fiber.NewError(fiber.StatusUnauthorized, "passkey verification failed")
	case errors.Is(err, auth.ErrPasskeyDuplicate):
		return fiber.NewError(fiber.StatusConflict, "passkey already registered")
	case errors.Is(err, auth.ErrPasskeyLimit):
		return fiber.NewError(fiber.StatusConflict, "passkey limit reached")
	case errors.Is(err, auth.ErrPasskeysUnavailable):
		return fiber.NewError(fiber.StatusNotFound, "not found")
	}
	return err
}
