package httpapi

import (
	"errors"
	"net/url"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/logging"
)

func registerUserRoutes(adm fiber.Router, d Deps) {
	type roleInput struct {
		Role string `json:"role"`
	}
	// Anyone signed in may search people, for example to pick a reviewer;
	// only user managers see emails, deactivated users and activity.
	adm.Get("/users", auth.RequireAny(auth.CapUsersManage, auth.CapEntriesRead), func(c fiber.Ctx) error {
		limit, offset, err := listPage(c)
		if err != nil {
			return err
		}
		f := auth.UserFilter{Q: c.Query("q"), Role: c.Query("role"), Status: c.Query("status"), SecondStep: c.Query("second_step"), Limit: limit, Offset: offset}
		if raw := c.Query("can_edit_entries"); raw != "" {
			canEdit, err := strconv.ParseBool(raw)
			if err != nil {
				return auth.ValidationError{Msg: "can_edit_entries must be true or false", Field: "can_edit_entries"}
			}
			f.CanEditEntries = &canEdit
		}
		u, _ := auth.UserFromContext(c)
		if !u.Has(auth.CapUsersManage) {
			people, total, err := d.Auth.SearchPeople(c.Context(), f)
			if err != nil {
				return err
			}
			return c.JSON(fiber.Map{"data": people, "total": total})
		}
		if u.Scopes != nil && f.SecondStep != "" {
			return fiber.NewError(fiber.StatusForbidden, "scoped tokens cannot filter by second_step")
		}
		users, total, err := d.Auth.ListDirectory(c.Context(), f)
		if err != nil {
			return err
		}
		for i := range users {
			hideSecondStep(c, &users[i])
		}
		return c.JSON(fiber.Map{"data": users, "total": total})
	})
	adm.Post("/users", auth.Require(auth.CapUsersManage), refuseScopedToken, requireSecondStep(d), idempotentCreate(d), func(c fiber.Ctx) error {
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
		noteAudit(c, auditNote{ObjectID: u.ID.String(), ObjectName: u.Name})
		return sendData(c, fiber.StatusCreated, u)
	})
	adm.Put("/users/:id/role", auth.Require(auth.CapUsersManage), refuseScopedToken, requireSecondStep(d), func(c fiber.Ctx) error {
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
		noteAudit(c, auditNote{ObjectID: u.ID.String(), ObjectName: u.Name})
		return sendData(c, fiber.StatusOK, u)
	})
	adm.Patch("/users/:id", auth.Require(auth.CapUsersManage), refuseScopedToken, requireSecondStep(d), func(c fiber.Ctx) error {
		type userChange struct {
			Role       *string `json:"role"`
			CanPublish *bool   `json:"can_publish"`
		}
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		in, err := bindBody[userChange](c)
		if err != nil {
			return err
		}
		change := auth.UserChange{CanPublish: in.CanPublish}
		if in.Role != nil {
			role, err := auth.ParseRole(*in.Role)
			if err != nil {
				return err
			}
			change.Role = &role
		}
		u, err := d.Auth.UpdateUser(c.Context(), id, change)
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: u.ID.String(), ObjectName: u.Name})
		return sendData(c, fiber.StatusOK, u)
	})
	adm.Post("/users/:id/deactivate", auth.Require(auth.CapUsersManage), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		u, err := d.Auth.DeactivateUser(c.Context(), id)
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: u.ID.String(), ObjectName: u.Name})
		hideSecondStep(c, &u)
		return sendData(c, fiber.StatusOK, u)
	})
	adm.Post("/users/:id/reactivate", auth.Require(auth.CapUsersManage), refuseScopedToken, requireSecondStep(d), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		u, err := d.Auth.ReactivateUser(c.Context(), id)
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: u.ID.String(), ObjectName: u.Name})
		return sendData(c, fiber.StatusOK, u)
	})
	adm.Post("/users/:id/password-reset", auth.Require(auth.CapUsersManage), requireSecondStep(d), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		err = d.Auth.SendPasswordReset(c.Context(), id)
		if errors.Is(err, auth.ErrEmailDeliveryUnavailable) {
			return fiber.NewError(fiber.StatusServiceUnavailable, "password reset email is unavailable: email delivery is not configured")
		}
		if err != nil {
			return err
		}
		return c.SendStatus(fiber.StatusAccepted)
	})
	adm.Post("/users/:id/two-factor-reminder", auth.Require(auth.CapUsersManage), func(c fiber.Ctx) error {
		// The answer says whether the user has a second step (see hideSecondStep).
		if u, _ := auth.UserFromContext(c); u.Scopes != nil {
			return fiber.NewError(fiber.StatusForbidden, "scoped tokens cannot send two-step reminders")
		}
		if !d.TwoFactorEnabled {
			return fiber.NewError(fiber.StatusNotFound, "not found")
		}
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		err = d.Auth.SendTwoFactorReminder(c.Context(), id)
		if errors.Is(err, auth.ErrEmailDeliveryUnavailable) {
			return fiber.NewError(fiber.StatusServiceUnavailable, "the reminder is unavailable: email delivery is not configured")
		}
		if soon, ok := errors.AsType[auth.ReminderTooSoonError](err); ok {
			return refuseRateLimited(c, soon.RetryAfter, soon.Error())
		}
		if err != nil {
			return err
		}
		return c.SendStatus(fiber.StatusAccepted)
	})
	adm.Delete("/users/:id/two-factor", auth.Require(auth.CapUsersManage), refuseScopedToken, requireSecondStep(d), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		// A token must not be able to test the password of the account it belongs to.
		actor, err := sessionCookieUser(c)
		if err != nil {
			return err
		}
		type resetInput struct {
			Password string `json:"password"`
		}
		var in resetInput
		if len(c.Body()) != 0 {
			if in, err = bindBody[resetInput](c); err != nil {
				return err
			}
		}
		if in.Password == "" {
			return auth.ValidationError{Msg: "password is required", Field: "password"}
		}
		if err := verifyCurrentPassword(c, d, actor.ID, in.Password); err != nil {
			return err
		}
		if actor.ID == id {
			sess, _ := auth.SessionFromContext(c)
			err = d.Auth.ResetUnreadableTwoFactor(c.Context(), id, sess.ID)
		} else {
			err = d.Auth.ResetTwoFactor(c.Context(), id)
		}
		if err != nil {
			return err
		}
		if actor.ID != id {
			d.LivePreviews.ForgetUserExcept(id, uuid.Nil)
		}
		logging.FromContext(c.Context()).InfoContext(c.Context(), "two-step verification reset", "event", "auth.two_factor_reset",
			"administrator_id", actor.ID, "target_id", id)
		return c.SendStatus(fiber.StatusNoContent)
	})
	adm.Delete("/users/:id", auth.Require(auth.CapUsersManage), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		name, err := d.Auth.DeleteUser(c.Context(), id)
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: id.String(), ObjectName: name})
		return c.SendStatus(fiber.StatusNoContent)
	})

	adm.Get("/users/tokens", auth.Require(auth.CapTokensManageAny), func(c fiber.Ctx) error {
		limit, offset, err := listPage(c)
		if err != nil {
			return err
		}
		tokens, err := d.Auth.ListAllTokens(c.Context(), limit, offset)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, tokens)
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

// hideSecondStep leaves has_second_step out of an answer to a scoped token.
func hideSecondStep(c fiber.Ctx, user *auth.DirectoryUser) {
	if u, _ := auth.UserFromContext(c); u.Scopes != nil {
		user.HasSecondStep = nil
	}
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
		// A client id is any text, so the admin sends it percent-encoded.
		clientID, err := url.PathUnescape(c.Params("clientID"))
		if err != nil {
			return fiber.NewError(fiber.StatusBadRequest, "invalid client id")
		}
		if err := d.Auth.RevokeOAuthGrant(c.Context(), u.ID, clientID); err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: clientID})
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
	adm.Post("/tokens", auth.Require(auth.CapTokensManageOwn), requireSecondStep(d), idempotentCreate(d), func(c fiber.Ctx) error {
		type tokenInput struct {
			Name      string           `json:"name"`
			ExpiresAt *time.Time       `json:"expires_at"`
			Access    auth.TokenAccess `json:"access"`
			Scopes    []string         `json:"scopes"`
		}
		var in tokenInput
		if len(c.Body()) != 0 {
			var err error
			if in, err = bindBody[tokenInput](c); err != nil {
				return err
			}
		}
		u, err := unscopedUser(c)
		if err != nil {
			return err
		}
		plaintext, tok, err := d.Auth.IssueToken(c.Context(), u.ID, requestCredential(c), auth.NewToken{
			Name: in.Name, ExpiresAt: in.ExpiresAt, Access: in.Access, Scopes: in.Scopes,
		})
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: tok.ID.String(), ObjectName: tok.Name})
		return sendData(c, fiber.StatusCreated, createdToken{Token: tok, Plaintext: plaintext})
	})
	adm.Patch("/tokens/:id", auth.Require(auth.CapTokensManageOwn), func(c fiber.Ctx) error {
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
		u, _ := auth.UserFromContext(c)
		tok, err := d.Auth.RenameToken(c.Context(), u.ID, id, in.Name)
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: tok.ID.String(), ObjectName: tok.Name})
		return sendData(c, fiber.StatusOK, tok)
	})
	adm.Post("/tokens/:id/rotate", auth.Require(auth.CapTokensManageOwn), requireSecondStep(d), idempotentCreate(d), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		u, err := unscopedUser(c)
		if err != nil {
			return err
		}
		plaintext, tok, err := d.Auth.RotateToken(c.Context(), u.ID, id)
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: tok.ID.String(), ObjectName: tok.Name})
		return sendData(c, fiber.StatusCreated, createdToken{Token: tok, Plaintext: plaintext})
	})
	adm.Delete("/tokens/:id", auth.Require(auth.CapTokensManageOwn), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		tok, err := d.Auth.RevokeToken(c.Context(), u.ID, id)
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: tok.ID.String(), ObjectName: tok.Name})
		return c.SendStatus(fiber.StatusNoContent)
	})
}

