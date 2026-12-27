package httpapi_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/auth/oidctest"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/sitecache"
)

func oidcIdentityApp(t *testing.T, opts ...func(*httpapi.Deps)) (*fiber.App, *oidctest.Provider, *pgxpool.Pool) {
	t.Helper()
	p := oidctest.New(t)
	configure := func(d *httpapi.Deps) {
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
	}
	app, pool := newApp(t, append([]func(*httpapi.Deps){configure}, opts...)...)
	return app, p, pool
}

func oidcIdentityLogin(t *testing.T, app *fiber.App) string {
	t.Helper()
	loginResp := login(t, app, "owner@example.test", sessionPassword)
	if loginResp.StatusCode != http.StatusOK {
		t.Fatalf("login status = %d", loginResp.StatusCode)
	}
	return sessionCookie(t, loginResp).Value
}

func startConnectedIdentity(t *testing.T, app *fiber.App, cookie string) (string, *http.Cookie) {
	t.Helper()
	resp := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/session/identities", cookie, true,
		`{"password":"`+sessionPassword+`"}`)
	body := readResponseBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("start connect status = %d %s, want 200", resp.StatusCode, body)
	}
	var out struct {
		Data struct {
			URL string `json:"url"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &out); err != nil || out.Data.URL == "" {
		t.Fatalf("start connect body = %s, %v", body, err)
	}
	binding := responseCookie(resp, auth.OIDCBindingCookieName)
	if binding == nil || binding.Value == "" {
		t.Fatalf("start connect binding cookie = %+v", binding)
	}
	return out.Data.URL, binding
}

func finishConnectedIdentity(t *testing.T, app *fiber.App, p *oidctest.Provider, authURL string, binding *http.Cookie, sessionCookieValue, code string, clientIP ...string) *http.Response {
	t.Helper()
	p.Issue(authURL, code, nil)
	u, err := url.Parse(authURL)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet,
		"/api/v1/admin/session/oidc/callback?code="+url.QueryEscape(code)+"&state="+url.QueryEscape(u.Query().Get("state")), nil)
	if len(clientIP) == 1 {
		req.Header.Set("X-Forwarded-For", clientIP[0])
	}
	req.AddCookie(&http.Cookie{Name: auth.OIDCBindingCookieName, Value: binding.Value})
	if sessionCookieValue != "" {
		req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: sessionCookieValue})
	}
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("connect callback: %v", err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

func TestConnectedIdentitiesOverHTTP(t *testing.T) {
	app, p, pool := oidcIdentityApp(t)
	personWithPassword(t, pool, "owner@example.test")
	cookie := oidcIdentityLogin(t, app)

	var ownerID uuid.UUID
	if err := pool.QueryRow(t.Context(), `SELECT id FROM users WHERE email = 'owner@example.test'`).Scan(&ownerID); err != nil {
		t.Fatal(err)
	}
	oauthToken := createOAuthAccessToken(t, pool, ownerID, []string{string(auth.CapPreferencesManageOwn)})

	// Bearer tokens never list, start or remove connected accounts.
	for _, call := range []struct{ method, path, body string }{
		{http.MethodGet, "/api/v1/admin/session/identities", ""},
		{http.MethodPost, "/api/v1/admin/session/identities", `{"password":"` + sessionPassword + `"}`},
		{http.MethodDelete, "/api/v1/admin/session/identities/" + "00000000-0000-0000-0000-000000000000", `{"password":"` + sessionPassword + `"}`},
	} {
		if status, body := request(t, app, call.method, call.path, adminToken, call.body); status != http.StatusForbidden {
			t.Errorf("%s with an API token = %d %s, want 403", call.method, status, body)
		}
		if status, body := request(t, app, call.method, call.path, oauthToken, call.body); status != http.StatusForbidden {
			t.Errorf("%s with a connected app's token = %d %s, want 403", call.method, status, body)
		}
	}

	if resp := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/session/identities", cookie, false,
		`{"password":"`+sessionPassword+`"}`); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("start without CSRF = %d, want 403", resp.StatusCode)
	}
	if resp := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/session/identities", cookie, true, `{}`); resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("start without proof = %d, want 422", resp.StatusCode)
	}
	if resp := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/session/identities", cookie, true,
		`{"password":"wrong password!!"}`); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("start with a wrong password = %d, want 401", resp.StatusCode)
	}

	authURL, binding := startConnectedIdentity(t, app, cookie)
	resp := finishConnectedIdentity(t, app, p, authURL, binding, cookie, "connect-1")
	if loc := resp.Header.Get("Location"); resp.StatusCode != http.StatusSeeOther || loc != "https://admin.example.test/account/security?identity=connected" {
		t.Fatalf("connect callback = %d %q, want 303 to the security page with the connected message", resp.StatusCode, loc)
	}
	if c := responseCookie(resp, auth.SessionCookieName); c != nil {
		t.Fatalf("connect callback changed the session cookie: %+v", c)
	}

	list := cookieRequest(t, app, http.MethodGet, "/api/v1/admin/session/identities", cookie, false, "")
	listBody := string(readResponseBody(t, list))
	if list.StatusCode != http.StatusOK {
		t.Fatalf("list identities = %d %s", list.StatusCode, listBody)
	}
	var accounts struct {
		Data []struct {
			ID          string `json:"id"`
			Provider    string `json:"provider"`
			Email       string `json:"email"`
			ConnectedAt string `json:"connected_at"`
			Current     bool   `json:"current"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(listBody), &accounts); err != nil {
		t.Fatalf("parse list %s: %v", listBody, err)
	}
	if len(accounts.Data) != 1 || accounts.Data[0].Provider != "Test IdP" || accounts.Data[0].Email != "ada@example.test" || accounts.Data[0].ConnectedAt == "" || !accounts.Data[0].Current {
		t.Fatalf("listed accounts = %+v", accounts.Data)
	}
	if strings.Contains(listBody, "subject-1") || strings.Contains(listBody, `"subject"`) {
		t.Fatalf("list exposes the provider subject: %s", listBody)
	}

	// Disconnecting somebody else's id and an unknown id both answer 404.
	if resp := cookieRequest(t, app, http.MethodDelete, "/api/v1/admin/session/identities/00000000-0000-0000-0000-000000000000", cookie, true,
		`{"password":"`+sessionPassword+`"}`); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("delete unknown identity = %d, want 404", resp.StatusCode)
	}
	personWithPassword(t, pool, "other@example.test")
	var othersID string
	if err := pool.QueryRow(t.Context(), `INSERT INTO user_identities (id, user_id, issuer, subject, email)
		SELECT gen_random_uuid(), id, $1, 'subject-other', email FROM users WHERE email = 'other@example.test' RETURNING id`, p.URL()).Scan(&othersID); err != nil {
		t.Fatal(err)
	}
	if resp := cookieRequest(t, app, http.MethodDelete, "/api/v1/admin/session/identities/"+othersID, cookie, true,
		`{"password":"`+sessionPassword+`"}`); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("delete somebody else's identity = %d, want 404", resp.StatusCode)
	}
	var othersLeft int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM user_identities WHERE id = $1`, othersID).Scan(&othersLeft); err != nil {
		t.Fatal(err)
	}
	if othersLeft != 1 {
		t.Fatal("somebody else's identity was removed")
	}
	if resp := cookieRequest(t, app, http.MethodDelete, "/api/v1/admin/session/identities/"+accounts.Data[0].ID, cookie, true, `{}`); resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("delete without proof = %d, want 422", resp.StatusCode)
	}
	deleteResp := cookieRequest(t, app, http.MethodDelete, "/api/v1/admin/session/identities/"+accounts.Data[0].ID, cookie, true,
		`{"password":"`+sessionPassword+`"}`)
	if deleteResp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete identity = %d %s, want 204", deleteResp.StatusCode, readResponseBody(t, deleteResp))
	}
	var disconnectRows, disconnectJobs int
	var disconnectObject string
	if err := pool.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM audit_log WHERE action = 'users.identity_disconnect' AND object_id = $1),
		(SELECT max(object_name) FROM audit_log WHERE action = 'users.identity_disconnect' AND object_id = $1),
		(SELECT count(*) FROM river_job WHERE kind = 'oidc_disconnected_mail' AND args->>'provider' = 'Test IdP' AND args->>'email' = 'ada@example.test')`,
		accounts.Data[0].ID).Scan(&disconnectRows, &disconnectObject, &disconnectJobs); err != nil {
		t.Fatal(err)
	}
	if disconnectRows != 1 || disconnectObject != "Test IdP: ada@example.test" || disconnectJobs != 1 {
		t.Errorf("disconnect audit rows = %d, object = %q, mail jobs = %d; want one of each with the provider named", disconnectRows, disconnectObject, disconnectJobs)
	}
	empty := cookieRequest(t, app, http.MethodGet, "/api/v1/admin/session/identities", cookie, false, "")
	if body := string(readResponseBody(t, empty)); empty.StatusCode != http.StatusOK || !strings.Contains(body, `"data":[]`) {
		t.Fatalf("list after disconnect = %d %s, want an empty list", empty.StatusCode, body)
	}
}

