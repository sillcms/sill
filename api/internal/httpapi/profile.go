package httpapi

import (
	"errors"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/sitecache"
)

// registerEmailChangeConfirmRoute must run before the authenticated admin
// group is created: the link may be opened in a browser that is signed out.
func registerEmailChangeConfirmRoute(app *fiber.App, d Deps) {
	perIP := auth.NewRateLimiter(20, 15*time.Minute)
	app.Post("/api/v1/admin/email-change/confirm", func(c fiber.Ctx) error {
		if c.Get(auth.CSRFHeader) == "" {
			return fiber.NewError(fiber.StatusForbidden, "missing "+auth.CSRFHeader+" header")
		}
		type confirmInput struct {
			Token string `json:"token"`
		}
		in, err := bindBody[confirmInput](c)
		if err != nil {
			return err
		}
		if err := allow(c, rateLimit(perIP, sitecache.ClientKey(c, d.TrustedProxies))); err != nil {
			return err
		}
		u, err := d.Auth.ConfirmEmailChange(c.Context(), in.Token)
		switch {
		case errors.Is(err, auth.ErrInvalidEmailChangeToken):
			return fiber.NewError(fiber.StatusBadRequest, "this confirmation link is invalid")
		case errors.Is(err, auth.ErrExpiredEmailChangeToken):
			return fiber.NewError(fiber.StatusGone, "this confirmation link has expired")
		case errors.Is(err, auth.ErrEmailManaged):
			return fiber.NewError(fiber.StatusForbidden, "email is managed by your sign-in provider")
		case err != nil:
			return err
		}
		return sendData(c, fiber.StatusOK, u)
	})
}

func registerProfileRoutes(adm fiber.Router, d Deps) {
	// Shared by request and resend: each sends mail to an address the caller chose.
	perUserMail := auth.NewRateLimiter(5, time.Hour)

	adm.Patch("/session", func(c fiber.Ctx) error {
		u, err := profileUser(c)
		if err != nil {
			return err
		}
		in, err := bindBody[auth.ProfileInput](c)
		if err != nil {
			return err
		}
		p, err := d.Auth.UpdateProfile(c.Context(), u.ID, in)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, p)
	})
	adm.Put("/session/avatar", func(c fiber.Ctx) error {
		u, err := profileUser(c)
		if err != nil {
			return err
		}
		type avatarInput struct {
			MediaID uuid.UUID `json:"media_id"`
		}
		in, err := bindBody[avatarInput](c)
		if err != nil {
			return err
		}
		p, err := d.Auth.SetAvatar(c.Context(), u.ID, in.MediaID)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, p)
	})
	adm.Delete("/session/avatar", func(c fiber.Ctx) error {
		u, err := profileUser(c)
		if err != nil {
			return err
		}
		p, err := d.Auth.ClearAvatar(c.Context(), u.ID)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, p)
	})
	adm.Delete("/session/account", requireSecondStep(d), func(c fiber.Ctx) error {
		u, err := sessionCookieUser(c)
		if err != nil {
			return err
		}
		type leaveInput struct {
			CurrentPassword string `json:"current_password"`
		}
		in, err := bindBody[leaveInput](c)
		if err != nil {
			return err
		}
		if err := verifyCurrentPassword(c, d, u.ID, in.CurrentPassword); err != nil {
			return err
		}
		name, err := d.Auth.DeleteUser(c.Context(), u.ID)
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: u.ID.String(), ObjectName: name})
		setSessionCookie(c, d, "", time.Unix(0, 0))
		auth.ExpireLegacySessionCookie(c, secureSessionCookie(c, d))
		return c.SendStatus(fiber.StatusNoContent)
	})

	adm.Get("/session/email-change", refuseOAuthToken, func(c fiber.Ctx) error {
		u, _ := auth.UserFromContext(c)
		change, err := d.Auth.PendingEmailChange(c.Context(), u.ID)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, change)
	})
	adm.Post("/session/email-change", requireSecondStep(d), func(c fiber.Ctx) error {
		u, err := sessionCookieUser(c)
		if err != nil {
			return err
		}
		type changeInput struct {
			NewEmail        string `json:"new_email"`
			CurrentPassword string `json:"current_password"`
		}
		in, err := bindBody[changeInput](c)
		if err != nil {
			return err
		}
		if err := allow(c, rateLimit(perUserMail, u.ID.String())); err != nil {
			return err
		}
		if err := d.Auth.EmailChangeAvailable(c.Context(), u.ID); err != nil {
			return emailDeliveryError(err)
		}
		if err := verifyCurrentPassword(c, d, u.ID, in.CurrentPassword); err != nil {
			return err
		}
		change, err := d.Auth.RequestEmailChange(c.Context(), u.ID, requestCredential(c), in.NewEmail)
		if err != nil {
			return emailDeliveryError(err)
		}
		return sendData(c, fiber.StatusAccepted, change)
	})
	adm.Post("/session/email-change/resend", func(c fiber.Ctx) error {
		u, err := sessionCookieUser(c)
		if err != nil {
			return err
		}
		if err := allow(c, rateLimit(perUserMail, u.ID.String())); err != nil {
			return err
		}
		change, err := d.Auth.ResendEmailChange(c.Context(), u.ID)
		if err != nil {
			return emailDeliveryError(err)
		}
		return sendData(c, fiber.StatusAccepted, change)
	})
	adm.Delete("/session/email-change", func(c fiber.Ctx) error {
		u, err := sessionCookieUser(c)
		if err != nil {
			return err
		}
		if err := d.Auth.CancelEmailChange(c.Context(), u.ID); err != nil {
			return err
		}
		return c.SendStatus(fiber.StatusNoContent)
	})
}

