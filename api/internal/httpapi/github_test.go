package httpapi_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/auth/githubtest"
	"gocms/api/internal/httpapi"
)

func githubApp(t *testing.T) (*fiber.App, *githubtest.GitHub, *pgxpool.Pool) {
	t.Helper()
	g := githubtest.New(t)
	configure := func(d *httpapi.Deps) {
		urls := g.URLs()
		if err := d.Auth.ConfigureGitHub(auth.GitHubConfig{
			ClientID: g.ClientID, ClientSecret: "secret",
			CallbackURL: "https://admin.example.test/api/v1/admin/session/oidc/callback/github",
			AdminURL:    "https://admin.example.test",
			Endpoints:   &auth.GitHubEndpoints{AuthorizeURL: urls.AuthorizeURL, TokenURL: urls.TokenURL, UserURL: urls.UserURL},
		}); err != nil {
			t.Fatal(err)
		}
	}
	app, pool := newApp(t, configure)
	return app, g, pool
}

func finishGitHubCallback(t *testing.T, app *fiber.App, g *githubtest.GitHub, authURL string, binding *http.Cookie, sessionCookieValue, code string, id any, login string) *http.Response {
	t.Helper()
	g.Issue(authURL, code, id, login)
	u, err := url.Parse(authURL)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet,
		"/api/v1/admin/session/oidc/callback/github?code="+url.QueryEscape(code)+"&state="+url.QueryEscape(u.Query().Get("state")), nil)
	req.AddCookie(&http.Cookie{Name: auth.OIDCBindingCookieName, Value: binding.Value})
	if sessionCookieValue != "" {
		req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: sessionCookieValue})
	}
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("GitHub callback: %v", err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

func TestGitHubSignInOverHTTPWithoutMainProvider(t *testing.T) {
	app, g, pool := githubApp(t)
	personWithPassword(t, pool, "owner@example.test")
	var userID string
	if err := pool.QueryRow(t.Context(), `SELECT id FROM users WHERE email = 'owner@example.test'`).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO user_identities (id, user_id, issuer, subject, email, username)
		VALUES (gen_random_uuid(), $1, 'https://github.com', '12345', '', 'octocat')`, userID); err != nil {
		t.Fatal(err)
	}

	resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/v1/admin/session/oidc/start?provider=github&redirect=/", nil))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("start status = %d, want 303", resp.StatusCode)
	}
	authURL := resp.Header.Get("Location")
	if !strings.HasPrefix(authURL, g.URLs().AuthorizeURL) || !strings.Contains(authURL, "allow_signup=false") || strings.Contains(authURL, "scope=") {
		t.Fatalf("start redirects to %q, want the fake authorize address without a scope", authURL)
	}
	binding := responseCookie(resp, auth.OIDCBindingCookieName)
	if binding == nil {
		t.Fatal("start set no binding cookie")
	}

	callback := finishGitHubCallback(t, app, g, authURL, binding, "", "signin-http", float64(12345), "octocat")
	if callback.StatusCode != http.StatusSeeOther || callback.Header.Get("Location") != "https://admin.example.test/" {
		t.Fatalf("callback = %d %q, want 303 to the admin", callback.StatusCode, callback.Header.Get("Location"))
	}
	if responseCookie(callback, auth.SessionCookieName) == nil {
		t.Fatal("callback set no session cookie")
	}
}

func TestGitHubOnlyPolicyAndProviderInfoHaveNoMainProvider(t *testing.T) {
	app, _, pool := githubApp(t)
	if _, err := pool.Exec(t.Context(), `INSERT INTO user_identities (id, user_id, issuer, subject, email, username)
		SELECT gen_random_uuid(), id, 'https://github.com', '12345', '', 'octocat' FROM users WHERE role = 'administrator' LIMIT 1`); err != nil {
		t.Fatal(err)
	}

	status, body := request(t, app, http.MethodGet, "/api/v1/admin/security/oidc-policy", adminToken, "")
	if status != http.StatusOK {
		t.Fatalf("policy status = %d %s, want 200", status, body)
	}
	var policy struct {
		Data struct {
			Provider  string `json:"provider"`
			Users     int    `json:"users"`
			Providers []struct {
				Key   string `json:"key"`
				Users int    `json:"users"`
			} `json:"providers"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &policy); err != nil {
		t.Fatal(err)
	}
	if policy.Data.Provider != "" || policy.Data.Users != 0 || len(policy.Data.Providers) != 1 ||
		policy.Data.Providers[0].Key != "github" || policy.Data.Providers[0].Users != 1 {
		t.Fatalf("policy data = %+v, want no main provider and one GitHub user", policy.Data)
	}

	resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/v1/admin/session/oidc", nil))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	var info struct {
		Data struct {
			Enabled   bool   `json:"enabled"`
			Name      string `json:"name"`
			Providers []struct {
				Key string `json:"key"`
			} `json:"providers"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		t.Fatal(err)
	}
	if !info.Data.Enabled || info.Data.Name != "" || len(info.Data.Providers) != 1 || info.Data.Providers[0].Key != "github" {
		t.Fatalf("provider info = %+v, want enabled, no main name and github", info.Data)
	}
}

func TestGitHubConnectOverHTTPAuditsTheUsername(t *testing.T) {
	app, g, pool := githubApp(t)
	personWithPassword(t, pool, "owner@example.test")
	cookie := oidcIdentityLogin(t, app)
	resp := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/session/identities", cookie, true,
		`{"password":"`+sessionPassword+`","provider":"github"}`)
	body := readResponseBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("start connect = %d %s, want 200", resp.StatusCode, body)
	}
	var out struct {
		Data struct {
			URL string `json:"url"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(out.Data.URL)
	if err != nil {
		t.Fatal(err)
	}
	if u.Query().Get("prompt") != "select_account" {
		t.Fatalf("connect authorize query = %s, want prompt=select_account", u.RawQuery)
	}
	binding := responseCookie(resp, auth.OIDCBindingCookieName)
	callback := finishGitHubCallback(t, app, g, out.Data.URL, binding, cookie, "connect-http", float64(12345), "octocat")
	if callback.StatusCode != http.StatusSeeOther || !strings.HasPrefix(callback.Header.Get("Location"), "https://admin.example.test/account/security") {
		t.Fatalf("connect callback = %d %q, want the security page", callback.StatusCode, callback.Header.Get("Location"))
	}
	var objectName string
	if err := pool.QueryRow(t.Context(), `SELECT object_name FROM audit_log WHERE action = 'users.identity_connect'`).Scan(&objectName); err != nil {
		t.Fatal(err)
	}
	if objectName != "GitHub: octocat" {
		t.Fatalf("connect audit object name = %q, want GitHub: octocat", objectName)
	}

	// Clients from before GitHub sign-in rely on an email in every item.
	old := cookieRequest(t, app, http.MethodGet, "/api/v1/admin/session/identities", cookie, false, "")
	var emailed struct{ Data []auth.ConnectedAccount }
	err = json.NewDecoder(old.Body).Decode(&emailed)
	_ = old.Body.Close()
	if err != nil || old.StatusCode != http.StatusOK || emailed.Data == nil || len(emailed.Data) != 0 {
		t.Fatalf("list without include = %d, %+v, %v; want an empty list without the GitHub account", old.StatusCode, emailed.Data, err)
	}
	list := cookieRequest(t, app, http.MethodGet, "/api/v1/admin/session/identities?include=without_email", cookie, false, "")
	listBody := string(readResponseBody(t, list))
	if list.StatusCode != http.StatusOK {
		t.Fatalf("list identities = %d %s, want 200", list.StatusCode, listBody)
	}
	if !strings.Contains(listBody, `"email":""`) || !strings.Contains(listBody, `"username":"octocat"`) {
		t.Fatalf("GitHub identity JSON = %s, want email as an empty string and username additive", listBody)
	}
}

func TestDisconnectAuditOfAnUnconfiguredProviderNeverHoldsItsIssuer(t *testing.T) {
	app, pool := newApp(t)
	personWithPassword(t, pool, "owner@example.test")
	cookie := oidcIdentityLogin(t, app)
	var identityID string
	if err := pool.QueryRow(t.Context(), `INSERT INTO user_identities (id, user_id, issuer, subject, email)
		SELECT gen_random_uuid(), id, 'https://old-provider.example.test', 'subject-1', email FROM users
		WHERE email = 'owner@example.test' RETURNING id`).Scan(&identityID); err != nil {
		t.Fatal(err)
	}
	resp := cookieRequest(t, app, http.MethodDelete, "/api/v1/admin/session/identities/"+identityID, cookie, true,
		`{"password":"`+sessionPassword+`"}`)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("disconnect = %d %s, want 204", resp.StatusCode, readResponseBody(t, resp))
	}
	var objectName string
	if err := pool.QueryRow(t.Context(), `SELECT object_name FROM audit_log WHERE action = 'users.identity_disconnect' AND object_id = $1`, identityID).Scan(&objectName); err != nil {
		t.Fatal(err)
	}
	if objectName != "owner@example.test" {
		t.Fatalf("unconfigured-provider audit object name = %q, want only the account email", objectName)
	}
}