func TestConnectedIdentityWrongPasswordDisconnectKeepsTrust(t *testing.T) {
	app, p, pool := oidcIdentityApp(t)
	personWithPassword(t, pool, "owner@example.test")
	cookie := oidcIdentityLogin(t, app)
	var userID uuid.UUID
	if err := pool.QueryRow(t.Context(), `SELECT id FROM users WHERE email = 'owner@example.test'`).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	identityID := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO user_identities (id, user_id, issuer, subject, email)
		VALUES ($1, $2, $3, 'subject-1', 'ada@example.test')`, identityID, userID, p.URL()); err != nil {
		t.Fatal(err)
	}
	trustedSession := uuid.New()
	sessionHash := auth.HashToken("session" + trustedSession.String())
	if _, err := pool.Exec(t.Context(), `INSERT INTO admin_sessions (id, user_id, token_hash, expires_at, method)
		VALUES ($1, $2, $3, now() + interval '1 hour', 'trusted_browser')`, trustedSession, userID, sessionHash[:]); err != nil {
		t.Fatal(err)
	}
	trustHash := auth.HashToken("browser" + trustedSession.String())
	if _, err := pool.Exec(t.Context(), `INSERT INTO trusted_browsers (id, user_id, token_hash, expires_at)
		VALUES ($1, $2, $3, now() + interval '30 days')`, uuid.New(), userID, trustHash[:]); err != nil {
		t.Fatal(err)
	}
	left := func() (sessions, browsers, identities int) {
		t.Helper()
		if err := pool.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM admin_sessions WHERE id = $1),
			(SELECT count(*) FROM trusted_browsers WHERE user_id = $2),
			(SELECT count(*) FROM user_identities WHERE id = $3)`, trustedSession, userID, identityID).
			Scan(&sessions, &browsers, &identities); err != nil {
			t.Fatal(err)
		}
		return sessions, browsers, identities
	}

	resp := cookieRequest(t, app, http.MethodDelete, "/api/v1/admin/session/identities/"+identityID.String(), cookie, true,
		`{"password":"wrong password!!"}`)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong password disconnect = %d, want 401", resp.StatusCode)
	}
	if sessions, browsers, identities := left(); sessions != 1 || browsers != 1 || identities != 1 {
		t.Fatalf("wrong password left sessions = %d, trusted browsers = %d, identities = %d; want one of each", sessions, browsers, identities)
	}
	resp = cookieRequest(t, app, http.MethodDelete, "/api/v1/admin/session/identities/"+identityID.String(), cookie, true,
		`{"password":"`+sessionPassword+`"}`)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("disconnect = %d %s, want 204", resp.StatusCode, readResponseBody(t, resp))
	}
	if sessions, browsers, identities := left(); sessions != 0 || browsers != 0 || identities != 0 {
		t.Errorf("disconnect left sessions = %d, trusted browsers = %d, identities = %d; want none", sessions, browsers, identities)
	}
}

