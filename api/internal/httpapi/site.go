package httpapi

import (
	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
)

// adminSite is what the admin shell shows every role: the site's name and
// address and the languages content can be written in. GET /settings and GET
// /languages hold the same data but need settings:manage.
type adminSite struct {
	Name            string         `json:"name"`
	SiteURL         string         `json:"site_url"`
	DefaultLanguage string         `json:"default_language"`
	Languages       []siteLanguage `json:"languages"`
}

type siteLanguage struct {
	Code      string `json:"code"`
	Name      string `json:"name"`
	Direction string `json:"direction"`
}

func registerSiteRoutes(adm fiber.Router, d Deps) {
	adm.Get("/site", auth.Require(auth.CapEntriesRead), func(c fiber.Ctx) error {
		s, err := d.Settings.Get(c.Context())
		if err != nil {
			return err
		}
		langs, err := d.Languages.List(c.Context(), maxListLimit, 0)
		if err != nil {
			return err
		}
		out := adminSite{
			Name:            s.Languages[s.DefaultLanguage].SiteName,
			SiteURL:         s.SiteURL,
			DefaultLanguage: s.DefaultLanguage,
			Languages:       make([]siteLanguage, 0, len(langs)),
		}
		for _, l := range langs {
			if l.Active {
				out.Languages = append(out.Languages, siteLanguage{Code: l.Code, Name: l.Name, Direction: l.Direction})
			}
		}
		return sendData(c, fiber.StatusOK, out)
	})
}
