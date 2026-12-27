package httpapi_test

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/httpapi"
)

func TestOAuthMetadata(t *testing.T) {
	app := httpapi.New(httpapi.Deps{SiteURL: "https://configured.example"})
	for _, path := range []string{
		"/.well-known/oauth-protected-resource",
		"/.well-known/oauth-authorization-server",
	} {
		req := httptest.NewRequest(http.MethodGet, "https://evil.example"+path, nil)
		req.Host = "evil.example"
		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", path, resp.StatusCode)
		}
		var document map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&document); err != nil {
			t.Fatalf("decode %s: %v", path, err)
		}
		if document["scopes_supported"] == nil {
			t.Fatalf("%s has no scopes_supported", path)
		}
		if issuer, ok := document["issuer"]; ok && issuer != "https://configured.example" {
			t.Fatalf("%s issuer = %v, want configured origin", path, issuer)
		}
	}
}

func TestOAuthTokenRejectsUnsupportedGrant(t *testing.T) {
	app := httpapi.New(httpapi.Deps{SiteURL: "https://configured.example"})
	req := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader("grant_type=nonsense"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("POST /oauth/token: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read token response: %v", err)
	}
	if resp.StatusCode != http.StatusBadRequest || string(body) != `{"error":"unsupported_grant_type"}` {
		t.Fatalf("token response = %d %s, want 400 unsupported_grant_type", resp.StatusCode, body)
	}
}

func TestOAuthEndpointsAreRateLimited(t *testing.T) {
	app := httpapi.New(httpapi.Deps{SiteURL: "https://configured.example"})
	for i := range 30 {
		req := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader("grant_type=nonsense"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("token request %d: %v", i+1, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("token request %d status = %d, want 400", i+1, resp.StatusCode)
		}
	}
	req := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader("grant_type=nonsense"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("rate-limited token request: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") == "" {
		t.Fatalf("31st token request = %d (Retry-After %q), want 429", resp.StatusCode, resp.Header.Get("Retry-After"))
	}
}

func TestOAuthDirectRequestCannotChooseRateLimitKey(t *testing.T) {
	app := httpapi.New(httpapi.Deps{SiteURL: "https://configured.example"})
	send := func(visitor string) int {
		req := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader("grant_type=nonsense"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("X-Forwarded-For", visitor)
		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("POST /oauth/token: %v", err)
		}
		defer func() { _ = resp.Body.Close() }()
		return resp.StatusCode
	}
	for i := range 30 {
		if status := send("198.51.100.20"); status != http.StatusBadRequest {
			t.Fatalf("direct request %d status = %d, want 400", i+1, status)
		}
	}
	if status := send("198.51.100.21"); status != http.StatusTooManyRequests {
		t.Fatalf("direct request with another forwarded address status = %d, want the original bucket's 429", status)
	}
}

func TestOAuthAuthorizeRendersConsentPage(t *testing.T) {
	app, pool := newApp(t)
	personWithPassword(t, pool, "oauth-consent@example.test")
	cookie := sessionCookie(t, login(t, app, "oauth-consent@example.test", sessionPassword))
	clientID := "consent-" + uuid.NewString()
	redirectURI := "https://agent.example/callback"
	if _, err := pool.Exec(t.Context(), `INSERT INTO oauth_clients (client_id, name, redirect_uris) VALUES ($1, 'Consent Client', $2)`, clientID, []string{redirectURI}); err != nil {
		t.Fatalf("create OAuth client: %v", err)
	}
	query := url.Values{
		"response_type": {"code"}, "client_id": {clientID}, "redirect_uri": {redirectURI},
		"scope": {string(auth.CapEntriesRead)}, "state": {"request-state"},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(make([]byte, 32))}, "code_challenge_method": {"S256"},
	}
	req := httptest.NewRequest(http.MethodGet, "/oauth/authorize?"+query.Encode(), nil)
	req.AddCookie(cookie)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("GET /oauth/authorize: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read consent page: %v", err)
	}
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "Authorize Consent Client") || !strings.Contains(string(body), `name="csrf_token"`) {
		t.Fatalf("consent response = %d %s, want rendered consent page", resp.StatusCode, body)
	}
}