func TestConnectedIdentityCallbackWritesAuditAndMail(t *testing.T) {
	app, p, pool := oidcIdentityApp(t)
	personWithPassword(t, pool, "owner@example.test")
	cookie := oidcIdentityLogin(t, app)
	authURL, binding := startConnectedIdentity(t, app, cookie)
	resp := finishConnectedIdentity(t, app, p, authURL, binding, cookie, "connect-audit")
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("callback status = %d", resp.StatusCode)
	}
	var rows, jobs int
	var kind, objectName, objectID string
	if err := pool.QueryRow(t.Context(), `SELECT count(*), max(object_kind), max(object_name), max(object_id) FROM audit_log
		WHERE action = 'users.identity_connect'`).Scan(&rows, &kind, &objectName, &objectID); err != nil {
		t.Fatal(err)
	}
	if rows != 1 || kind != "identity" || objectName != "Test IdP: ada@example.test" || objectID == "" {
		t.Errorf("connect audit rows = %d, kind = %q, object = %q/%q; want one identity row", rows, kind, objectName, objectID)
	}
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM river_job WHERE kind = 'oidc_connected_mail'
		AND args->>'provider' = 'Test IdP' AND args->>'email' = 'ada@example.test'`).Scan(&jobs); err != nil {
		t.Fatal(err)
	}
	if jobs != 1 {
		t.Errorf("connect mail jobs = %d, want 1", jobs)
	}
	var leaked bool
	if err := pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM audit_log WHERE object_id LIKE '%subject-1%' OR object_name LIKE '%subject-1%')
		OR EXISTS (SELECT 1 FROM river_job WHERE kind IN ('oidc_connected_mail', 'oidc_disconnected_mail') AND args::text LIKE '%subject-1%')`).Scan(&leaked); err != nil {
		t.Fatal(err)
	}
	if leaked {
		t.Error("the audit row or mail job contains the provider subject")
	}
}

