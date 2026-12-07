package auth

import (
	"errors"
	"strings"

	"github.com/gofiber/fiber/v3"
)

const (
	userLocalsKey  = "auth.user"
	tokenLocalsKey = "auth.token"
)

// Middleware resolves Authorization: Bearer cms_... to a user and stores the
// user and token metadata in c.Locals.
func Middleware(store *Store) fiber.Handler {
	return func(c fiber.Ctx) error {
		plaintext, ok := strings.CutPrefix(c.Get(fiber.HeaderAuthorization), "Bearer ")
		if !ok {
			return fiber.NewError(fiber.StatusUnauthorized, "unauthorized")
		}
		u, tok, err := store.ResolveToken(c.Context(), plaintext)
		if errors.Is(err, ErrInvalidToken) {
			return fiber.NewError(fiber.StatusUnauthorized, "unauthorized")
		}
		if err != nil {
			return err
		}
		c.Locals(userLocalsKey, u)
		c.Locals(tokenLocalsKey, tok)
		return c.Next()
	}
}

func UserFromContext(c fiber.Ctx) (*User, bool) {
	u, ok := c.Locals(userLocalsKey).(*User)
	return u, ok && u != nil
}

func TokenFromContext(c fiber.Ctx) (*Token, bool) {
	tok, ok := c.Locals(tokenLocalsKey).(*Token)
	return tok, ok && tok != nil
}

// Require allows the request through only when the authenticated user's role
// has the capability.
func Require(capability Capability) fiber.Handler {
	return func(c fiber.Ctx) error {
		u, ok := UserFromContext(c)
		if !ok {
			return fiber.NewError(fiber.StatusUnauthorized, "unauthorized")
		}
		if !u.Has(capability) {
			return fiber.NewError(fiber.StatusForbidden, "forbidden")
		}
		return c.Next()
	}
}