// unscopedUser returns the caller for a route that hands out a token secret.
// A scoped token could otherwise obtain a token with more than its own scopes.
// requestCredential is the session or API token that authenticated c.
func requestCredential(c fiber.Ctx) auth.Credential {
	if sess, ok := auth.SessionFromContext(c); ok && sess != nil {
		return auth.Credential{SessionID: sess.ID}
	}
	if tok, ok := auth.TokenFromContext(c); ok && tok != nil {
		return auth.Credential{TokenID: tok.ID}
	}
	return auth.Credential{}
}

func unscopedUser(c fiber.Ctx) (*auth.User, error) {
	u, _ := auth.UserFromContext(c)
	if u.Scopes != nil {
		return nil, fiber.NewError(fiber.StatusForbidden, "scoped tokens cannot create or replace tokens")
	}
	return u, nil
}

// refuseScopedToken guards the routes that give someone an account or a role.
// Whoever holds a token limited to users:manage could otherwise make an
// administrator for themselves, with every permission and no expiry.
func refuseScopedToken(c fiber.Ctx) error {
	if u, _ := auth.UserFromContext(c); u.Scopes != nil {
		return fiber.NewError(fiber.StatusForbidden, "scoped tokens cannot give people accounts or roles")
	}
	return c.Next()
}

// refuseScopedSettings guards the routes that decide how people sign in, where
// reset mail bounces to, what it says and which addresses get mail again after it
// came back. They protect every account and not only what the token's scopes cover.
func refuseScopedSettings(c fiber.Ctx) error {
	if u, _ := auth.UserFromContext(c); u.Scopes != nil {
		return fiber.NewError(fiber.StatusForbidden, "scoped tokens cannot change sign-in settings, the mail sender, mail texts or marked addresses")
	}
	return c.Next()
}