// openConsent opens the consent page of a new app and returns the form that
// approves it.
func openConsent(t *testing.T, app *fiber.App, pool *pgxpool.Pool, cookie *http.Cookie) url.Values {
	t.Helper()
	clientID := "consent-" + uuid.NewString()
	redirectURI := "https://agent.example/callback"
	if _, err := pool.Exec(t.Context(), `INSERT INTO oauth_clients (client_id, name, redirect_uris) VALUES ($1, 'Consent Client', $2)`, clientID, []string{redirectURI}); err != nil {
		t.Fatalf("create OAuth client: %v", err)
	}
	query := url.Values{
		"response_type": {"code"}, "client_id": {clientID}, "redirect_uri": {redirectURI},
		"scope": {string(auth.CapEntriesRead)}, "state": {"request-state"},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(make([]byte, 32))}, "code_challenge_method": {"S256"},
	}
	req := httptest.NewRequest(http.MethodGet, "/oauth/authorize?"+query.Encode(), nil)
	req.AddCookie(cookie)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("GET /oauth/authorize: %v", err)
	}
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		t.Fatalf("read consent page: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET consent status = %d, want 200: %s", resp.StatusCode, body)
	}
	marker := `name="csrf_token" value="`
	start := strings.Index(string(body), marker)
	if start == -1 {
		t.Fatalf("consent page has no csrf token: %s", body)
	}
	start += len(marker)
	end := strings.Index(string(body)[start:], `"`)
	if end == -1 {
		t.Fatalf("csrf token is not terminated: %s", body)
	}
	csrf := string(body)[start : start+end]
	return url.Values{
		"client_id": {clientID}, "redirect_uri": {redirectURI}, "scope": {string(auth.CapEntriesRead)},
		"state": {"request-state"}, "code_challenge": {query.Get("code_challenge")},
		"csrf_token": {csrf}, "decision": {"allow"},
	}
}

func postConsent(t *testing.T, app *fiber.App, cookie *http.Cookie, form url.Values) int {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/oauth/authorize", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(cookie)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("POST /oauth/authorize: %v", err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode
}

func TestOAuthConsentPostRejectsIdleExpiredSession(t *testing.T) {
	app, pool := newApp(t)
	personWithPassword(t, pool, "oauth-idle@example.test")
	cookie := sessionCookie(t, login(t, app, "oauth-idle@example.test", sessionPassword))
	form := openConsent(t, app, pool, cookie)
	if _, err := pool.Exec(t.Context(), `UPDATE admin_sessions SET last_seen_at = now() - interval '2 hours 1 second'`); err != nil {
		t.Fatalf("idle out session: %v", err)
	}
	if status := postConsent(t, app, cookie, form); status != http.StatusUnauthorized {
		t.Fatalf("idle-expired consent approval = %d, want 401", status)
	}
}

func TestAuditLogRecordsTheApprovalOfAnApp(t *testing.T) {
	app, pool := newApp(t)
	personWithPassword(t, pool, "oauth-audit@example.test")
	cookie := sessionCookie(t, login(t, app, "oauth-audit@example.test", sessionPassword))
	denied := openConsent(t, app, pool, cookie)
	denied.Set("decision", "deny")
	if status := postConsent(t, app, cookie, denied); status != http.StatusSeeOther && status != http.StatusFound {
		t.Fatalf("deny = %d, want a redirect", status)
	}
	if rows := auditRows(t, pool); len(rows) != 0 {
		t.Fatalf("rows after a denial = %+v, want none", rows)
	}
	form := openConsent(t, app, pool, cookie)
	if status := postConsent(t, app, cookie, form); status != http.StatusSeeOther && status != http.StatusFound {
		t.Fatalf("allow = %d, want a redirect", status)
	}
	rows := auditRows(t, pool)
	if len(rows) != 1 || rows[0].Action != "tokens.oauth_grant_create" || rows[0].ObjectKind != "oauth_grant" || rows[0].ObjectID != form.Get("client_id") || rows[0].Actor == nil || rows[0].Actor.Name != "Person" || rows[0].ObjectName != "Consent Client" {
		t.Fatalf("rows = %+v, want one tokens.oauth_grant_create of %s", rows, form.Get("client_id"))
	}
}
