package httpapi

import (
	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
)

// adminSite is what the admin shell shows every role: the site's name,
// address, scheduling zone, writing brief and content languages. GET /settings
// and GET /languages hold the same data but need settings:manage.
type adminSite struct {
	Name     string `json:"name"`
	SiteURL  string `json:"site_url"`
	Timezone string `json:"timezone"`
	// WritingBrief is set only for a caller who may edit entries.
	WritingBrief string `json:"writing_brief,omitempty"`
	// Languages lists the active languages, the default first.
	Languages []siteLanguage `json:"languages"`
}

type siteLanguage struct {
	Code      string `json:"code"`
	Name      string `json:"name"`
	Direction string `json:"direction"`
	URLPrefix string `json:"url_prefix"`
	IsDefault bool   `json:"is_default"`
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
		out := adminSite{
			Name:      s.Languages[s.DefaultLanguage].SiteName,
			SiteURL:   s.SiteURL,
			Timezone:  s.Timezone,
			Languages: make([]siteLanguage, 0, len(langs)),
		}
		if u, ok := auth.UserFromContext(c); ok && (u.Has(auth.CapEntriesEditOwn) || u.Has(auth.CapEntriesEditAny)) {
			out.WritingBrief = s.WritingBrief
		}
		for _, l := range langs {
			out.Languages = append(out.Languages, siteLanguage{Code: l.Code, Name: l.Name, Direction: l.Direction, URLPrefix: l.URLPrefix, IsDefault: l.IsDefault})
		}
		return sendData(c, fiber.StatusOK, out)
	})
}
