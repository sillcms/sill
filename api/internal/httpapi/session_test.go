package httpapi_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/sitecache"
)

const sessionPassword = "correct horse battery"

func personWithPassword(t *testing.T, pool *pgxpool.Pool, email string) {
	t.Helper()
	store := auth.NewStore(pool)
	if _, err := store.CreateUser(t.Context(), email, "Person", auth.RoleEditor); err != nil {
		t.Fatalf("create user: %v", err)
	}
	token, _, err := store.CreateResetToken(t.Context(), email)
	if err != nil {
		t.Fatalf("reset token: %v", err)
	}
	if err := store.ResetPassword(t.Context(), token, sessionPassword); err != nil {
		t.Fatalf("set password: %v", err)
	}
}

// cookieRequest sends a request carrying the session cookie (when set) and the
// CSRF header (when csrf is true).
func cookieRequest(t *testing.T, app *fiber.App, method, path, cookie string, csrf bool, body string) *http.Response {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, reader)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if cookie != "" {
		req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: cookie})
	}
	if csrf {
		req.Header.Set(auth.CSRFHeader, "1")
	}
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func login(t *testing.T, app *fiber.App, email, password string) *http.Response {
	t.Helper()
	return cookieRequest(t, app, http.MethodPost, "/api/v1/admin/session", "", true,
		`{"email":"`+email+`","password":"`+password+`"}`)
}

func sessionCookie(t *testing.T, resp *http.Response) *http.Cookie {
	t.Helper()
	for _, c := range resp.Cookies() {
		if c.Name == auth.SessionCookieName {
			return c
		}
	}
	t.Fatalf("no %s cookie in response (status %d)", auth.SessionCookieName, resp.StatusCode)
	return nil
}

func TestSessionLoginAndLogout(t *testing.T) {
	app, pool := newApp(t)
	personWithPassword(t, pool, "editor@example.test")

	if resp := login(t, app, "editor@example.test", "wrong password!!"); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong password status = %d, want 401", resp.StatusCode)
	}
	resp := login(t, app, "editor@example.test", sessionPassword)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login status = %d, want 200", resp.StatusCode)
	}
	c := sessionCookie(t, resp)
	if !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.Secure {
		t.Fatalf("cookie HttpOnly=%v SameSite=%v Secure=%v, want HttpOnly, Lax and not Secure over http", c.HttpOnly, c.SameSite, c.Secure)
	}

	me := cookieRequest(t, app, http.MethodGet, "/api/v1/admin/session", c.Value, false, "")
	body, _ := io.ReadAll(me.Body)
	if me.StatusCode != http.StatusOK || !strings.Contains(string(body), "editor@example.test") {
		t.Fatalf("GET session = %d %s, want the editor", me.StatusCode, body)
	}
	if r := cookieRequest(t, app, http.MethodGet, "/api/v1/admin/entries", c.Value, false, ""); r.StatusCode != http.StatusOK {
		t.Fatalf("cookie GET entries = %d, want 200", r.StatusCode)
	}

	if r := cookieRequest(t, app, http.MethodDelete, "/api/v1/admin/session", c.Value, true, ""); r.StatusCode != http.StatusNoContent {
		t.Fatalf("logout = %d, want 204", r.StatusCode)
	}
	if r := cookieRequest(t, app, http.MethodGet, "/api/v1/admin/session", c.Value, false, ""); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("GET session after logout = %d, want 401", r.StatusCode)
	}
}