// A code alone proves a second step, not the password that a change to the ways
// of signing in needs.
func TestConnectedIdentityNeedsThePassword(t *testing.T) {
	app, _, pool := oidcIdentityApp(t)
	personWithPassword(t, pool, "owner@example.test")
	cookie := oidcIdentityLogin(t, app)
	for method, path := range map[string]string{
		http.MethodPost:   "/api/v1/admin/session/identities",
		http.MethodDelete: "/api/v1/admin/session/identities/00000000-0000-0000-0000-000000000000",
	} {
		resp := cookieRequest(t, app, method, path, cookie, true, `{"code":"123456"}`)
		if body := string(readResponseBody(t, resp)); resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "password is required") {
			t.Errorf("%s with only a code = %d %s, want 422 password is required", method, resp.StatusCode, body)
		}
	}
}

// Past the limit the callback leaves the state usable; another client under
// the limit connects with it.
func TestConnectedIdentityCallbackPastTheLimitLeavesTheStateUsable(t *testing.T) {
	trusted, err := sitecache.ParseTrustedProxies([]string{"0.0.0.0/32"}) // app.Test connects from 0.0.0.0
	if err != nil {
		t.Fatal(err)
	}
	app, p, pool := oidcIdentityApp(t, func(d *httpapi.Deps) { d.TrustedProxies = trusted })
	personWithPassword(t, pool, "owner@example.test")
	cookie := oidcIdentityLogin(t, app)
	authURL, binding := startConnectedIdentity(t, app, cookie)
	for range 30 {
		oidcGet(t, app, "/api/v1/admin/session/oidc/callback?error=server_error")
	}
	resp := finishConnectedIdentity(t, app, p, authURL, binding, cookie, "connect-limited")
	if loc := resp.Header.Get("Location"); loc != "https://admin.example.test/login?sso=rate_limited" {
		t.Errorf("connect past the limit redirects to %q, want the sign-in page with rate_limited", loc)
	}
	var states int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM oidc_sign_in_states`).Scan(&states); err != nil {
		t.Fatal(err)
	}
	if states != 1 {
		t.Fatalf("states left past the limit = %d, want 1", states)
	}
	resp = finishConnectedIdentity(t, app, p, authURL, binding, cookie, "connect-after-limit", "198.51.100.10")
	if loc := resp.Header.Get("Location"); resp.StatusCode != http.StatusSeeOther || loc != "https://admin.example.test/account/security?identity=connected" {
		t.Errorf("the same state from another client = %d %q, want the connected notice", resp.StatusCode, loc)
	}
}

func TestConnectedIdentityCallbackInAnotherBrowserReturnsToTheSecurityPage(t *testing.T) {
	app, p, pool := oidcIdentityApp(t)
	personWithPassword(t, pool, "owner@example.test")
	cookie := oidcIdentityLogin(t, app)
	authURL, binding := startConnectedIdentity(t, app, cookie)
	resp := finishConnectedIdentity(t, app, p, authURL, binding, "", "connect-other-browser")
	if loc := resp.Header.Get("Location"); resp.StatusCode != http.StatusSeeOther ||
		loc != "https://admin.example.test/account/security?identity=connect_session_invalid" {
		t.Fatalf("callback without the starting session = %d %q, want the security page refusal", resp.StatusCode, loc)
	}
	if c := responseCookie(resp, auth.SessionCookieName); c != nil {
		t.Fatalf("the refused connect changed the session cookie: %+v", c)
	}
}

func TestOIDCPolicyCountsUsersOfTheConfiguredProvider(t *testing.T) {
	app, p, pool := oidcIdentityApp(t)
	personWithPassword(t, pool, "owner@example.test")
	personWithPassword(t, pool, "former@example.test")
	if _, err := pool.Exec(t.Context(), `INSERT INTO user_identities (id, user_id, issuer, subject, email)
		SELECT gen_random_uuid(), id, CASE email WHEN 'owner@example.test' THEN $1 ELSE 'https://old-provider.example.test' END, 'subject-1', email
		FROM users WHERE email IN ('owner@example.test', 'former@example.test')`, p.URL()); err != nil {
		t.Fatal(err)
	}
	status, body := request(t, app, http.MethodGet, "/api/v1/admin/security/oidc-policy", adminToken, "")
	text := string(body)
	if status != http.StatusOK || !strings.Contains(text, `"users":1`) {
		t.Fatalf("oidc policy = %d %s, want one user of the configured provider", status, text)
	}
}

func TestConnectedIdentityStartWhenOff(t *testing.T) {
	app, pool := newApp(t)
	personWithPassword(t, pool, "owner@example.test")
	cookie := oidcIdentityLogin(t, app)
	if resp := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/session/identities", cookie, true,
		`{"password":"`+sessionPassword+`"}`); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("start without a provider = %d, want 404", resp.StatusCode)
	}
}
