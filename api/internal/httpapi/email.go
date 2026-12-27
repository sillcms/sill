package httpapi

import (
	"errors"
	"time"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
	"gocms/api/internal/email"
	"gocms/api/internal/emailsettings"
)

// registerMailReportRoute takes the reports of mail providers about returned mail.
// A provider has no account here: its signature is what the caller has to show, so
// every refusal is the same and says nothing about the reason, and an accepted
// report says nothing about whether the address is known.
func registerMailReportRoute(app *fiber.App, d Deps) {
	limit := limitBy(newRateLimiter(300), byClient(d), "too many reports; try again in a minute")
	app.Post(emailsettings.WebhookPath+":provider", limit, func(c fiber.Ctx) error {
		// BodyRaw, because the signature is over the bytes as they were sent and Body
		// unpacks a compressed one to any size.
		err := d.Email.TakeReport(c.Context(), c.Params("provider"), func(name string) string { return c.Get(name) }, c.BodyRaw())
		switch {
		case errors.Is(err, email.ErrReportRefused):
			return fiber.NewError(fiber.StatusUnauthorized, "the request was refused")
		case errors.Is(err, email.ErrReportUnreadable):
			return fiber.NewError(fiber.StatusBadRequest, "the report could not be read")
		case err != nil:
			return err
		}
		// Mailgun sends a report again after any answer but 200.
		return c.SendStatus(fiber.StatusOK)
	})
}

