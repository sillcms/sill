package httpapi_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"gocms/api/internal/httpapi"
	"gocms/api/internal/languages"
	"gocms/api/internal/settings"
	"gocms/api/internal/testdb"
)

type siteBody struct {
	Name                string `json:"name"`
	SiteURL             string `json:"site_url"`
	Timezone            string `json:"timezone"`
	EffectiveRenderMode string `json:"effective_render_mode"`
	AutomaticPublishing bool   `json:"automatic_publishing"`
	Languages           []struct {
		Code      string `json:"code"`
		Name      string `json:"name"`
		URLPrefix string `json:"url_prefix"`
		IsDefault bool   `json:"is_default"`
		Home      *struct {
			Type string `json:"type"`
			Slug string `json:"slug"`
		} `json:"home"`
	} `json:"languages"`
}

func TestAdminSiteUsesTheServerAddress(t *testing.T) {
	app, pool := newApp(t, func(d *httpapi.Deps) {
		d.SiteURL = "http://127.0.0.1:59072"
		d.Settings = settings.NewStore(d.Pool, &testdb.Notifier{})
		d.Languages = languages.NewStore(d.Pool, &testdb.Notifier{})
	})
	_, token := shellUser(t, pool, "editor")
	got := shellGet[siteBody](t, app, "/api/v1/admin/site", token, http.StatusOK)
	if got.SiteURL != "http://127.0.0.1:59072" {
		t.Fatalf("site_url = %q, want the server's public address while settings have none", got.SiteURL)
	}
	put := `{"site_url": "https://stored.example"}`
	if status, raw := request(t, app, http.MethodPut, "/api/v1/admin/settings", adminToken, put); status != http.StatusOK {
		t.Fatalf("put settings = %d %s", status, raw)
	}
	got = shellGet[siteBody](t, app, "/api/v1/admin/site", token, http.StatusOK)
	if got.SiteURL != "http://127.0.0.1:59072" {
		t.Fatalf("site_url = %q with a stored reference address, want the server's public address", got.SiteURL)
	}
}

func TestAdminSiteForEveryRole(t *testing.T) {
	app, pool := newApp(t, func(d *httpapi.Deps) {
		d.SiteURL = "https://server.example"
		d.Settings = settings.NewStore(d.Pool, &testdb.Notifier{})
		d.Languages = languages.NewStore(d.Pool, &testdb.Notifier{})
	})
	t.Cleanup(func() { testdb.RemoveLanguages(t, pool, "fr", "de") })
	if _, err := pool.Exec(t.Context(), `INSERT INTO languages (code, name, url_prefix) VALUES ('fr', 'Français', 'francais'), ('de', 'Deutsch', 'de')
		ON CONFLICT (code) DO UPDATE SET name = EXCLUDED.name, active = true`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE languages SET active = false WHERE code = 'de'`); err != nil {
		t.Fatal(err)
	}
	put := `{"site_url": "https://example.org", "timezone": "Asia/Jerusalem", "languages": {"en": {"site_name": "Field Notes"}}}`
	if status, raw := request(t, app, http.MethodPut, "/api/v1/admin/settings", adminToken, put); status != http.StatusOK {
		t.Fatalf("put settings = %d %s", status, raw)
	}
	createEntryWithStatus(t, app, `{"type":"page","slug":"site-home","lang":"en","title":"Site home"}`, "published")
	if _, err := pool.Exec(t.Context(), `UPDATE site_language_settings SET home_entry_id = (SELECT id FROM entries WHERE slug = 'site-home') WHERE lang = 'en'`); err != nil {
		t.Fatal(err)
	}

	for _, role := range []string{"contributor", "author", "editor", "administrator"} {
		t.Run(role, func(t *testing.T) {
			_, token := shellUser(t, pool, role)
			got := shellGet[siteBody](t, app, "/api/v1/admin/site", token, http.StatusOK)
			if got.Name != "Field Notes" || got.SiteURL != "https://server.example" || got.Timezone != "Asia/Jerusalem" {
				t.Errorf("site = %+v", got)
			}
			codes := make([]string, 0, len(got.Languages))
			prefixes := map[string]string{}
			for _, l := range got.Languages {
				codes = append(codes, l.Code)
				prefixes[l.Code] = l.URLPrefix
			}
			if len(codes) == 0 || codes[0] != "en" || !slices.Contains(codes, "fr") || slices.Contains(codes, "de") {
				t.Errorf("languages = %v, want en first, fr, and not the inactive de", codes)
			}
			if prefixes["en"] != "" || prefixes["fr"] != "francais" || !got.Languages[0].IsDefault {
				t.Errorf("language prefixes = %v, first default = %v; want en without one, fr at francais, en default", prefixes, got.Languages[0].IsDefault)
			}
			home := got.Languages[0].Home
			if home == nil || home.Type != "page" || home.Slug != "site-home" {
				t.Errorf("home = %+v, want page/site-home", home)
			}
		})
	}

	_, token := shellUser(t, pool, "author")
	_, raw := request(t, app, http.MethodGet, "/api/v1/admin/site", token, "")
	for _, secret := range []string{"robots_txt", "maintenance_mode", "seo_templates", "verification", "default_language"} {
		if strings.Contains(string(raw), secret) {
			t.Errorf("site exposes %s: %s", secret, raw)
		}
	}
}

func TestAdminSiteReportsStaticPublishingState(t *testing.T) {
	app, pool := newApp(t, func(d *httpapi.Deps) {
		d.Settings.StaticBuilds = true
		d.Settings.DefaultRenderMode = settings.RenderStatic
		d.Languages = languages.NewStore(d.Pool, &testdb.Notifier{})
	})
	_, token := shellUser(t, pool, "editor")
	got := shellGet[siteBody](t, app, "/api/v1/admin/site", token, http.StatusOK)
	if got.EffectiveRenderMode != settings.RenderStatic || !got.AutomaticPublishing {
		t.Fatalf("static without a host = mode %q automatic %v, want static true", got.EffectiveRenderMode, got.AutomaticPublishing)
	}

	insertHost := func(autoPublish, enabled, restored bool) {
		t.Helper()
		if _, err := pool.Exec(t.Context(), `DELETE FROM host_connections`); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(t.Context(), `INSERT INTO host_connections (id, kind, token_sealed, account_id, project, auto_publish, enabled, restored)
			VALUES (gen_random_uuid(), 'cloudflare', '\x00', 'acct-1', 'site', $1, $2, $3)`, autoPublish, enabled, restored); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name        string
		autoPublish bool
		enabled     bool
		restored    bool
		want        bool
	}{
		{"automatic on", true, true, false, true},
		{"automatic off", false, true, false, false},
		{"publishing paused", true, false, false, false},
		{"restored", true, true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			insertHost(tc.autoPublish, tc.enabled, tc.restored)
			got := shellGet[siteBody](t, app, "/api/v1/admin/site", token, http.StatusOK)
			if got.AutomaticPublishing != tc.want {
				t.Fatalf("automatic_publishing = %v, want %v", got.AutomaticPublishing, tc.want)
			}
		})
	}
}
