package httpapi

import (
	"errors"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
)

var errSecondStepRequired = errors.New("second step proof is required")

// secondStepMissing refuses lasting-access changes from a browser that signed
// in with the password alone until this session proves its second step. API
// tokens and sessions that already used the second step at sign-in never reach
// the extra query.
func secondStepMissing(c fiber.Ctx, d Deps) error {
	sess, ok := auth.SessionFromContext(c)
	if !ok || sess.Method != "trusted_browser" {
		return nil
	}
	if sess.Impersonation != nil {
		return errViewingAs
	}
	u, ok := auth.UserFromContext(c)
	if !ok {
		return fiber.NewError(fiber.StatusUnauthorized, "unauthorized")
	}
	fresh, err := d.Auth.HasSecondStepProof(c.Context(), sess.ID, u.ID)
	if err != nil {
		return err
	}
	if !fresh {
		return errSecondStepRequired
	}
	return nil
}

func requireSecondStep(d Deps) fiber.Handler {
	return func(c fiber.Ctx) error {
		if err := secondStepMissing(c, d); err != nil {
			return err
		}
		return c.Next()
	}
}

func registerSecondStepProofRoute(adm fiber.Router, d Deps) {
	// For a client that is about to follow a link, where it can't read the 403.
	adm.Get("/session/proof", requireSecondStep(d), func(c fiber.Ctx) error {
		if _, err := sessionCookieUser(c); err != nil {
			return err
		}
		return c.SendStatus(fiber.StatusNoContent)
	})
	adm.Post("/session/proof", func(c fiber.Ctx) error {
		u, err := sessionCookieUser(c)
		if err != nil {
			return err
		}
		sess, _ := auth.SessionFromContext(c)
		in, err := bindBody[twoFactorProofInput](c)
		if err != nil {
			return err
		}
		if err := verifyTrustedProof(c, d, u.ID, in); err != nil {
			return err
		}
		if err := d.Auth.MarkSecondStepProof(c.Context(), sess.ID, u.ID); err != nil {
			return err
		}
		return c.SendStatus(fiber.StatusNoContent)
	})
}
