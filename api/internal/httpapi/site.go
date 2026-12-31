package httpapi

import (
	"errors"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
	"gocms/api/internal/deploy"
	"gocms/api/internal/settings"
)

// adminSite is what the admin shell shows every role: the site's name,
// address, scheduling zone, writing brief and content languages. GET /settings
// and GET /languages hold the same data but need settings:manage.
type adminSite struct {
	Name     string `json:"name"`
	SiteURL  string `json:"site_url"`
	Timezone string `json:"timezone"`
	// AutomaticPublishing is false when a static content publish is not
	// uploaded to a publishing host automatically.
	AutomaticPublishing bool   `json:"automatic_publishing"`
	EffectiveRenderMode string `json:"effective_render_mode"`
	// WritingBrief is set only for a caller who may edit entries.
	WritingBrief string `json:"writing_brief,omitempty"`
	// Languages lists the active languages, the default first.
	Languages []siteLanguage `json:"languages"`
}

type siteLanguage struct {
	Code      string            `json:"code"`
	Name      string            `json:"name"`
	Direction string            `json:"direction"`
	URLPrefix string            `json:"url_prefix"`
	IsDefault bool              `json:"is_default"`
	Home      *settings.HomeRef `json:"home,omitempty"`
}

func registerSiteRoutes(adm fiber.Router, d Deps) {
	adm.Get("/site", auth.Require(auth.CapEntriesRead), func(c fiber.Ctx) error {
		s, err := d.Settings.Get(c.Context())
		if err != nil {
			return err
		}
		langs, err := d.Languages.ListActive(c.Context())
		if err != nil {
			return err
		}
		public, err := d.SiteSettings.Public(c.Context())
		if err != nil {
			return err
		}
		automatic := true
		if s.EffectiveRenderMode == settings.RenderStatic && d.PublishingHostEnv == nil && d.HostConnections != nil {
			connection, err := d.HostConnections.Connection(c.Context())
			switch {
			case err == nil:
				automatic = connection.AutoPublish && connection.Enabled && !connection.Restored
			case !errors.Is(err, deploy.ErrNoHostConnection):
				return err
			}
		}
		out := adminSite{
			Name:                s.Languages[s.DefaultLanguage].SiteName,
			SiteURL:             d.SiteURL,
			Timezone:            s.Timezone,
			AutomaticPublishing: automatic,
			EffectiveRenderMode: s.EffectiveRenderMode,
			Languages:           make([]siteLanguage, 0, len(langs)),
		}
		if u, ok := auth.UserFromContext(c); ok && (u.Has(auth.CapEntriesEditOwn) || u.Has(auth.CapEntriesEditAny)) {
			out.WritingBrief = s.WritingBrief
		}
		for _, l := range langs {
			out.Languages = append(out.Languages, siteLanguage{Code: l.Code, Name: l.Name, Direction: l.Direction, URLPrefix: l.URLPrefix, IsDefault: l.IsDefault, Home: public.Languages[l.Code].Home})
		}
		return sendData(c, fiber.StatusOK, out)
	})
}
