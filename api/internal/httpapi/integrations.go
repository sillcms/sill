package httpapi

import (
	"encoding/json"
	"time"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
	"gocms/api/internal/integrations"
	"gocms/api/internal/settings"
)

type analyticsStatus struct {
	Connected   bool       `json:"connected"`
	Provider    *string    `json:"provider"`
	APIKeySet   bool       `json:"api_key_set"`
	LastVisitAt *time.Time `json:"last_visit_at"`
}

func registerIntegrationRoutes(adm fiber.Router, d Deps) {
	adm.Get("/integrations", auth.Require(auth.CapIntegrationsRead), func(c fiber.Ctx) error {
		dir, err := d.Integrations.Directory(c.Context(), integrations.Filter{Status: c.Query("status"), Category: c.Query("category")})
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, dir)
	})
	adm.Get("/integrations/analytics", auth.Require(auth.CapSettingsManage), func(c fiber.Ctx) error {
		analytics, err := d.Settings.GetAnalytics(c.Context())
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, analytics)
	})
	adm.Put("/integrations/analytics", auth.Require(auth.CapSettingsManage), func(c fiber.Ctx) error {
		var body struct {
			Provider     json.RawMessage `json:"provider"`
			SiteID       string          `json:"site_id"`
			ShowHomeCard bool            `json:"show_home_card"`
		}
		if err := json.Unmarshal(c.Body(), &body); err != nil {
			return fiber.NewError(fiber.StatusBadRequest, "invalid JSON body")
		}
		if body.Provider == nil {
			return settings.ValidationError{Msg: "provider is required", Field: "provider"}
		}
		in := settings.AnalyticsInput{SiteID: body.SiteID, ShowHomeCard: body.ShowHomeCard}
		if string(body.Provider) != "null" {
			var provider string
			if err := json.Unmarshal(body.Provider, &provider); err != nil {
				return fiber.NewError(fiber.StatusBadRequest, "invalid JSON body")
			}
			in.Provider = &provider
		}
		analytics, err := d.Settings.PutAnalytics(c.Context(), in)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, analytics)
	})
	adm.Get("/integrations/analytics/status", auth.Require(auth.CapIntegrationsRead), func(c fiber.Ctx) error {
		analytics, err := d.Settings.GetAnalytics(c.Context())
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, analyticsStatus{
			Connected: analytics.Provider != nil,
			Provider:  analytics.Provider,
			APIKeySet: d.AnalyticsAPIKeySet,
		})
	})
}