// registerEmailRoutes serves the site's mail settings. No answer carries the
// mail server's host, user or password.
func registerEmailRoutes(adm fiber.Router, d Deps) {
	manage := auth.Require(auth.CapSettingsManage)
	adm.Get("/integrations/email", manage, func(c fiber.Ctx) error {
		o, err := d.Email.Get(c.Context())
		if err != nil {
			return err
		}
		hideAuthor(c, &o.UpdatedByName, &o.UpdatedByEmail)
		return sendData(c, fiber.StatusOK, o)
	})
	adm.Put("/integrations/email", manage, refuseScopedSettings, func(c fiber.Ctx) error {
		in, err := bindBody[emailsettings.Settings](c)
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		o, err := d.Email.Put(c.Context(), in, u)
		if err != nil {
			return err
		}
		hideAuthor(c, &o.UpdatedByName, &o.UpdatedByEmail)
		return sendData(c, fiber.StatusOK, o)
	})
	adm.Get("/integrations/email/events", manage, func(c fiber.Ctx) error {
		list, err := d.Email.Mails(c.Context())
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, list)
	})
	adm.Put("/integrations/email/events", manage, func(c fiber.Ctx) error {
		type eventsInput struct {
			Events map[string]bool `json:"events"`
		}
		in, err := bindBody[eventsInput](c)
		if err != nil {
			return err
		}
		list, err := d.Email.PutEvents(c.Context(), in.Events)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, list)
	})
	adm.Get("/integrations/email/previews", manage, func(c fiber.Ctx) error {
		list, err := d.Email.Previews(c.Context())
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, list)
	})
	adm.Get("/integrations/email/texts", manage, func(c fiber.Ctx) error {
		list, err := d.Email.Texts(c.Context())
		if err != nil {
			return err
		}
		for i := range list {
			hideAuthor(c, &list[i].UpdatedByName, &list[i].UpdatedByEmail)
		}
		return sendData(c, fiber.StatusOK, list)
	})
	adm.Put("/integrations/email/texts/:key", manage, refuseScopedSettings, func(c fiber.Ctx) error {
		in, err := bindBody[emailsettings.TextInput](c)
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		t, err := d.Email.PutText(c.Context(), c.Params("key"), in, u)
		if err != nil {
			return err
		}
		hideAuthor(c, &t.UpdatedByName, &t.UpdatedByEmail)
		return sendData(c, fiber.StatusOK, t)
	})
	adm.Delete("/integrations/email/texts/:key", manage, refuseScopedSettings, func(c fiber.Ctx) error {
		var readAt *time.Time
		if v := c.Query("updated_at"); v != "" {
			at, err := time.Parse(time.RFC3339, v)
			if err != nil {
				return fiber.NewError(fiber.StatusBadRequest, "updated_at must be an RFC 3339 time")
			}
			readAt = &at
		}
		u, _ := auth.UserFromContext(c)
		t, err := d.Email.RestoreText(c.Context(), c.Params("key"), readAt, u)
		if err != nil {
			return err
		}
		hideAuthor(c, &t.UpdatedByName, &t.UpdatedByEmail)
		return sendData(c, fiber.StatusOK, t)
	})
	adm.Post("/integrations/email/texts/:key/preview", manage, func(c fiber.Ctx) error {
		in, err := bindBody[emailsettings.TextInput](c)
		if err != nil {
			return err
		}
		p, err := d.Email.PreviewText(c.Params("key"), in)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, p)
	})
	adm.Get("/integrations/email/failures", manage, func(c fiber.Ctx) error {
		limit, offset, err := listPage(c)
		if err != nil {
			return err
		}
		list, err := d.Email.Failures(c.Context(), limit, offset)
		if err != nil {
			return err
		}
		if !seesAddresses(c) {
			for i, f := range list {
				list[i] = f.WithoutAddress()
			}
		}
		return sendData(c, fiber.StatusOK, list)
	})
	adm.Get("/integrations/email/marks", manage, func(c fiber.Ctx) error {
		limit, offset, err := listPage(c)
		if err != nil {
			return err
		}
		address, sees := c.Query("address"), seesAddresses(c)
		if address != "" && !sees {
			return fiber.NewError(fiber.StatusForbidden, "filtering by address needs users:manage")
		}
		list, err := d.Email.Marks(c.Context(), address, limit, offset)
		if err != nil {
			return err
		}
		if !sees {
			for i, m := range list {
				list[i] = m.WithoutAddress()
			}
		}
		return sendData(c, fiber.StatusOK, list)
	})
	adm.Delete("/integrations/email/marks/:id", manage, refuseScopedSettings, func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		if err := d.Email.RemoveMark(c.Context(), id); err != nil {
			return err
		}
		return c.SendStatus(fiber.StatusNoContent)
	})
	limitChecks := limitBy(auth.NewRateLimiter(10, 10*time.Minute), byUser, "too many domain checks; try again in a few minutes")
	adm.Post("/integrations/email/domain/check", manage, limitChecks, func(c fiber.Ctx) error {
		check, err := d.Email.CheckDomain(c.Context())
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, check)
	})
	// The address comes from the caller's account, so a test reaches nobody else.
	limitTests := limitBy(auth.NewRateLimiter(5, 10*time.Minute), byUser, "too many test emails; try again in a few minutes")
	adm.Post("/integrations/email/test", manage, limitTests, func(c fiber.Ctx) error {
		type testInput struct {
			Key string `json:"key"`
		}
		in, err := bindBody[testInput](c)
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		result, err := d.Email.SendTest(c.Context(), in.Key, u.Email)
		if errors.Is(err, auth.ErrEmailDeliveryUnavailable) {
			return fiber.NewError(fiber.StatusServiceUnavailable, "email delivery is not configured")
		}
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, result)
	})
}

// seesAddresses reports whether the caller may see people's email addresses, as in
// the users list.
func seesAddresses(c fiber.Ctx) bool {
	u, _ := auth.UserFromContext(c)
	return u.Has(auth.CapUsersManage)
}

// hideAuthor clears what the caller may not see elsewhere: the email address
// without users:manage, as in the users list, and the name without that or
// entries:read, as in the deploy history.
func hideAuthor(c fiber.Ctx, name, email **string) {
	if seesAddresses(c) {
		return
	}
	*email = nil
	if u, _ := auth.UserFromContext(c); !u.Has(auth.CapEntriesRead) {
		*name = nil
	}
}
