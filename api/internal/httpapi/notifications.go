package httpapi

import (
	"bytes"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
	"gocms/api/internal/notifications"
)

// registerNotificationRoutes serves the caller's own notifications and
// notification preferences; no route reaches another user's.
func registerNotificationRoutes(adm fiber.Router, d Deps) {
	adm.Get("/notifications", auth.Require(auth.CapPreferencesManageOwn), func(c fiber.Ctx) error {
		u, _ := auth.UserFromContext(c)
		limit, offset, err := listPage(c)
		if err != nil {
			return err
		}
		unread := false
		switch c.Query("unread") {
		case "", "false":
		case "true":
			unread = true
		default:
			return fiber.NewError(fiber.StatusBadRequest, "unread must be true or false")
		}
		page, err := d.Notifications.List(c.Context(), u.ID, unread, limit, offset)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, page)
	})
	adm.Patch("/notifications", auth.Require(auth.CapPreferencesManageOwn), func(c fiber.Ctx) error {
		u, _ := auth.UserFromContext(c)
		in, err := bindBody[notifications.MarkRead](c)
		if err != nil {
			return err
		}
		unread, err := d.Notifications.MarkRead(c.Context(), u.ID, in)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, fiber.Map{"unread_count": unread})
	})
	adm.Get("/me/notification-preferences", auth.Require(auth.CapPreferencesManageOwn), func(c fiber.Ctx) error {
		u, _ := auth.UserFromContext(c)
		p, err := d.Notifications.Preferences(c.Context(), u.ID)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, p)
	})
	adm.Put("/me/notification-preferences", auth.Require(auth.CapPreferencesManageOwn), func(c fiber.Ctx) error {
		u, _ := auth.UserFromContext(c)
		in, err := notifications.DecodePreferences(bytes.NewReader(c.Body()))
		if err != nil {
			return err
		}
		p, err := d.Notifications.PutPreferences(c.Context(), u.ID, in)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, p)
	})
}
