package httpapi_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
	"gocms/api/internal/auth/oidctest"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/testdb"
)

func oidcApp(t *testing.T) (*fiber.App, *oidctest.Provider) {
	t.Helper()
	p := oidctest.New(t)
	app, _ := newApp(t, func(d *httpapi.Deps) {
		if err := d.Auth.ConfigureOIDC(auth.OIDCConfig{
			Name: "Test IdP", IssuerURL: p.URL(), ClientID: p.ClientID, ClientSecret: "secret",
			CallbackURL: "https://admin.example.test/api/v1/admin/session/oidc/callback",
			AdminURL:    "https://admin.example.test",
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := d.Auth.PutOIDCPolicy(t.Context(), auth.OIDCPolicy{DefaultRole: auth.RoleContributor}); err != nil {
			t.Fatal(err)
		}
	})
	return app, p
}

func oidcGet(t *testing.T, app *fiber.App, target string, cookies ...*http.Cookie) *http.Response {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("GET %s: %v", target, err)
	}
	return resp
}

func responseCookie(resp *http.Response, name string) *http.Cookie {
	for _, c := range resp.Cookies() {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func TestOIDCSignInOverHTTP(t *testing.T) {
	app, p := oidcApp(t)

	resp := oidcGet(t, app, "/api/v1/admin/session/oidc")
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
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil || !info.Data.Enabled || info.Data.Name != "Test IdP" ||
		len(info.Data.Providers) != 1 || info.Data.Providers[0].Key != "main" || info.Data.Providers[0].Name != "Test IdP" {
		t.Fatalf("provider info = %+v, %v", info, err)
	}

	resp = oidcGet(t, app, "/api/v1/admin/session/oidc/start?redirect="+url.QueryEscape("//evil.example.test"))
	if resp.StatusCode != fiber.StatusUnprocessableEntity {
		t.Fatalf("unsafe redirect status = %d, want 422", resp.StatusCode)
	}

	resp = oidcGet(t, app, "/api/v1/admin/session/oidc/start?redirect=/media")
	if resp.StatusCode != fiber.StatusSeeOther {
		t.Fatalf("start status = %d, want 303", resp.StatusCode)
	}
	binding := responseCookie(resp, auth.OIDCBindingCookieName)
	if binding == nil || !binding.HttpOnly || binding.SameSite != http.SameSiteLaxMode || binding.Path != "/api/v1/admin/session/oidc" {
		t.Fatalf("binding cookie = %+v, want HttpOnly, SameSite=Lax, scoped to the oidc path", binding)
	}
	authURL := resp.Header.Get("Location")
	if !strings.HasPrefix(authURL, p.URL()+"/authorize?") {
		t.Fatalf("Location = %q, want the provider's authorize endpoint", authURL)
	}
	state, _ := url.Parse(authURL)
	p.Issue(authURL, "code-1", nil)
	callback := "/api/v1/admin/session/oidc/callback?code=code-1&state=" + url.QueryEscape(state.Query().Get("state"))

	// Without the binding cookie the callback fails and leaves the state alone.
	resp = oidcGet(t, app, callback)
	if loc := resp.Header.Get("Location"); loc != "https://admin.example.test/login?sso=expired" {
		t.Fatalf("callback without cookie Location = %q", loc)
	}
	if responseCookie(resp, auth.SessionCookieName) != nil {
		t.Fatal("callback without cookie set a session cookie")
	}

	resp = oidcGet(t, app, callback, &http.Cookie{Name: auth.OIDCBindingCookieName, Value: binding.Value})
	if loc := resp.Header.Get("Location"); loc != "https://admin.example.test/media" {
		t.Fatalf("callback Location = %q, want the return target", loc)
	}
	session := responseCookie(resp, auth.SessionCookieName)
	if session == nil || session.Value == "" {
		t.Fatal("callback set no session cookie")
	}
	if cleared := responseCookie(resp, auth.OIDCBindingCookieName); cleared == nil || cleared.Value != "" {
		t.Fatalf("binding cookie not cleared: %+v", cleared)
	}
	resp = oidcGet(t, app, "/api/v1/admin/session", &http.Cookie{Name: auth.SessionCookieName, Value: session.Value})
	if resp.StatusCode != fiber.StatusOK {
		t.Fatalf("GET session with the new cookie = %d, want 200", resp.StatusCode)
	}

	// The provider reporting an error, such as the user cancelling, is not a server failure.
	resp = oidcGet(t, app, "/api/v1/admin/session/oidc/callback?error=access_denied")
	if loc := resp.Header.Get("Location"); loc != "https://admin.example.test/login?sso=cancelled" {
		t.Fatalf("cancelled Location = %q", loc)
	}
}

func TestOIDCRoutesWhenOff(t *testing.T) {
	app, _ := newApp(t)
	for _, path := range []string{"/api/v1/admin/session/oidc/start", "/api/v1/admin/session/oidc/callback?code=x&state=y"} {
		if resp := oidcGet(t, app, path); resp.StatusCode != fiber.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", path, resp.StatusCode)
		}
	}
	status, body := request(t, app, http.MethodGet, "/api/v1/admin/security/oidc-policy", adminToken, "")
	if status != fiber.StatusOK || !strings.Contains(string(body), `"provider":""`) {
		t.Errorf("GET oidc-policy = %d %s", status, body)
	}
	status, body = request(t, app, http.MethodPut, "/api/v1/admin/security/oidc-policy", adminToken,
		`{"allowed_domains":["example.com"],"default_role":"administrator","invite_only":true,"link_verified_email":false}`)
	if status != fiber.StatusUnprocessableEntity {
		t.Errorf("PUT administrator default role = %d %s, want 422", status, body)
	}
}

func TestOIDCStartRedirectsWhenTheProviderIsDown(t *testing.T) {
	down := httptest.NewServer(http.NotFoundHandler())
	issuer := down.URL
	down.Close()
	app, _ := newApp(t, func(d *httpapi.Deps) {
		if err := d.Auth.ConfigureOIDC(auth.OIDCConfig{
			Name: "Test IdP", IssuerURL: issuer, ClientID: "client", ClientSecret: "secret",
			CallbackURL: "https://admin.example.test/api/v1/admin/session/oidc/callback",
			AdminURL:    "https://admin.example.test",
		}); err != nil {
			t.Fatal(err)
		}
	})
	resp := oidcGet(t, app, "/api/v1/admin/session/oidc/start?redirect=/media")
	if loc := resp.Header.Get("Location"); resp.StatusCode != fiber.StatusSeeOther || loc != "https://admin.example.test/login?sso=failed" {
		t.Fatalf("start with the provider down = %d %q, want 303 to the sign-in page with sso=failed", resp.StatusCode, loc)
	}
}

// A provider sign-in that still needs the two-step code must keep the page the
// editor started from, so the code step can return there (#309).
func TestOIDCTwoFactorSignInKeepsTheReturnPath(t *testing.T) {
	p := oidctest.New(t)
	app, pool := newApp(t, func(d *httpapi.Deps) {
		d.TwoFactorEnabled = true
		if err := d.Auth.ConfigureTwoFactor("test-only two-factor key", "Test CMS"); err != nil {
			t.Fatal(err)
		}
		if err := d.Auth.ConfigureOIDC(auth.OIDCConfig{
			Name: "Test IdP", IssuerURL: p.URL(), ClientID: p.ClientID, ClientSecret: "secret",
			CallbackURL: "https://admin.example.test/api/v1/admin/session/oidc/callback",
			AdminURL:    "https://admin.example.test",
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := d.Auth.PutOIDCPolicy(t.Context(), auth.OIDCPolicy{DefaultRole: auth.RoleContributor}); err != nil {
			t.Fatal(err)
		}
	})
	signIn := func(code, redirect string) string {
		t.Helper()
		resp := oidcGet(t, app, "/api/v1/admin/session/oidc/start?redirect="+url.QueryEscape(redirect))
		binding := responseCookie(resp, auth.OIDCBindingCookieName)
		authURL := resp.Header.Get("Location")
		if binding == nil || authURL == "" {
			t.Fatalf("start status = %d, no binding cookie or Location", resp.StatusCode)
		}
		state, _ := url.Parse(authURL)
		p.Issue(authURL, code, nil)
		resp = oidcGet(t, app, "/api/v1/admin/session/oidc/callback?code="+code+"&state="+url.QueryEscape(state.Query().Get("state")),
			&http.Cookie{Name: auth.OIDCBindingCookieName, Value: binding.Value})
		return resp.Header.Get("Location")
	}

	// The first sign-in creates the account; then it turns two-step on.
	if loc := signIn("code-1", "/"); loc != "https://admin.example.test/" {
		t.Fatalf("first sign-in Location = %q", loc)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO user_totp (user_id, secret_ciphertext, recovery_code_hashes, enabled)
		SELECT id, 'unused-ciphertext', '[]'::jsonb, true FROM users WHERE email = 'ada@example.test'`); err != nil {
		t.Fatal(err)
	}

	want := "https://admin.example.test/login?redirect=" + url.QueryEscape("/redirects?tab=not-found") + "&sso=two_factor"
	if loc := signIn("code-2", "/redirects?tab=not-found"); loc != want {
		t.Fatalf("two-step sign-in Location = %q, want %q", loc, want)
	}
}

func TestOIDCStartRedirectsWhenRateLimited(t *testing.T) {
	app, _ := oidcApp(t)
	const start = "/api/v1/admin/session/oidc/start"
	for i := range 30 {
		if loc := oidcGet(t, app, start).Header.Get("Location"); strings.Contains(loc, "sso=") {
			t.Fatalf("start %d Location = %q, want the provider", i+1, loc)
		}
	}
	resp := oidcGet(t, app, start)
	if loc := resp.Header.Get("Location"); resp.StatusCode != fiber.StatusSeeOther || loc != "https://admin.example.test/login?sso=rate_limited" {
		t.Fatalf("start over the limit = %d %q, want 303 to the sign-in page with sso=rate_limited", resp.StatusCode, loc)
	}
}

func TestOIDCCallbackProviderErrors(t *testing.T) {
	app, _ := oidcApp(t)
	for code, want := range map[string]string{
		"access_denied":           "cancelled",
		"server_error":            "failed",
		"temporarily_unavailable": "failed",
		"unauthorized_client":     "failed",
	} {
		resp := oidcGet(t, app, "/api/v1/admin/session/oidc/callback?error="+code)
		if loc := resp.Header.Get("Location"); loc != "https://admin.example.test/login?sso="+want {
			t.Errorf("error=%s Location = %q, want sso=%s", code, loc, want)
		}
	}
}

func TestOIDCCallbackLimitComesBeforeProviderErrors(t *testing.T) {
	app, _ := oidcApp(t)
	const callback = "/api/v1/admin/session/oidc/callback?error="
	for range 30 {
		oidcGet(t, app, callback+"server_error")
	}
	for code, want := range map[string]string{"server_error": "rate_limited", "access_denied": "cancelled"} {
		if loc := oidcGet(t, app, callback+code).Header.Get("Location"); loc != "https://admin.example.test/login?sso="+want {
			t.Errorf("error=%s over the limit Location = %q, want sso=%s", code, loc, want)
		}
	}
}

func TestOIDCSignInThenTwoFactorCode(t *testing.T) {
	p := oidctest.New(t)
	var store *auth.Store
	app, pool := newApp(t, func(d *httpapi.Deps) {
		store = d.Auth
		d.TwoFactorEnabled = true
		if err := d.Auth.ConfigureTwoFactor("test-only two-factor key", "Test CMS"); err != nil {
			t.Fatal(err)
		}
		if err := d.Auth.ConfigureOIDC(auth.OIDCConfig{
			Name: "Test IdP", IssuerURL: p.URL(), ClientID: p.ClientID, ClientSecret: "secret",
			CallbackURL: "https://admin.example.test/api/v1/admin/session/oidc/callback",
			AdminURL:    "https://admin.example.test",
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := d.Auth.PutOIDCPolicy(t.Context(), auth.OIDCPolicy{LinkVerifiedEmail: true, DefaultRole: auth.RoleContributor}); err != nil {
			t.Fatal(err)
		}
	})
	u, err := store.CreateUser(t.Context(), "ada@example.test", "Ada", auth.RoleEditor)
	if err != nil {
		t.Fatal(err)
	}
	enrollment, err := store.StartTwoFactorEnrollment(t.Context(), u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE user_totp SET enabled = true WHERE user_id = $1`, u.ID); err != nil {
		t.Fatal(err)
	}

	resp := oidcGet(t, app, "/api/v1/admin/session/oidc/start")
	binding := responseCookie(resp, auth.OIDCBindingCookieName)
	authURL := resp.Header.Get("Location")
	started, err := url.Parse(authURL)
	if err != nil || binding == nil {
		t.Fatalf("start = %d %q, binding %v", resp.StatusCode, authURL, binding)
	}
	p.Issue(authURL, "code", nil)
	resp = oidcGet(t, app, "/api/v1/admin/session/oidc/callback?code=code&state="+url.QueryEscape(started.Query().Get("state")),
		&http.Cookie{Name: auth.OIDCBindingCookieName, Value: binding.Value})
	pending := responseCookie(resp, auth.SessionCookieName)
	if loc := resp.Header.Get("Location"); loc != "https://admin.example.test/login?sso=two_factor" || pending == nil {
		t.Fatalf("callback Location = %q, session cookie %v; want the code step with a pending session", loc, pending)
	}
	pendingCookie := &http.Cookie{Name: auth.SessionCookieName, Value: pending.Value}
	if resp := oidcGet(t, app, "/api/v1/admin/session", pendingCookie); resp.StatusCode != fiber.StatusUnauthorized {
		t.Fatalf("GET session before the code = %d, want 401", resp.StatusCode)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/session/two-factor",
		strings.NewReader(`{"recovery_code":"`+enrollment.RecoveryCodes[0]+`"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(auth.CSRFHeader, "1")
	req.AddCookie(pendingCookie)
	resp, err = app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	verified := responseCookie(resp, auth.SessionCookieName)
	if resp.StatusCode != fiber.StatusOK || verified == nil || verified.Value == pending.Value {
		t.Fatalf("code step = %d, session cookie %v; want 200 and a new session", resp.StatusCode, verified)
	}
	if resp := oidcGet(t, app, "/api/v1/admin/session", &http.Cookie{Name: auth.SessionCookieName, Value: verified.Value}); resp.StatusCode != fiber.StatusOK {
		t.Fatalf("GET session after the code = %d, want 200", resp.StatusCode)
	}
}

func TestOIDCPolicyWriteRefusesScopedTokens(t *testing.T) {
	app, pool := newApp(t)
	adminID := testdb.User(t, pool, "administrator")
	scoped := scopedToken(t, pool, adminID, auth.CapSettingsManage)
	body := `{"allowed_domains":["example.com"],"default_role":"author","invite_only":true,"link_verified_email":false}`

	status, raw := request(t, app, http.MethodPut, "/api/v1/admin/security/oidc-policy", scoped, body)
	if status != fiber.StatusForbidden {
		t.Fatalf("scoped token PUT oidc-policy = %d %s, want 403", status, raw)
	}
	status, raw = request(t, app, http.MethodPut, "/api/v1/admin/security/oidc-policy", adminToken, body)
	if status != fiber.StatusOK {
		t.Fatalf("unscoped token PUT oidc-policy = %d %s, want 200", status, raw)
	}
}
