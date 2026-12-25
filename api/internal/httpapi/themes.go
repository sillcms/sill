package httpapi

import (
	"errors"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
	"gocms/api/internal/livepreview"
	"gocms/api/internal/themes"
)

type themePreviewInput struct {
	Key     string            `json:"key"`
	Options map[string]string `json:"options"`
}

// registerThemeRoutes serves the themes in the site's code and the preview of
// one. The choice itself is part of the site settings.
func registerThemeRoutes(adm fiber.Router, d Deps) {
	adm.Get("/themes", auth.Require(auth.CapSettingsManage), func(c fiber.Ctx) error {
		return sendData(c, fiber.StatusOK, themes.All())
	})
	adm.Put("/themes/preview", auth.Require(auth.CapSettingsManage), func(c fiber.Ctx) error {
		c.Set(fiber.HeaderCacheControl, "private, no-store")
		// The preview ends with the browser session that asked for it; a token
		// has no session to end with.
		sess, ok := auth.SessionFromContext(c)
		if !ok || sess == nil {
			return fiber.NewError(fiber.StatusForbidden, "a theme preview needs a signed-in browser session")
		}
		in, err := bindBody[themePreviewInput](c)
		if err != nil {
			return err
		}
		theme, err := d.Settings.PreviewTheme(c.Context(), in.Key, in.Options)
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		token, expires, err := d.LivePreviews.PutTheme(sess.ID, u.ID, theme, len(c.Body()), livePreviewRevision(c.Get(LivePreviewRevisionHeader)))
		if errors.Is(err, livepreview.ErrTooLarge) {
			return fiber.NewError(fiber.StatusRequestEntityTooLarge, "the theme options are too large for a preview")
		}
		if errors.Is(err, livepreview.ErrFull) {
			return fiber.NewError(fiber.StatusServiceUnavailable, "the preview is busy; try again shortly")
		}
		if err != nil {
			return err
		}
		url := absolutePublicURL(publicAPISiteURL(d.SiteURL), "/preview/"+token+"/site/")
		return sendData(c, fiber.StatusOK, livePreview{Token: token, URL: url, ExpiresAt: expires})
	})
}
