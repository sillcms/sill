package httpapi

import (
	"context"
	"errors"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/auth"
	"gocms/api/internal/notifications"
	"gocms/api/internal/sitecache"
)

// inviteResponse is an invite with the link that was issued in this request,
// which is the only time a link is ever shown.
type inviteResponse struct {
	auth.Invite
	Link string `json:"link,omitempty"`
}

func registerInviteRoutes(adm fiber.Router, d Deps) {
	type lifetimeInput struct {
		ExpiresInDays *int `json:"expires_in_days"`
	}
	// bindLifetime accepts an empty body, which keeps the default lifetime.
	bindLifetime := func(c fiber.Ctx) (*int, error) {
		if len(c.Body()) == 0 {
			return nil, nil
		}
		in, err := bindBody[lifetimeInput](c)
		return in.ExpiresInDays, err
	}
	deliveryUnavailable := func(err error) error {
		if errors.Is(err, auth.ErrEmailDeliveryUnavailable) {
			return fiber.NewError(fiber.StatusServiceUnavailable, "invitation email is unavailable: email delivery is not configured")
		}
		return err
	}

	adm.Get("/invites", auth.Require(auth.CapUsersManage), func(c fiber.Ctx) error {
		limit, offset, err := listPage(c)
		if err != nil {
			return err
		}
		list, total, counts, err := d.Auth.ListInvites(c.Context(), limit, offset, c.Query("status"))
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"data": list, "total": total, "counts": counts})
	})
	adm.Post("/invites", auth.Require(auth.CapUsersManage), refuseScopedToken, func(c fiber.Ctx) error {
		type inviteInput struct {
			Email         string `json:"email"`
			Role          string `json:"role"`
			CanPublish    *bool  `json:"can_publish"`
			Note          string `json:"note"`
			ExpiresInDays *int   `json:"expires_in_days"`
			SendEmail     *bool  `json:"send_email"`
		}
		in, err := bindBody[inviteInput](c)
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		inv, link, err := d.Auth.CreateInvite(c.Context(), u.ID, auth.InviteInput(in))
		if err != nil {
			return deliveryUnavailable(err)
		}
		return sendData(c, fiber.StatusCreated, inviteResponse{Invite: inv, Link: link})
	})
	adm.Post("/invites/:id/resend", auth.Require(auth.CapUsersManage), refuseScopedToken, func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		days, err := bindLifetime(c)
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		inv, err := d.Auth.ResendInvite(c.Context(), u.ID, id, days)
		if err != nil {
			return deliveryUnavailable(err)
		}
		return sendData(c, fiber.StatusOK, inviteResponse{Invite: inv})
	})
	adm.Post("/invites/:id/link", auth.Require(auth.CapUsersManage), refuseScopedToken, func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		days, err := bindLifetime(c)
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		inv, link, err := d.Auth.NewInviteLink(c.Context(), u.ID, id, days)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, inviteResponse{Invite: inv, Link: link})
	})
	adm.Delete("/invites/:id", auth.Require(auth.CapUsersManage), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		if err := d.Auth.RevokeInvite(c.Context(), id); err != nil {
			return err
		}
		return c.SendStatus(fiber.StatusNoContent)
	})
}

// registerInviteAcceptRoutes must run before the authenticated admin group is
// created, as registerLoginRoutes does. The token travels in the body so it
// never lands in an access log. Both require the CSRF header, as password
// reset does, so a cross-site form cannot post to them.
func registerInviteAcceptRoutes(app *fiber.App, d Deps) {
	perIP := auth.NewRateLimiter(30, 15*time.Minute)
	type tokenInput struct {
		Token string `json:"token"`
	}
	app.Post("/api/v1/admin/invite/lookup", func(c fiber.Ctx) error {
		if c.Get(auth.CSRFHeader) == "" {
			return fiber.NewError(fiber.StatusForbidden, "missing "+auth.CSRFHeader+" header")
		}
		in, err := bindBody[tokenInput](c)
		if err != nil {
			return err
		}
		if err := allow(c, rateLimit(perIP, sitecache.ClientKey(c, d.TrustedProxies))); err != nil {
			return err
		}
		inv, err := d.Auth.LookupInvite(c.Context(), in.Token)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, inv)
	})
	// request tells the inviter of an expired invite that the invitee wants
	// a new one.
	app.Post("/api/v1/admin/invite/request", func(c fiber.Ctx) error {
		if c.Get(auth.CSRFHeader) == "" {
			return fiber.NewError(fiber.StatusForbidden, "missing "+auth.CSRFHeader+" header")
		}
		in, err := bindBody[tokenInput](c)
		if err != nil {
			return err
		}
		if err := allow(c, rateLimit(perIP, sitecache.ClientKey(c, d.TrustedProxies))); err != nil {
			return err
		}
		notify := func(ctx context.Context, tx pgx.Tx, inviter uuid.UUID, email string) error {
			_, err := d.Notifications.Notify(ctx, tx, inviter, notifications.New{
				Event: notifications.EventInviteRenewal,
				Title: "New invite requested",
				Body:  email + " asked for a new invite because theirs has expired.",
				Link:  "/users?tab=invites",
			})
			return err
		}
		if err := d.Auth.RequestNewInvite(c.Context(), in.Token, notify); err != nil {
			return err
		}
		return c.SendStatus(fiber.StatusAccepted)
	})
	// sso starts single sign-on that accepts the invite. It answers with the
	// provider's URL for the admin to navigate to, so the token stays in the
	// body; the binding cookie set here comes back on the callback.
	app.Post("/api/v1/admin/invite/sso", func(c fiber.Ctx) error {
		if c.Get(auth.CSRFHeader) == "" {
			return fiber.NewError(fiber.StatusForbidden, "missing "+auth.CSRFHeader+" header")
		}
		if d.Auth.OIDCProviderName() == "" {
			return fiber.ErrNotFound
		}
		in, err := bindBody[tokenInput](c)
		if err != nil {
			return err
		}
		if err := allow(c, rateLimit(perIP, sitecache.ClientKey(c, d.TrustedProxies))); err != nil {
			return err
		}
		start, err := d.Auth.StartOIDCInviteSignIn(c.Context(), in.Token)
		if err != nil {
			return err
		}
		setOIDCBindingCookie(c, d, start.Binding)
		return sendData(c, fiber.StatusOK, fiber.Map{"url": start.URL})
	})
	app.Post("/api/v1/admin/invite/accept", func(c fiber.Ctx) error {
		if c.Get(auth.CSRFHeader) == "" {
			return fiber.NewError(fiber.StatusForbidden, "missing "+auth.CSRFHeader+" header")
		}
		type acceptInput struct {
			Token    string `json:"token"`
			Name     string `json:"name"`
			Password string `json:"password"`
			Language string `json:"language"`
		}
		in, err := bindBody[acceptInput](c)
		if err != nil {
			return err
		}
		if err := allow(c, rateLimit(perIP, sitecache.ClientKey(c, d.TrustedProxies))); err != nil {
			return err
		}
		u, err := d.Auth.AcceptInvite(c.Context(), auth.AcceptInput(in))
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusCreated, u)
	})
}