// verifyCurrentPassword is the reauthentication the two-step and passkey
// routes use: a per-user limit, the cutoff on failed proofs across replicas,
// and a reauth_password entry in the login history for each wrong password.
func verifyCurrentPassword(c fiber.Ctx, d Deps, userID uuid.UUID, password string) error {
	if err := allowReauthentication(c, d, userID); err != nil {
		return err
	}
	if err := checkCurrentPassword(c, d, userID, password); err != nil {
		return err
	}
	d.Reauth.Reset(userID.String())
	return nil
}

func checkCurrentPassword(c fiber.Ctx, d Deps, userID uuid.UUID, password string) error {
	if password == "" {
		return auth.ValidationError{Msg: "current_password is required", Field: "current_password"}
	}
	ok, err := d.Auth.VerifyPassword(c.Context(), userID, password, loginMetadata(c, d))
	if err != nil {
		return err
	}
	if !ok {
		return fiber.NewError(fiber.StatusUnauthorized, "invalid password")
	}
	return nil
}

func emailDeliveryError(err error) error {
	if errors.Is(err, auth.ErrEmailManaged) {
		return fiber.NewError(fiber.StatusForbidden, "email is managed by your sign-in provider")
	}
	if errors.Is(err, auth.ErrEmailDeliveryUnavailable) {
		return fiber.NewError(fiber.StatusServiceUnavailable, "email change is unavailable: email delivery is not configured")
	}
	return err
}

// profileUser returns the caller for a change to their own account. An agent
// signed in through OAuth acts with scoped capabilities and may not edit,
// re-address or delete the account behind it.
func profileUser(c fiber.Ctx) (*auth.User, error) {
	u, _ := auth.UserFromContext(c)
	if u.Scopes != nil {
		return nil, fiber.NewError(fiber.StatusForbidden, "scoped tokens cannot change the account")
	}
	return u, nil
}

// sessionCookieUser applies the passkey and two-step rule to the admin group:
// re-addressing or deleting the account needs a browser session, so neither a
// personal API token nor an OAuth token can do it. The group's middleware has
// already resolved the cookie; a Bearer header takes precedence over it there.
func sessionCookieUser(c fiber.Ctx) (*auth.User, error) {
	if _, ok := auth.SessionFromContext(c); !ok || c.Get(fiber.HeaderAuthorization) != "" {
		return nil, fiber.NewError(fiber.StatusForbidden, "a browser session cookie is required")
	}
	u, _ := auth.UserFromContext(c)
	return u, nil
}