func TestDisconnectAuditOfAnUnconfiguredGitHubProviderUsesOnlyItsUsername(t *testing.T) {
	app, pool := newApp(t)
	personWithPassword(t, pool, "owner@example.test")
	cookie := oidcIdentityLogin(t, app)
	var identityID string
	if err := pool.QueryRow(t.Context(), `INSERT INTO user_identities (id, user_id, issuer, subject, email, username)
		SELECT gen_random_uuid(), id, 'https://github.com', '12345', '', 'octocat' FROM users
		WHERE email = 'owner@example.test' RETURNING id`).Scan(&identityID); err != nil {
		t.Fatal(err)
	}
	resp := cookieRequest(t, app, http.MethodDelete, "/api/v1/admin/session/identities/"+identityID, cookie, true,
		`{"password":"`+sessionPassword+`"}`)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("disconnect = %d %s, want 204", resp.StatusCode, readResponseBody(t, resp))
	}
	var objectName string
	if err := pool.QueryRow(t.Context(), `SELECT object_name FROM audit_log WHERE action = 'users.identity_disconnect' AND object_id = $1`, identityID).Scan(&objectName); err != nil {
		t.Fatal(err)
	}
	if objectName != "octocat" {
		t.Fatalf("unconfigured-GitHub audit object name = %q, want only the account username", objectName)
	}
}
