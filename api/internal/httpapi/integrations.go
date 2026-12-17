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
			SiteID       json.RawMessage `json:"site_id"`
			ShowHomeCard json.RawMessage `json:"show_home_card"`
		}
		if err := json.Unmarshal(c.Body(), &body); err != nil {
			return fiber.NewError(fiber.StatusBadRequest, "invalid JSON body")
		}
		if body.Provider == nil {
			return settings.ValidationError{Msg: "provider is required", Field: "provider"}
		}
		var in settings.AnalyticsInput
		if string(body.Provider) != "null" {
			var provider string
			if err := json.Unmarshal(body.Provider, &provider); err != nil {
				return settings.ValidationError{Msg: "provider must be a string", Field: "provider"}
			}
			in.Provider = &provider
		}
		if body.SiteID != nil {
			if err := json.Unmarshal(body.SiteID, &in.SiteID); err != nil {
				return settings.ValidationError{Msg: "site_id must be a string", Field: "site_id"}
			}
		}
		if body.ShowHomeCard != nil {
			if err := json.Unmarshal(body.ShowHomeCard, &in.ShowHomeCard); err != nil {
				return settings.ValidationError{Msg: "show_home_card must be true or false", Field: "show_home_card"}
			}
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
		status := analyticsStatus{
			Connected: analytics.Provider != nil,
			Provider:  analytics.Provider,
			APIKeySet: d.AnalyticsAPIKeySet,
		}
		if analytics.Provider != nil && analytics.SiteID != nil {
			if status.LastVisitAt, err = d.Analytics.LastVisitAt(c.Context(), *analytics.SiteID); err != nil {
				return err
			}
		}
		return sendData(c, fiber.StatusOK, status)
	})
}
