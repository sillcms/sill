package httpapi

import (
	"errors"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
)

// registerOIDCIdentityRoutes serves only the caller's own connected accounts.
// Connecting and removing one are browser-session acts with the same fresh
// proof as the other sign-in methods.
func registerOIDCIdentityRoutes(adm fiber.Router, d Deps) {
	own := auth.Require(auth.CapPreferencesManageOwn)
	base := "/session/identities"

	adm.Get(base, own, func(c fiber.Ctx) error {
		u, _, err := connectedAccountUser(c)
		if err != nil {
			return err
		}
		accounts, err := d.Auth.ListConnectedAccounts(c.Context(), u.ID)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, accounts)
	})

	adm.Post(base, own, func(c fiber.Ctx) error {
		u, sess, err := connectedAccountUser(c)
		if err != nil {
			return err
		}
		if d.Auth.OIDCProviderName() == "" {
			return fiber.ErrNotFound
		}
		if err := requireTwoFactorProof(c, d, u.ID, sess); err != nil {
			return err
		}
		start, err := d.Auth.StartOIDCConnect(c.Context(), u.ID, sess.ID)
		if err != nil {
			return connectedAccountHTTPError(err)
		}
		setOIDCBindingCookie(c, d, start.Binding)
		return sendData(c, fiber.StatusOK, fiber.Map{"url": start.URL})
	})

	adm.Delete(base+"/:id", own, func(c fiber.Ctx) error {
		u, sess, err := connectedAccountUser(c)
		if err != nil {
			return err
		}
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		if err := requireTwoFactorProof(c, d, u.ID, sess); err != nil {
			return err
		}
		account, err := d.Auth.DisconnectConnectedAccount(c.Context(), u.ID, id, sess.ID)
		if err != nil {
			return connectedAccountHTTPError(err)
		}
		noteAudit(c, auditNote{ObjectID: account.ID.String(), ObjectName: account.Email})
		return c.SendStatus(fiber.StatusNoContent)
	})
}

func connectedAccountUser(c fiber.Ctx) (*auth.User, *auth.Session, error) {
	u, err := sessionCookieUser(c)
	if err != nil {
		return nil, nil, err
	}
	sess, _ := auth.SessionFromContext(c)
	if sess.Impersonation != nil {
		return nil, nil, errViewingAs
	}
	return u, sess, nil
}

func connectedAccountHTTPError(err error) error {
	switch {
	case errors.Is(err, auth.ErrOIDCDisabled):
		return fiber.ErrNotFound
	case errors.Is(err, auth.ErrInvalidToken):
		return fiber.NewError(fiber.StatusUnauthorized, "unauthorized")
	}
	return err
}
