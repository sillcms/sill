package httpapi

import (
	"errors"
	"time"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
	"gocms/api/internal/emailsettings"
)

// registerEmailRoutes serves the site's mail settings. No answer carries the
// mail server's host, user or password.
func registerEmailRoutes(adm fiber.Router, d Deps) {
	manage := auth.Require(auth.CapSettingsManage)
	adm.Get("/integrations/email", manage, func(c fiber.Ctx) error {
		o, err := d.Email.Get(c.Context())
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, o)
	})
	adm.Put("/integrations/email", manage, refuseScopedSettings, func(c fiber.Ctx) error {
		in, err := bindBody[emailsettings.Settings](c)
		if err != nil {
			return err
		}
		o, err := d.Email.Put(c.Context(), in)
		if err != nil {
			return err
		}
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
		return sendData(c, fiber.StatusOK, d.Email.Previews())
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
		return sendData(c, fiber.StatusOK, list)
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