func TestSessionCookieSecureOverHTTPS(t *testing.T) {
	app, pool := newApp(t)
	personWithPassword(t, pool, "secure@example.test")
	req := httptest.NewRequest(http.MethodPost, "https://cms.example.test/api/v1/admin/session",
		strings.NewReader(`{"email":"secure@example.test","password":"`+sessionPassword+`"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(auth.CSRFHeader, "1")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	defer resp.Body.Close()
	if c := sessionCookie(t, resp); !c.Secure {
		t.Fatal("cookie set over https is not Secure")
	}
}

func TestSessionCookieNeedsCSRFHeaderToChangeState(t *testing.T) {
	app, pool := newApp(t)
	personWithPassword(t, pool, "csrf@example.test")
	c := sessionCookie(t, login(t, app, "csrf@example.test", sessionPassword))

	body := `{"type":"post","lang":"en","slug":"x","title":"X","status":"draft"}`
	if r := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/entries", c.Value, false, body); r.StatusCode != http.StatusForbidden {
		t.Fatalf("cookie POST without CSRF header = %d, want 403", r.StatusCode)
	}
	if r := cookieRequest(t, app, http.MethodDelete, "/api/v1/admin/session", c.Value, false, ""); r.StatusCode != http.StatusForbidden {
		t.Fatalf("cookie logout without CSRF header = %d, want 403", r.StatusCode)
	}
	if r := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/entries", c.Value, true, body); r.StatusCode == http.StatusForbidden || r.StatusCode == http.StatusUnauthorized {
		t.Fatalf("cookie POST with CSRF header = %d, want it past auth", r.StatusCode)
	}
	if r := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/session", "", false,
		`{"email":"csrf@example.test","password":"`+sessionPassword+`"}`); r.StatusCode != http.StatusForbidden {
		t.Fatalf("login without CSRF header = %d, want 403", r.StatusCode)
	}
	if status, _ := request(t, app, http.MethodPost, "/api/v1/admin/entries", adminToken, body); status == http.StatusForbidden {
		t.Fatal("bearer token request needed the CSRF header")
	}
}

func TestExpiredSessionIsRejected(t *testing.T) {
	app, pool := newApp(t)
	personWithPassword(t, pool, "expired@example.test")
	c := sessionCookie(t, login(t, app, "expired@example.test", sessionPassword))
	if _, err := pool.Exec(t.Context(), `UPDATE admin_sessions SET expires_at = now() - interval '1 second'`); err != nil {
		t.Fatalf("expire session: %v", err)
	}
	if r := cookieRequest(t, app, http.MethodGet, "/api/v1/admin/session", c.Value, false, ""); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expired session = %d, want 401", r.StatusCode)
	}
}

func TestLoginRateLimits(t *testing.T) {
	app, pool := newApp(t)
	personWithPassword(t, pool, "target@example.test")
	for i := range 10 {
		r := login(t, app, "target@example.test", "wrong password!!")
		if r.StatusCode != http.StatusUnauthorized {
			t.Fatalf("attempt %d = %d, want 401", i+1, r.StatusCode)
		}
		if i == 0 {
			if r.Header.Get("RateLimit-Limit") != "10" || r.Header.Get("RateLimit-Remaining") != "9" || r.Header.Get("RateLimit-Reset") == "" {
				t.Fatalf("first attempt rate headers = %s/%s/%s, want 10/9/<seconds>", r.Header.Get("RateLimit-Limit"), r.Header.Get("RateLimit-Remaining"), r.Header.Get("RateLimit-Reset"))
			}
		}
	}
	r := login(t, app, "target@example.test", sessionPassword)
	if r.StatusCode != http.StatusTooManyRequests || r.Header.Get("Retry-After") == "" {
		t.Fatalf("11th attempt for one email = %d (Retry-After %q), want 429 with Retry-After", r.StatusCode, r.Header.Get("Retry-After"))
	}
	if r.Header.Get("RateLimit-Limit") != "10" || r.Header.Get("RateLimit-Remaining") != "0" || r.Header.Get("RateLimit-Reset") == "" {
		t.Fatalf("429 rate headers = %s/%s/%s, want 10/0/<seconds>", r.Header.Get("RateLimit-Limit"), r.Header.Get("RateLimit-Remaining"), r.Header.Get("RateLimit-Reset"))
	}

	// The same client address has now made 11 attempts; nine more fill its
	// limit of 20 even though each uses a fresh email.
	for i := range 9 {
		r := login(t, app, "other"+string(rune('a'+i))+"@example.test", "x")
		if r.StatusCode != http.StatusUnauthorized {
			t.Fatalf("other email attempt %d = %d, want 401", i+1, r.StatusCode)
		}
		if i == 8 && (r.Header.Get("RateLimit-Limit") != "20" || r.Header.Get("RateLimit-Remaining") != "0") {
			t.Fatalf("20th attempt rate headers = %s/%s, want the nearly exhausted per-address 20/0", r.Header.Get("RateLimit-Limit"), r.Header.Get("RateLimit-Remaining"))
		}
	}
	if r := login(t, app, "fresh@example.test", "x"); r.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("21st attempt from one address = %d, want 429", r.StatusCode)
	}
}

func TestPasswordResetEndpointIsSingleUse(t *testing.T) {
	app, pool := newApp(t)
	store := auth.NewStore(pool)
	if _, err := store.CreateUser(t.Context(), "reset@example.test", "Reset", auth.RoleAuthor); err != nil {
		t.Fatalf("create user: %v", err)
	}
	token, _, err := store.CreateResetToken(t.Context(), "reset@example.test")
	if err != nil {
		t.Fatalf("reset token: %v", err)
	}
	body := `{"token":"` + token + `","password":"a brand new password"}`
	if r := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/password-reset", "", true, body); r.StatusCode != http.StatusNoContent {
		t.Fatalf("reset = %d, want 204", r.StatusCode)
	}
	if r := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/password-reset", "", true, body); r.StatusCode != http.StatusBadRequest {
		t.Fatalf("second reset = %d, want 400", r.StatusCode)
	}
	if r := login(t, app, "reset@example.test", "a brand new password"); r.StatusCode != http.StatusOK {
		t.Fatalf("login with new password = %d, want 200", r.StatusCode)
	}
}

// Behind a trusted proxy every login arrives from the proxy's address; the
// per-address limit must follow X-Forwarded-For instead of locking out the
// whole site.
func TestLoginRateLimitUsesForwardedClientBehindTrustedProxy(t *testing.T) {
	trusted, err := sitecache.ParseTrustedProxies([]string{"0.0.0.0/32"}) // app.Test connects from 0.0.0.0
	if err != nil {
		t.Fatal(err)
	}
	app, _ := newApp(t, func(d *httpapi.Deps) { d.TrustedProxies = trusted })
	attempt := func(client string, i int) int {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/session",
			strings.NewReader(`{"email":"p`+string(rune('a'+i))+`@example.test","password":"x"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(auth.CSRFHeader, "1")
		req.Header.Set("X-Forwarded-For", client)
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	for i := range 20 {
		if got := attempt("203.0.113.1", i); got != http.StatusUnauthorized {
			t.Fatalf("attempt %d from the first client = %d, want 401", i+1, got)
		}
	}
	if got := attempt("203.0.113.1", 20); got != http.StatusTooManyRequests {
		t.Fatalf("21st attempt from the first client = %d, want 429", got)
	}
	if got := attempt("203.0.113.2", 21); got != http.StatusUnauthorized {
		t.Fatalf("second client behind the same proxy = %d, want 401", got)
	}
}

func TestSessionCookieSecureBehindTLSProxy(t *testing.T) {
	app, pool := newApp(t, func(d *httpapi.Deps) { d.SiteURL = "https://cms.example.test" })
	personWithPassword(t, pool, "proxied@example.test")
	resp := login(t, app, "proxied@example.test", sessionPassword)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login = %d, want 200", resp.StatusCode)
	}
	if c := sessionCookie(t, resp); !c.Secure {
		t.Fatal("cookie for an https site, reached over plain http from its proxy, is not Secure")
	}
}
