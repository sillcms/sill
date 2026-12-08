package httpapi

import (
	"time"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
)

func registerUserRoutes(adm fiber.Router, d Deps) {
	type roleInput struct {
		Role string `json:"role"`
	}
	adm.Get("/users", auth.Require(auth.CapUsersManage), func(c fiber.Ctx) error {
		limit, offset, err := listPage(c)
		if err != nil {
			return err
		}
		users, err := d.Auth.ListUsers(c.Context(), limit, offset)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, users)
	})
	adm.Post("/users", auth.Require(auth.CapUsersManage), idempotentCreate(d), func(c fiber.Ctx) error {
		type userInput struct {
			Email string `json:"email"`
			Name  string `json:"name"`
			Role  string `json:"role"`
		}
		in, err := bindBody[userInput](c)
		if err != nil {
			return err
		}
		role, err := auth.ParseRole(in.Role)
		if err != nil {
			return err
		}
		u, err := d.Auth.CreateUser(c.Context(), in.Email, in.Name, role)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusCreated, u)
	})
	adm.Put("/users/:id/role", auth.Require(auth.CapUsersManage), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		in, err := bindBody[roleInput](c)
		if err != nil {
			return err
		}
		role, err := auth.ParseRole(in.Role)
		if err != nil {
			return err
		}
		u, err := d.Auth.UpdateUserRole(c.Context(), id, role)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, u)
	})
	adm.Delete("/users/:id", auth.Require(auth.CapUsersManage), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		if err := d.Auth.DeleteUser(c.Context(), id); err != nil {
			return err
		}
		return c.SendStatus(fiber.StatusNoContent)
	})

	adm.Get("/users/:id/tokens", auth.Require(auth.CapTokensManageAny), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		tokens, err := d.Auth.ListTokens(c.Context(), id)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, tokens)
	})
	adm.Delete("/users/:id/tokens", auth.Require(auth.CapTokensManageAny), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		if err := d.Auth.RevokeAllTokens(c.Context(), id); err != nil {
			return err
		}
		return c.SendStatus(fiber.StatusNoContent)
	})
}

type createdToken struct {
	auth.Token
	Plaintext string `json:"token"`
}

func registerTokenRoutes(adm fiber.Router, d Deps) {
	adm.Get("/oauth/grants", auth.Require(auth.CapTokensManageOwn), func(c fiber.Ctx) error {
		u, _ := auth.UserFromContext(c)
		grants, err := d.Auth.ListOAuthGrants(c.Context(), u.ID)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, grants)
	})
	adm.Delete("/oauth/grants/:clientID", auth.Require(auth.CapTokensManageOwn), func(c fiber.Ctx) error {
		u, _ := auth.UserFromContext(c)
		if err := d.Auth.RevokeOAuthGrant(c.Context(), u.ID, c.Params("clientID")); err != nil {
			return err
		}
		return c.SendStatus(fiber.StatusNoContent)
	})
	adm.Get("/tokens", auth.Require(auth.CapTokensManageOwn), func(c fiber.Ctx) error {
		u, _ := auth.UserFromContext(c)
		tokens, err := d.Auth.ListTokens(c.Context(), u.ID)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, tokens)
	})
	adm.Post("/tokens", auth.Require(auth.CapTokensManageOwn), idempotentCreate(d), func(c fiber.Ctx) error {
		type tokenInput struct {
			Name      string     `json:"name"`
			ExpiresAt *time.Time `json:"expires_at"`
		}
		var in tokenInput
		if len(c.Body()) != 0 {
			var err error
			if in, err = bindBody[tokenInput](c); err != nil {
				return err
			}
		}
		u, _ := auth.UserFromContext(c)
		if u.Scopes != nil {
			return fiber.NewError(fiber.StatusForbidden, "OAuth tokens cannot create personal tokens")
		}
		plaintext, tok, err := d.Auth.CreateToken(c.Context(), u.ID, in.Name, in.ExpiresAt)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusCreated, createdToken{Token: tok, Plaintext: plaintext})
	})
	adm.Delete("/tokens/:id", auth.Require(auth.CapTokensManageOwn), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		if err := d.Auth.RevokeToken(c.Context(), u.ID, id); err != nil {
			return err
		}
		return c.SendStatus(fiber.StatusNoContent)
	})
}
