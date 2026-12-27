package httpapi_test

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/auth/oidctest"
	"gocms/api/internal/httpapi"
)

func oidcTwoProviderApp(t *testing.T) (*fiber.App, *oidctest.Provider, *oidctest.Provider, *pgxpool.Pool) {
	t.Helper()
	main, extra := oidctest.New(t), oidctest.New(t)
	app, pool := newApp(t, func(d *httpapi.Deps) {
		cfg := func(p *oidctest.Provider, name, path string) auth.OIDCConfig {
			return auth.OIDCConfig{
				Name: name, IssuerURL: p.URL(), ClientID: p.ClientID, ClientSecret: name + " secret",
				CallbackURL: "https://admin.example.test" + path,
				AdminURL:    "https://admin.example.test",
			}
		}
		if err := d.Auth.ConfigureOIDCProviders(
			cfg(main, "Main IdP", "/api/v1/admin/session/oidc/callback"),
			[]auth.OIDCProviderConfig{{Key: "team", Config: cfg(extra, "Team IdP", "/api/v1/admin/session/oidc/callback/team")}},
		); err != nil {
			t.Fatal(err)
		}
		if _, err := d.Auth.PutOIDCPolicy(t.Context(), auth.OIDCPolicy{DefaultRole: auth.RoleContributor}); err != nil {
			t.Fatal(err)
		}
	})
	return app, main, extra, pool
}

