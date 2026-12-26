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
// created: passkey registration is deliberately browser-session-only, and also
// open to a sign-in that has to set up its first second step.
func registerPasskeyRoutes(app *fiber.App, d Deps) {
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
		// The choices travel beside the browser's credential. An error here is
		// left alone because FinishPasskeyLogin reads the same body and refuses it.
		var in struct {
			KeepSignedIn bool `json:"keep_signed_in"`
			TrustBrowser bool `json:"trust_browser"`
			SecondStep   bool `json:"second_step"`
		}
		_ = json.Unmarshal(c.Body(), &in)
		var waiting *auth.User
		meta := loginMetadata(c, d)
		if in.SecondStep {
			var sess *auth.Session
			var err error
			if waiting, sess, err = d.Auth.ResolvePendingSecondFactor(c.Context(), c.Cookies(auth.SessionCookieName)); err != nil {
				return err
			}
			meta.WaitingSession = sess.ID
		}
		meta.KeepSignedIn, meta.TrustBrowser = in.KeepSignedIn, in.TrustBrowser
		userID, passkeyID, err := d.Auth.FinishPasskeyLogin(c.Context(), c.Body(), meta)
		if errors.Is(err, auth.ErrPasskeyLoginLimited) {
			return tooManyTwoFactorAttempts(c)
		}
		if err != nil {
			return passkeyHTTPError(err)
		}
		if waiting != nil && waiting.ID != userID {
			if err := d.Auth.RecordRefusedPasskey(c.Context(), waiting.ID, meta); err != nil {
				return err
			}
			return fiber.NewError(fiber.StatusUnauthorized, "this passkey belongs to another account")
		}
		d.Reauth.Reset(userID.String())
		result, err := d.Auth.CompletePasskeyLogin(c.Context(), userID, passkeyID, meta)
		if err != nil {
			return passkeyHTTPError(err)
		}
		setSessionCookie(c, d, result.SessionToken, result.ExpiresAt)
		auth.SetTrustedBrowserCookie(c, result, secureSessionCookie(c, d))
		auth.ExpireLegacySessionCookie(c, secureSessionCookie(c, d))
		if result.SecondFactor != "" {
			return sendSecondStep(c, result)
		}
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
		u, sess, err := twoFactorUser(c, d)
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
		u, sess, err := twoFactorUser(c, d)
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
		u, sess, err := passkeyUser(c, d)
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
		if err := d.Auth.DeletePasskey(c.Context(), u.ID, id, sess.ID); err != nil {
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
	sendRenewedSession(c, d, sess)
	if !typedBy(c, u, sess) {
		return nil, nil, errUserChanged
	}
	if sess.Impersonation != nil && !auth.SafeMethod(c.Method()) {
		return nil, nil, errViewingAs
	}
	return u, sess, nil
}

// sendRenewedSession sends the cookie of a session whose token was renewed. These
// routes run without the session middleware, and the old token soon ends.
func sendRenewedSession(c fiber.Ctx, d Deps, sess *auth.Session) {
	if sess.RefreshedToken == "" {
		return
	}
	setSessionCookie(c, d, sess.RefreshedToken, sess.ExpiresAt)
	auth.ExpireLegacySessionCookie(c, secureSessionCookie(c, d))
}

func passkeyHTTPError(err error) error {
	switch {
	case errors.Is(err, auth.ErrPasskeyChallenge):
		return fiber.NewError(fiber.StatusUnauthorized, "passkey challenge invalid, used or expired")
	case errors.Is(err, auth.ErrPasskeyVerification), errors.Is(err, auth.ErrPasskeyCloned), errors.Is(err, auth.ErrInvalidCredentials):
		return fiber.NewError(fiber.StatusUnauthorized, "passkey verification failed")
	case errors.Is(err, auth.ErrPasskeyNeedsPassword):
		return fiber.NewError(fiber.StatusUnauthorized, "your password changed: sign in with the new password first, then use your passkey")
	case errors.Is(err, auth.ErrPasskeyDuplicate):
		return fiber.NewError(fiber.StatusConflict, "passkey already registered")
	case errors.Is(err, auth.ErrPasskeyLimit):
		return fiber.NewError(fiber.StatusConflict, "passkey limit reached")
	case errors.Is(err, auth.ErrPasskeysUnavailable):
		return fiber.NewError(fiber.StatusNotFound, "not found")
	case errors.Is(err, auth.ErrInvalidToken):
		return fiber.NewError(fiber.StatusUnauthorized, "unauthorized")
	}
	return err
}