func TestOIDCMultipleProvidersOverHTTP(t *testing.T) {
	app, main, extra, _ := oidcTwoProviderApp(t)

	resp := oidcGet(t, app, "/api/v1/admin/session/oidc")
	body := readResponseBody(t, resp)
	var info struct {
		Data struct {
			Enabled   bool   `json:"enabled"`
			Name      string `json:"name"`
			Providers []struct {
				Key  string `json:"key"`
				Name string `json:"name"`
			} `json:"providers"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &info); err != nil {
		t.Fatalf("provider info %s: %v", body, err)
	}
	if !info.Data.Enabled || info.Data.Name != "Main IdP" || len(info.Data.Providers) != 2 ||
		info.Data.Providers[0].Key != "main" || info.Data.Providers[0].Name != "Main IdP" ||
		info.Data.Providers[1].Key != "team" || info.Data.Providers[1].Name != "Team IdP" {
		t.Fatalf("provider info = %+v", info.Data)
	}
	if strings.Contains(string(body), main.URL()) || strings.Contains(string(body), extra.URL()) {
		t.Fatalf("anonymous provider info exposes an issuer: %s", body)
	}

	for _, tc := range []struct {
		name     string
		query    string
		provider *oidctest.Provider
		callback string
	}{
		{"default main", "", main, "https://admin.example.test/api/v1/admin/session/oidc/callback"},
		{"explicit main", "provider=main&", main, "https://admin.example.test/api/v1/admin/session/oidc/callback"},
		{"team", "provider=team&", extra, "https://admin.example.test/api/v1/admin/session/oidc/callback/team"},
	} {
		t.Run("start "+tc.name, func(t *testing.T) {
			resp := oidcGet(t, app, "/api/v1/admin/session/oidc/start?"+tc.query+"redirect=/media")
			if resp.StatusCode != fiber.StatusSeeOther {
				t.Fatalf("start status = %d, want 303", resp.StatusCode)
			}
			authURL, err := url.Parse(resp.Header.Get("Location"))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(authURL.String(), tc.provider.URL()+"/authorize?") {
				t.Fatalf("Location = %q, want %s", authURL, tc.provider.URL())
			}
			if got := authURL.Query().Get("redirect_uri"); got != tc.callback {
				t.Errorf("redirect_uri = %q, want %q", got, tc.callback)
			}
		})
	}
	for _, path := range []string{
		"/api/v1/admin/session/oidc/start?provider=unknown",
		"/api/v1/admin/session/oidc/callback/unknown?code=x&state=y",
		"/api/v1/admin/session/oidc/callback/main?code=x&state=y",
	} {
		if resp := oidcGet(t, app, path); resp.StatusCode != fiber.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", path, resp.StatusCode)
		}
	}
}

func TestOIDCFurtherProviderConnectAndSignInOverHTTP(t *testing.T) {
	app, _, extra, pool := oidcTwoProviderApp(t)
	_, _, cookie := passwordUser(t, app, pool, auth.RoleEditor)

	if resp := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/session/identities", cookie, true,
		`{"password":"`+sessionPassword+`","provider":"unknown"}`); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("connect unknown provider = %d, want 404", resp.StatusCode)
	}

	resp := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/session/identities", cookie, true,
		`{"password":"`+sessionPassword+`","provider":"team"}`)
	body := readResponseBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("connect team status = %d %s, want 200", resp.StatusCode, body)
	}
	var started struct {
		Data struct {
			URL string `json:"url"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &started); err != nil {
		t.Fatalf("connect team body %s: %v", body, err)
	}
	authURL, err := url.Parse(started.Data.URL)
	if err != nil || !strings.HasPrefix(started.Data.URL, extra.URL()+"/authorize?") {
		t.Fatalf("connect team URL = %q, %v", started.Data.URL, err)
	}
	binding := responseCookie(resp, auth.OIDCBindingCookieName)
	if binding == nil {
		t.Fatal("connect team set no binding cookie")
	}
	extra.Issue(started.Data.URL, "connect-team", nil)
	callback := "/api/v1/admin/session/oidc/callback/team?code=connect-team&state=" + url.QueryEscape(authURL.Query().Get("state"))
	resp = oidcGet(t, app, callback,
		&http.Cookie{Name: auth.OIDCBindingCookieName, Value: binding.Value},
		&http.Cookie{Name: auth.SessionCookieName, Value: cookie})
	if loc := resp.Header.Get("Location"); resp.StatusCode != fiber.StatusSeeOther || loc != "https://admin.example.test/account/security?identity=connected" {
		t.Fatalf("team connect callback = %d %q, want the security page with the connected message", resp.StatusCode, loc)
	}

	status, raw := request(t, app, http.MethodGet, "/api/v1/admin/security/oidc-policy", adminToken, "")
	var settings struct {
		Data struct {
			Provider  string `json:"provider"`
			Users     int    `json:"users"`
			Providers []struct {
				Key   string `json:"key"`
				Name  string `json:"name"`
				Users int    `json:"users"`
			} `json:"providers"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &settings); err != nil {
		t.Fatalf("oidc settings %s: %v", raw, err)
	}
	if status != http.StatusOK || settings.Data.Provider != "Main IdP" || settings.Data.Users != 0 || len(settings.Data.Providers) != 2 ||
		settings.Data.Providers[0].Key != "main" || settings.Data.Providers[0].Users != 0 ||
		settings.Data.Providers[1].Key != "team" || settings.Data.Providers[1].Users != 1 {
		t.Fatalf("oidc settings = %d %+v", status, settings.Data)
	}

	resp = oidcGet(t, app, "/api/v1/admin/session/oidc/start?provider=team&redirect=/media")
	binding = responseCookie(resp, auth.OIDCBindingCookieName)
	signInURL := resp.Header.Get("Location")
	startedSignIn, err := url.Parse(signInURL)
	if err != nil || binding == nil || !strings.HasPrefix(signInURL, extra.URL()+"/authorize?") {
		t.Fatalf("team sign-in start = %d %q, binding %v", resp.StatusCode, signInURL, binding)
	}
	extra.Issue(signInURL, "signin-team", nil)
	resp = oidcGet(t, app, "/api/v1/admin/session/oidc/callback/team?code=signin-team&state="+url.QueryEscape(startedSignIn.Query().Get("state")),
		&http.Cookie{Name: auth.OIDCBindingCookieName, Value: binding.Value})
	if loc := resp.Header.Get("Location"); resp.StatusCode != fiber.StatusSeeOther || loc != "https://admin.example.test/media" {
		t.Fatalf("team sign-in callback = %d %q, want the return target", resp.StatusCode, loc)
	}
	if session := responseCookie(resp, auth.SessionCookieName); session == nil || session.Value == "" {
		t.Fatal("team sign-in callback set no session cookie")
	}
}

// A callback at the wrong provider leaves both halves of the sign-in in place:
// the state in the database and the binding cookie in the browser.
func TestOIDCCallbackAtTheWrongProviderKeepsTheSignIn(t *testing.T) {
	app, main, _, _ := oidcTwoProviderApp(t)
	resp := oidcGet(t, app, "/api/v1/admin/session/oidc/start?redirect=/media")
	binding := responseCookie(resp, auth.OIDCBindingCookieName)
	signInURL := resp.Header.Get("Location")
	started, err := url.Parse(signInURL)
	if err != nil || binding == nil {
		t.Fatalf("start = %q, binding %v, err %v", signInURL, binding, err)
	}
	cookie := &http.Cookie{Name: auth.OIDCBindingCookieName, Value: binding.Value}
	query := "?code=signin-main&state=" + url.QueryEscape(started.Query().Get("state"))

	resp = oidcGet(t, app, "/api/v1/admin/session/oidc/callback/team"+query, cookie)
	if loc := resp.Header.Get("Location"); resp.StatusCode != fiber.StatusSeeOther || loc != "https://admin.example.test/login?sso=expired" {
		t.Fatalf("wrong callback = %d %q, want the sign-in page", resp.StatusCode, loc)
	}
	if c := responseCookie(resp, auth.OIDCBindingCookieName); c != nil {
		t.Fatalf("the wrong callback changed the binding cookie: %v", c)
	}

	main.Issue(signInURL, "signin-main", nil)
	resp = oidcGet(t, app, "/api/v1/admin/session/oidc/callback"+query, cookie)
	if c := responseCookie(resp, auth.OIDCBindingCookieName); c == nil || c.Value != "" {
		t.Errorf("binding cookie after its own callback = %v, want it cleared", c)
	}
	if loc := resp.Header.Get("Location"); resp.StatusCode != fiber.StatusSeeOther || loc != "https://admin.example.test/media" {
		t.Errorf("own callback = %d %q, want the return target", resp.StatusCode, loc)
	}
	if session := responseCookie(resp, auth.SessionCookieName); session == nil || session.Value == "" {
		t.Error("own callback set no session cookie")
	}
}

// Past the rate limit nobody looks at the state, so the binding stays too.
func TestOIDCRateLimitedCallbackKeepsTheBinding(t *testing.T) {
	app, _, _, _ := oidcTwoProviderApp(t)
	cookie := &http.Cookie{Name: auth.OIDCBindingCookieName, Value: "binding"}
	for range 40 {
		resp := oidcGet(t, app, "/api/v1/admin/session/oidc/callback/team?code=x&state=y", cookie)
		if resp.Header.Get("Location") != "https://admin.example.test/login?sso=rate_limited" {
			continue
		}
		if c := responseCookie(resp, auth.OIDCBindingCookieName); c != nil {
			t.Fatalf("the limited callback changed the binding cookie: %v", c)
		}
		return
	}
	t.Fatal("no callback was rate limited")
}

func TestOIDCProviderErrorLogNamesTheProvider(t *testing.T) {
	app, _, _, _ := oidcTwoProviderApp(t)
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	resp := oidcGet(t, app, "/api/v1/admin/session/oidc/callback/team?error=server_error&state=unused")
	if loc := resp.Header.Get("Location"); resp.StatusCode != fiber.StatusSeeOther || loc != "https://admin.example.test/login?sso=failed" {
		t.Fatalf("provider error callback = %d %q, want the failed sign-in page", resp.StatusCode, loc)
	}
	var record struct {
		Event       string `json:"event"`
		ProviderKey string `json:"provider_key"`
		Code        string `json:"code"`
	}
	for line := range strings.Lines(logs.String()) {
		if !strings.Contains(line, "auth.oidc.provider_error") {
			continue
		}
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("provider error log line %q: %v", line, err)
		}
	}
	if record.Event != "auth.oidc.provider_error" || record.ProviderKey != "team" || record.Code != "server_error" {
		t.Errorf("provider error log = %+v in %q, want the team key with the provider's code", record, logs.String())
	}
}
