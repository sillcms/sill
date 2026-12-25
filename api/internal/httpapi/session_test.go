package httpapi_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base32"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/sitecache"
	"gocms/api/internal/testdb"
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
	assertSessionCookiePaths(t, resp, "/", "/api/v1/admin")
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
	} else {
		assertSessionCookiePaths(t, r, "/", "/api/v1/admin")
	}
	if r := cookieRequest(t, app, http.MethodGet, "/api/v1/admin/session", c.Value, false, ""); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("GET session after logout = %d, want 401", r.StatusCode)
	}
}

func assertSessionCookiePaths(t *testing.T, resp *http.Response, want ...string) {
	t.Helper()
	var got []string
	for _, cookie := range resp.Cookies() {
		if cookie.Name == auth.SessionCookieName {
			got = append(got, cookie.Path)
		}
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("%s cookie paths = %v, want %v (raw Set-Cookie %v)", auth.SessionCookieName, got, want, resp.Header.Values("Set-Cookie"))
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

// loginFrom signs in through a trusted proxy that forwards client.
func loginFrom(t *testing.T, app *fiber.App, client, email, password string) int {
	t.Helper()
	body, err := json.Marshal(map[string]string{"email": email, "password": password})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/session", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(auth.CSRFHeader, "1")
	req.Header.Set("X-Forwarded-For", client)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	if err := resp.Body.Close(); err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode
}

func newProxiedApp(t *testing.T) (*fiber.App, *pgxpool.Pool) {
	t.Helper()
	trusted, err := sitecache.ParseTrustedProxies([]string{"0.0.0.0/32"}) // app.Test connects from 0.0.0.0
	if err != nil {
		t.Fatal(err)
	}
	return newApp(t, func(d *httpapi.Deps) { d.TrustedProxies = trusted })
}

// A stranger who keeps the per-email limit full from their own address must
// not keep the owner, signing in from elsewhere with the right password, out.
func TestLoginEmailLimitCountsEachClientSeparately(t *testing.T) {
	app, pool := newProxiedApp(t)
	personWithPassword(t, pool, "owner@example.test")
	for i := range 10 {
		if got := loginFrom(t, app, "203.0.113.1", "owner@example.test", "wrong password!!"); got != http.StatusUnauthorized {
			t.Fatalf("stranger attempt %d = %d, want 401", i+1, got)
		}
	}
	if got := loginFrom(t, app, "203.0.113.1", "owner@example.test", sessionPassword); got != http.StatusTooManyRequests {
		t.Fatalf("stranger's 11th attempt = %d, want 429", got)
	}
	if got := loginFrom(t, app, "198.51.100.7", "owner@example.test", sessionPassword); got != http.StatusOK {
		t.Fatalf("owner from another address = %d, want 200", got)
	}
}

// An IPv6 client can pick a fresh address in its /64 for every guess; the
// password lockout counts the /64, as the rate limiter does.
func TestPasswordLockoutFoldsIPv6ToItsPrefix(t *testing.T) {
	app, pool := newProxiedApp(t)
	personWithPassword(t, pool, "v6@example.test")
	if _, err := pool.Exec(context.Background(), `UPDATE password_policy SET lockout_attempts = 3, lockout_minutes = 15 WHERE id`); err != nil {
		t.Fatal(err)
	}
	for i, client := range []string{"2001:db8:1:1::1", "2001:db8:1:1::2", "2001:db8:1:1::3"} {
		if got := loginFrom(t, app, client, "v6@example.test", "wrong password!!"); got != http.StatusUnauthorized {
			t.Fatalf("guess %d from %s = %d, want 401", i+1, client, got)
		}
	}
	if got := loginFrom(t, app, "2001:db8:1:1::4", "v6@example.test", sessionPassword); got != http.StatusTooManyRequests {
		t.Fatalf("fresh address in the same /64 = %d, want 429 (locked)", got)
	}
	if got := loginFrom(t, app, "2001:db8:1:2::1", "v6@example.test", sessionPassword); got != http.StatusOK {
		t.Fatalf("address in another /64 = %d, want 200", got)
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

func TestSessionListRevokeAndLoginHistory(t *testing.T) {
	app, pool := newApp(t)
	personWithPassword(t, pool, "sessions@example.test")
	if r := login(t, app, "sessions@example.test", "wrong password!!"); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong password = %d, want 401", r.StatusCode)
	}
	first := sessionCookie(t, login(t, app, "sessions@example.test", sessionPassword))
	second := sessionCookie(t, login(t, app, "sessions@example.test", sessionPassword))

	resp := cookieRequest(t, app, http.MethodGet, "/api/v1/admin/sessions", second.Value, false, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list sessions = %d, want 200", resp.StatusCode)
	}
	var listed struct {
		Data []struct {
			ID        string `json:"id"`
			Current   bool   `json:"current"`
			Device    string `json:"device"`
			IPAddress string `json:"ip_address"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&listed); err != nil {
		t.Fatalf("decode sessions: %v", err)
	}
	if len(listed.Data) != 2 || !listed.Data[0].Current {
		t.Fatalf("sessions = %+v, want two with the current one first", listed.Data)
	}
	var firstID, secondID string
	for _, sess := range listed.Data {
		if sess.Current {
			secondID = sess.ID
		} else {
			firstID = sess.ID
		}
		if sess.Device == "" || sess.IPAddress == "" {
			t.Errorf("session missing device or IP: %+v", sess)
		}
	}
	if firstID == "" || secondID == "" || firstID == secondID {
		t.Fatalf("session ids = %q/%q", firstID, secondID)
	}

	if r := cookieRequest(t, app, http.MethodDelete, "/api/v1/admin/sessions/"+firstID, second.Value, true, ""); r.StatusCode != http.StatusNoContent {
		t.Fatalf("revoke first session = %d, want 204", r.StatusCode)
	}
	if r := cookieRequest(t, app, http.MethodGet, "/api/v1/admin/session", first.Value, false, ""); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("revoked first session = %d, want 401", r.StatusCode)
	}
	if r := cookieRequest(t, app, http.MethodGet, "/api/v1/admin/session", second.Value, false, ""); r.StatusCode != http.StatusOK {
		t.Fatalf("second session = %d, want 200", r.StatusCode)
	}

	resp = cookieRequest(t, app, http.MethodGet, "/api/v1/admin/login-history", second.Value, false, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login history = %d, want 200", resp.StatusCode)
	}
	var history struct {
		Data []struct {
			Email   string `json:"email"`
			Success bool   `json:"success"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&history); err != nil {
		t.Fatalf("decode login history: %v", err)
	}
	var failures, successes int
	for _, entry := range history.Data {
		if entry.Email != "sessions@example.test" {
			t.Errorf("history email = %q", entry.Email)
		}
		if entry.Success {
			successes++
		} else {
			failures++
		}
	}
	if failures != 1 || successes != 2 {
		t.Fatalf("history successes/failures = %d/%d, want 2/1", successes, failures)
	}
}

func TestSessionOwnershipAcrossUsers(t *testing.T) {
	app, pool := newApp(t)
	personWithPassword(t, pool, "first@example.test")
	personWithPassword(t, pool, "second@example.test")
	firstCookie := sessionCookie(t, login(t, app, "first@example.test", sessionPassword))
	secondCookie := sessionCookie(t, login(t, app, "second@example.test", sessionPassword))

	resp := cookieRequest(t, app, http.MethodGet, "/api/v1/admin/sessions", secondCookie.Value, false, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list second user's sessions = %d, want 200", resp.StatusCode)
	}
	var secondListed struct {
		Data []struct {
			ID      string `json:"id"`
			Current bool   `json:"current"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&secondListed); err != nil {
		t.Fatalf("decode second user's sessions: %v", err)
	}
	if len(secondListed.Data) != 1 || !secondListed.Data[0].Current {
		t.Fatalf("second user's sessions = %+v, want only the current session", secondListed.Data)
	}
	secondSessionID := secondListed.Data[0].ID

	resp = cookieRequest(t, app, http.MethodGet, "/api/v1/admin/sessions", firstCookie.Value, false, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list first user's sessions = %d, want 200", resp.StatusCode)
	}
	var firstListed struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&firstListed); err != nil {
		t.Fatalf("decode first user's sessions: %v", err)
	}
	if len(firstListed.Data) != 1 || firstListed.Data[0].ID == secondSessionID {
		t.Fatalf("first user's sessions = %+v, want only their own session", firstListed.Data)
	}

	if r := cookieRequest(t, app, http.MethodDelete, "/api/v1/admin/sessions/"+secondSessionID, firstCookie.Value, true, ""); r.StatusCode != http.StatusNotFound {
		t.Fatalf("first user revoking second user's session = %d, want 404", r.StatusCode)
	}
	if r := cookieRequest(t, app, http.MethodGet, "/api/v1/admin/session", secondCookie.Value, false, ""); r.StatusCode != http.StatusOK {
		t.Fatalf("second user's session after revocation attempt = %d, want 200", r.StatusCode)
	}

	resp = cookieRequest(t, app, http.MethodGet, "/api/v1/admin/login-history", firstCookie.Value, false, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("first user's login history = %d, want 200", resp.StatusCode)
	}
	var history struct {
		Data []struct {
			Email string `json:"email"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&history); err != nil {
		t.Fatalf("decode first user's login history: %v", err)
	}
	if len(history.Data) != 1 || history.Data[0].Email != "first@example.test" {
		t.Fatalf("first user's login history = %+v, want only their own login", history.Data)
	}
}

func TestRoleChangeSignsOutBrowserSessions(t *testing.T) {
	app, pool := newApp(t)
	personWithPassword(t, pool, "role-change@example.test")
	oldCookie := sessionCookie(t, login(t, app, "role-change@example.test", sessionPassword))
	target, err := auth.NewStore(pool).UserByEmail(t.Context(), "role-change@example.test")
	if err != nil {
		t.Fatalf("find role-change user: %v", err)
	}
	if r := cookieRequest(t, app, http.MethodGet, "/api/v1/admin/session", oldCookie.Value, false, ""); r.StatusCode != http.StatusOK {
		t.Fatalf("session before role change = %d, want 200", r.StatusCode)
	}

	if status, body := request(t, app, http.MethodPut, "/api/v1/admin/users/"+target.ID.String()+"/role", adminToken, `{"role":"author"}`); status != http.StatusOK {
		t.Fatalf("change role = %d %s, want 200", status, body)
	}
	if r := cookieRequest(t, app, http.MethodGet, "/api/v1/admin/session", oldCookie.Value, false, ""); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("old session after role change = %d, want 401", r.StatusCode)
	}

	resp := login(t, app, "role-change@example.test", sessionPassword)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login after role change = %d, want 200", resp.StatusCode)
	}
	newCookie := sessionCookie(t, resp)
	if newCookie.Value == oldCookie.Value {
		t.Fatal("login after role change reused the old session id")
	}
	if r := cookieRequest(t, app, http.MethodGet, "/api/v1/admin/session", newCookie.Value, false, ""); r.StatusCode != http.StatusOK {
		t.Fatalf("new session after role change = %d, want 200", r.StatusCode)
	}
}

func TestDeleteOtherSessionsKeepsCurrent(t *testing.T) {
	app, pool := newApp(t)
	personWithPassword(t, pool, "others@example.test")
	first := sessionCookie(t, login(t, app, "others@example.test", sessionPassword))
	second := sessionCookie(t, login(t, app, "others@example.test", sessionPassword))

	if r := cookieRequest(t, app, http.MethodDelete, "/api/v1/admin/sessions", second.Value, true, ""); r.StatusCode != http.StatusNoContent {
		t.Fatalf("delete other sessions = %d, want 204", r.StatusCode)
	}
	if r := cookieRequest(t, app, http.MethodGet, "/api/v1/admin/session", first.Value, false, ""); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("other session after delete = %d, want 401", r.StatusCode)
	}
	if r := cookieRequest(t, app, http.MethodGet, "/api/v1/admin/session", second.Value, false, ""); r.StatusCode != http.StatusOK {
		t.Fatalf("current session after delete = %d, want 200", r.StatusCode)
	}
	if status, _ := request(t, app, http.MethodDelete, "/api/v1/admin/sessions", adminToken, ""); status != http.StatusBadRequest {
		t.Fatalf("delete others with an API token = %d, want 400", status)
	}
}

func TestOAuthTokenCannotUseOwnAccountSessionRoutes(t *testing.T) {
	app, pool := newApp(t)
	personWithPassword(t, pool, "scoped@example.test")
	cookie := sessionCookie(t, login(t, app, "scoped@example.test", sessionPassword))
	var userID uuid.UUID
	var sessionID string
	if err := pool.QueryRow(t.Context(), `SELECT u.id, s.id FROM users u JOIN admin_sessions s ON s.user_id = u.id WHERE u.email = $1`, "scoped@example.test").Scan(&userID, &sessionID); err != nil {
		t.Fatalf("find user and session: %v", err)
	}
	token := createOAuthAccessToken(t, pool, userID, []string{string(auth.CapEntriesRead)})

	routes := []struct{ method, path string }{
		{http.MethodGet, "/api/v1/admin/sessions"},
		{http.MethodDelete, "/api/v1/admin/sessions"},
		{http.MethodDelete, "/api/v1/admin/sessions/" + sessionID},
		{http.MethodGet, "/api/v1/admin/login-history"},
		{http.MethodDelete, "/api/v1/admin/session"},
	}
	for _, r := range routes {
		if status, body := request(t, app, r.method, r.path, token, ""); status != http.StatusForbidden {
			t.Errorf("OAuth token %s %s = %d %s, want 403", r.method, r.path, status, body)
		}
	}
	if status, _ := request(t, app, http.MethodGet, "/api/v1/admin/session", token, ""); status != http.StatusOK {
		t.Errorf("OAuth token GET session = %d, want 200", status)
	}

	if r := cookieRequest(t, app, http.MethodGet, "/api/v1/admin/session", cookie.Value, false, ""); r.StatusCode != http.StatusOK {
		t.Fatalf("session after OAuth requests = %d, want 200", r.StatusCode)
	}
	for _, path := range []string{"/api/v1/admin/sessions", "/api/v1/admin/login-history"} {
		if resp := cookieRequest(t, app, http.MethodGet, path, cookie.Value, false, ""); resp.StatusCode != http.StatusOK {
			t.Errorf("cookie GET %s = %d, want 200", path, resp.StatusCode)
		}
	}
	if resp := cookieRequest(t, app, http.MethodDelete, "/api/v1/admin/sessions/"+sessionID, cookie.Value, true, ""); resp.StatusCode != http.StatusNoContent {
		t.Errorf("cookie DELETE own session = %d, want 204", resp.StatusCode)
	}
}

func TestSessionPolicyEndpoint(t *testing.T) {
	app, _ := newApp(t)
	status, body := request(t, app, http.MethodGet, "/api/v1/admin/security/session-policy", adminToken, "")
	if status != http.StatusOK {
		t.Fatalf("get policy = %d %s, want 200", status, body)
	}
	if !strings.Contains(string(body), `"idle_timeout_seconds":7200`) || !strings.Contains(string(body), `"allow_keep_signed_in":true`) {
		t.Fatalf("default policy body = %s", body)
	}
	for _, tt := range []struct{ field, want string }{
		{``, `true`},
		{`,"allow_keep_signed_in":false`, `false`},
		{``, `false`}, // left out, the switch stays as it is
	} {
		status, body = request(t, app, http.MethodPut, "/api/v1/admin/security/session-policy", adminToken,
			`{"idle_timeout_seconds":900,"absolute_lifetime_seconds":3600`+tt.field+`}`)
		if status != http.StatusOK || !strings.Contains(string(body), `"absolute_lifetime_seconds":3600,"allow_keep_signed_in":`+tt.want) {
			t.Fatalf("put policy with %q = %d %s, want 200 with the new lifetime and the switch %s", tt.field, status, body, tt.want)
		}
		// A visitor learns whether the checkbox shows and nothing else.
		status, body = request(t, app, http.MethodGet, "/api/v1/admin/session/options", "", "")
		if want := `{"data":{"allow_keep_signed_in":` + tt.want + `}}`; status != http.StatusOK || string(body) != want {
			t.Fatalf("sign-in options = %d %s, want 200 %s", status, body, want)
		}
	}
	status, _ = request(t, app, http.MethodPut, "/api/v1/admin/security/session-policy", adminToken,
		`{"idle_timeout_seconds":7200,"absolute_lifetime_seconds":3600}`)
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("invalid policy = %d, want 422", status)
	}
}

func TestPasswordPolicyEndpoint(t *testing.T) {
	app, _ := newApp(t)
	status, body := request(t, app, http.MethodGet, "/api/v1/admin/security/password-policy", adminToken, "")
	if status != http.StatusOK {
		t.Fatalf("get password policy = %d %s, want 200", status, body)
	}
	if !strings.Contains(string(body), `"min_length":12`) || !strings.Contains(string(body), `"breach_check":false`) {
		t.Fatalf("default password policy body = %s", body)
	}
	status, body = request(t, app, http.MethodPut, "/api/v1/admin/security/password-policy", adminToken,
		`{"min_length":16,"breach_check":true}`)
	if status != http.StatusOK || !strings.Contains(string(body), `"min_length":16`) || !strings.Contains(string(body), `"breach_check":true`) {
		t.Fatalf("put password policy = %d %s, want 200 with the new policy", status, body)
	}
	status, _ = request(t, app, http.MethodPut, "/api/v1/admin/security/password-policy", adminToken,
		`{"min_length":7,"breach_check":true}`)
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("invalid password policy = %d, want 422", status)
	}

	status, body = request(t, app, http.MethodGet, "/api/v1/admin/password-reset/requirements", "", "")
	if status != http.StatusOK {
		t.Fatalf("get password requirements = %d %s, want 200", status, body)
	}
	if !strings.Contains(string(body), `"min_length":16`) || !strings.Contains(string(body), `"max_length":128`) {
		t.Fatalf("password requirements body = %s", body)
	}
}

func TestSessionRotationRefreshesCookie(t *testing.T) {
	app, pool := newApp(t, func(d *httpapi.Deps) {
		if err := d.Auth.EnableSessionRotation("test-only session secret"); err != nil {
			t.Fatalf("enable rotation: %v", err)
		}
	})
	personWithPassword(t, pool, "rotation@example.test")
	oldCookie := sessionCookie(t, login(t, app, "rotation@example.test", sessionPassword))
	if _, err := pool.Exec(t.Context(), `UPDATE admin_sessions SET token_created_at = now() - interval '16 minutes'`); err != nil {
		t.Fatalf("age token: %v", err)
	}

	resp := cookieRequest(t, app, http.MethodGet, "/api/v1/admin/session", oldCookie.Value, false, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("resolve due session = %d, want 200", resp.StatusCode)
	}
	newCookie := sessionCookie(t, resp)
	if newCookie.Value == oldCookie.Value {
		t.Fatal("session cookie did not rotate")
	}
	assertSessionCookiePaths(t, resp, "/", "/api/v1/admin")
	if r := cookieRequest(t, app, http.MethodGet, "/api/v1/admin/session", newCookie.Value, false, ""); r.StatusCode != http.StatusOK {
		t.Fatalf("rotated cookie = %d, want 200", r.StatusCode)
	}
	resp = cookieRequest(t, app, http.MethodGet, "/api/v1/admin/session", oldCookie.Value, false, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("old cookie in grace = %d, want 200", resp.StatusCode)
	}
	if c := sessionCookie(t, resp); c.Value != newCookie.Value {
		t.Fatalf("grace cookie differs from rotated cookie")
	}
}

func testTOTPCode(t *testing.T, secret string) string {
	t.Helper()
	return testTOTPCodeAt(t, secret, time.Now())
}

func testTOTPCodeAt(t *testing.T, secret string, at time.Time) string {
	t.Helper()
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secret)
	if err != nil {
		t.Fatalf("decode test secret: %v", err)
	}
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], uint64(at.Unix())/30)
	mac := hmac.New(sha1.New, key)
	_, _ = mac.Write(buf[:])
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 0xf
	value := (uint32(sum[offset])&0x7f)<<24 |
		(uint32(sum[offset+1])&0xff)<<16 |
		(uint32(sum[offset+2])&0xff)<<8 |
		(uint32(sum[offset+3]) & 0xff)
	return fmt.Sprintf("%06d", value%1000000)
}

func enrollmentSecretFromURI(t *testing.T, raw string) string {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse enrollment URI: %v", err)
	}
	secret := u.Query().Get("secret")
	if secret == "" {
		t.Fatalf("enrollment URI %q has no secret", raw)
	}
	return secret
}

func TestTwoFactorOffSwitchHidesEndpointsAndSkipsLoginChallenge(t *testing.T) {
	app, pool := newApp(t)
	personWithPassword(t, pool, "twofactor-off@example.test")
	if _, err := pool.Exec(t.Context(), `INSERT INTO user_totp (user_id, secret_ciphertext, recovery_code_hashes, enabled)
		SELECT id, 'retired-ciphertext', '[]'::jsonb, true FROM users WHERE email = 'twofactor-off@example.test'`); err != nil {
		t.Fatalf("seed retired two-factor row: %v", err)
	}

	resp := login(t, app, "twofactor-off@example.test", sessionPassword)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login with a retired two-factor row = %d, want 200 without a challenge", resp.StatusCode)
	}
	cookie := sessionCookie(t, resp)
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/api/v1/admin/security/two-factor"},
		{http.MethodPost, "/api/v1/admin/security/two-factor/verify"},
		{http.MethodPost, "/api/v1/admin/security/two-factor/recovery-codes"},
		{http.MethodDelete, "/api/v1/admin/security/two-factor"},
	} {
		if r := cookieRequest(t, app, tc.method, tc.path, cookie.Value, true, `{}`); r.StatusCode != http.StatusNotFound {
			t.Fatalf("%s %s = %d, want 404", tc.method, tc.path, r.StatusCode)
		}
	}
	if r := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/session/two-factor", cookie.Value, true, `{"code":"123456"}`); r.StatusCode != http.StatusNotFound {
		t.Fatalf("complete two-factor sign-in = %d, want 404", r.StatusCode)
	}
	if status, _ := request(t, app, http.MethodPut, "/api/v1/admin/security/two-factor-policy", adminToken, `{"required_roles":["editor"]}`); status != http.StatusNotFound {
		t.Fatalf("put two-factor policy = %d, want 404", status)
	}
	if status, _ := request(t, app, http.MethodGet, "/api/v1/admin/security/two-factor-policy", adminToken, ""); status != http.StatusOK {
		t.Fatalf("get two-factor policy = %d, want 200", status)
	}
}

func TestTwoFactorEnrollmentAndSignInFlow(t *testing.T) {
	app, pool := newApp(t, func(d *httpapi.Deps) {
		d.TwoFactorEnabled = true
		if err := d.Auth.ConfigureTwoFactor("test-only two-factor key", "Test CMS"); err != nil {
			t.Fatalf("configure two-factor: %v", err)
		}
	})
	personWithPassword(t, pool, "twofactor@example.test")
	cookie := sessionCookie(t, login(t, app, "twofactor@example.test", sessionPassword))

	resp := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/security/two-factor", cookie.Value, true,
		`{"password":"`+sessionPassword+`"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("start enrollment = %d, want 200", resp.StatusCode)
	}
	var enrollment struct {
		Data struct {
			URI           string   `json:"uri"`
			RecoveryCodes []string `json:"recovery_codes"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&enrollment); err != nil {
		t.Fatalf("decode enrollment: %v", err)
	}
	if len(enrollment.Data.RecoveryCodes) != 10 || !strings.HasPrefix(enrollment.Data.URI, "otpauth://totp/") {
		t.Fatalf("enrollment = %+v", enrollment.Data)
	}
	secret := enrollmentSecretFromURI(t, enrollment.Data.URI)

	if r := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/security/two-factor/verify", cookie.Value, true, `{"code":"000000"}`); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong enrollment code = %d, want 401", r.StatusCode)
	}
	if r := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/security/two-factor/verify", cookie.Value, true,
		`{"code":"`+testTOTPCode(t, secret)+`"}`); r.StatusCode != http.StatusNoContent {
		t.Fatalf("complete enrollment = %d, want 204", r.StatusCode)
	}

	resp = login(t, app, "twofactor@example.test", sessionPassword)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("first login step = %d, want 202", resp.StatusCode)
	}
	pending := sessionCookie(t, resp)
	if r := cookieRequest(t, app, http.MethodGet, "/api/v1/admin/session", pending.Value, false, ""); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("pending session API access = %d, want 401", r.StatusCode)
	}
	if r := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/session/two-factor", pending.Value, true, `{"code":"000000"}`); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong sign-in code = %d, want 401", r.StatusCode)
	}
	resp = cookieRequest(t, app, http.MethodPost, "/api/v1/admin/session/two-factor", pending.Value, true,
		`{"code":"`+testTOTPCodeAt(t, secret, time.Now().Add(30*time.Second))+`"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("complete sign-in = %d, want 200", resp.StatusCode)
	}
	verified := sessionCookie(t, resp)
	if verified.Value == pending.Value {
		t.Fatal("verification did not rotate the pending session cookie")
	}
	if r := cookieRequest(t, app, http.MethodGet, "/api/v1/admin/session", verified.Value, false, ""); r.StatusCode != http.StatusOK {
		t.Fatalf("verified session = %d, want 200", r.StatusCode)
	}

	resp = cookieRequest(t, app, http.MethodGet, "/api/v1/admin/security/two-factor", verified.Value, false, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("two-factor status = %d, want 200", resp.StatusCode)
	}
	var status struct {
		Data struct {
			Enabled                bool `json:"enabled"`
			RecoveryCodesRemaining int  `json:"recovery_codes_remaining"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&status); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if !status.Data.Enabled || status.Data.RecoveryCodesRemaining != 10 {
		t.Fatalf("status = %+v, want enabled with ten recovery codes", status.Data)
	}
	if r := cookieRequest(t, app, http.MethodDelete, "/api/v1/admin/security/two-factor", verified.Value, true,
		`{"password":"`+sessionPassword+`"}`); r.StatusCode != http.StatusNoContent {
		t.Fatalf("disable two-factor = %d, want 204", r.StatusCode)
	}
}

func TestTwoFactorKeyChangeIsAConflict(t *testing.T) {
	var authStore *auth.Store
	app, pool := newApp(t, func(d *httpapi.Deps) {
		d.TwoFactorEnabled = true
		if err := d.Auth.ConfigureTwoFactor("test-only two-factor key", "Test CMS"); err != nil {
			t.Fatalf("configure two-factor: %v", err)
		}
		authStore = d.Auth
	})
	personWithPassword(t, pool, "key-change@example.test")
	cookie := sessionCookie(t, login(t, app, "key-change@example.test", sessionPassword))

	resp := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/security/two-factor", cookie.Value, true,
		`{"password":"`+sessionPassword+`"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("start enrollment = %d, want 200", resp.StatusCode)
	}
	var enrollment struct {
		Data struct {
			URI string `json:"uri"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&enrollment); err != nil {
		t.Fatalf("decode enrollment: %v", err)
	}
	secret := enrollmentSecretFromURI(t, enrollment.Data.URI)
	if r := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/security/two-factor/verify", cookie.Value, true,
		`{"code":"`+testTOTPCode(t, secret)+`"}`); r.StatusCode != http.StatusNoContent {
		t.Fatalf("complete enrollment = %d, want 204", r.StatusCode)
	}

	resp = login(t, app, "key-change@example.test", sessionPassword)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("first login step = %d, want 202", resp.StatusCode)
	}
	pending := sessionCookie(t, resp)
	if err := authStore.ConfigureTwoFactor("another test-only two-factor key", "Test CMS"); err != nil {
		t.Fatalf("replace two-factor key: %v", err)
	}
	resp = cookieRequest(t, app, http.MethodPost, "/api/v1/admin/session/two-factor", pending.Value, true,
		`{"code":"`+testTOTPCodeAt(t, secret, time.Now().Add(30*time.Second))+`"}`)
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read key-change response: %v", err)
	}
	if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), "key changed") {
		t.Fatalf("complete sign-in with a changed key = %d %s, want 409 naming the changed key", resp.StatusCode, body)
	}
}

func TestTwoFactorAttemptLimitSurvivesNewPendingCookieAndRestart(t *testing.T) {
	var authStore *auth.Store
	app, pool := newApp(t, func(d *httpapi.Deps) {
		d.TwoFactorEnabled = true
		if err := d.Auth.ConfigureTwoFactor("test-only two-factor key", "Test CMS"); err != nil {
			t.Fatalf("configure two-factor: %v", err)
		}
		authStore = d.Auth
	})
	personWithPassword(t, pool, "limited@example.test")
	cookie := sessionCookie(t, login(t, app, "limited@example.test", sessionPassword))
	resp := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/security/two-factor", cookie.Value, true,
		`{"password":"`+sessionPassword+`"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("start enrollment = %d, want 200", resp.StatusCode)
	}
	var enrollment struct {
		Data struct {
			URI string `json:"uri"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&enrollment); err != nil {
		t.Fatalf("decode enrollment: %v", err)
	}
	secret := enrollmentSecretFromURI(t, enrollment.Data.URI)
	if r := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/security/two-factor/verify", cookie.Value, true,
		`{"code":"`+testTOTPCode(t, secret)+`"}`); r.StatusCode != http.StatusNoContent {
		t.Fatalf("complete enrollment = %d, want 204", r.StatusCode)
	}

	resp = login(t, app, "limited@example.test", sessionPassword)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("first login step = %d, want 202", resp.StatusCode)
	}
	pending := sessionCookie(t, resp)
	for i := range 10 {
		if r := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/session/two-factor", pending.Value, true,
			`{"code":"abcdef"}`); r.StatusCode != http.StatusUnauthorized {
			t.Fatalf("wrong code %d = %d, want 401", i+1, r.StatusCode)
		}
	}

	restarted := httpapi.New(httpapi.Deps{Auth: authStore, TwoFactorEnabled: true})
	resp = login(t, restarted, "limited@example.test", sessionPassword)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("new login first step = %d, want 202", resp.StatusCode)
	}
	newPending := sessionCookie(t, resp)
	if newPending.Value == pending.Value {
		t.Fatal("new password sign-in reused the pending cookie")
	}
	if r := cookieRequest(t, restarted, http.MethodPost, "/api/v1/admin/session/two-factor", newPending.Value, true,
		`{"code":"abcdef"}`); r.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("wrong code with a new pending cookie after restart = %d, want 429", r.StatusCode)
	}
}

func TestTwoFactorSensitiveOperationsRequireReauthentication(t *testing.T) {
	app, pool := newApp(t, func(d *httpapi.Deps) {
		d.TwoFactorEnabled = true
		if err := d.Auth.ConfigureTwoFactor("test-only two-factor key", "Test CMS"); err != nil {
			t.Fatalf("configure two-factor: %v", err)
		}
	})
	personWithPassword(t, pool, "reauth@example.test")
	cookie := sessionCookie(t, login(t, app, "reauth@example.test", sessionPassword))
	start := "/api/v1/admin/security/two-factor"
	recovery := start + "/recovery-codes"

	if r := cookieRequest(t, app, http.MethodPost, start, cookie.Value, true, `{}`); r.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("start without password = %d, want 422", r.StatusCode)
	}
	if r := cookieRequest(t, app, http.MethodPost, start, cookie.Value, true, `{"password":"wrong password"}`); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("start with wrong password = %d, want 401", r.StatusCode)
	}
	resp := cookieRequest(t, app, http.MethodPost, start, cookie.Value, true, `{"password":"`+sessionPassword+`"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("start with password = %d, want 200", resp.StatusCode)
	}
	var enrollment struct {
		Data struct {
			URI string `json:"uri"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&enrollment); err != nil {
		t.Fatalf("decode enrollment: %v", err)
	}
	secret := enrollmentSecretFromURI(t, enrollment.Data.URI)
	if r := cookieRequest(t, app, http.MethodPost, start+"/verify", cookie.Value, true,
		`{"code":"`+testTOTPCode(t, secret)+`"}`); r.StatusCode != http.StatusNoContent {
		t.Fatalf("complete enrollment = %d, want 204", r.StatusCode)
	}

	for _, path := range []string{recovery, start} {
		method := http.MethodPost
		if path == start {
			method = http.MethodDelete
		}
		if r := cookieRequest(t, app, method, path, cookie.Value, true, `{}`); r.StatusCode != http.StatusUnprocessableEntity {
			t.Fatalf("%s without proof = %d, want 422", path, r.StatusCode)
		}
		if r := cookieRequest(t, app, method, path, cookie.Value, true, `{"password":"wrong password"}`); r.StatusCode != http.StatusUnauthorized {
			t.Fatalf("%s with wrong password = %d, want 401", path, r.StatusCode)
		}
		if r := cookieRequest(t, app, method, path, cookie.Value, true, `{"code":"000000"}`); r.StatusCode != http.StatusUnauthorized {
			t.Fatalf("%s with wrong code = %d, want 401", path, r.StatusCode)
		}
	}

	if r := cookieRequest(t, app, http.MethodPost, recovery, cookie.Value, true, `{"password":"`+sessionPassword+`"}`); r.StatusCode != http.StatusOK {
		t.Fatalf("recovery codes with password = %d, want 200", r.StatusCode)
	}
	if r := cookieRequest(t, app, http.MethodDelete, start, cookie.Value, true,
		`{"code":"`+testTOTPCodeAt(t, secret, time.Now().Add(30*time.Second))+`"}`); r.StatusCode != http.StatusNoContent {
		t.Fatalf("disable with current code = %d, want 204", r.StatusCode)
	}

	var passwordFailures, totpFailures int
	if err := pool.QueryRow(t.Context(), `SELECT
			count(*) FILTER (WHERE h.method = 'reauth_password'),
			count(*) FILTER (WHERE h.method = 'reauth_totp')
		FROM login_history h JOIN users u ON u.id = h.user_id
		WHERE u.email = 'reauth@example.test' AND NOT h.success`).Scan(&passwordFailures, &totpFailures); err != nil {
		t.Fatalf("count reauthentication history: %v", err)
	}
	if passwordFailures != 3 || totpFailures != 2 {
		t.Fatalf("reauthentication history failures = %d password, %d totp; want 3 password, 2 totp", passwordFailures, totpFailures)
	}
}

func TestTwoFactorReauthenticationAttemptsAreLimitedAndRecorded(t *testing.T) {
	var authStore *auth.Store
	app, pool := newApp(t, func(d *httpapi.Deps) {
		d.TwoFactorEnabled = true
		if err := d.Auth.ConfigureTwoFactor("test-only two-factor key", "Test CMS"); err != nil {
			t.Fatalf("configure two-factor: %v", err)
		}
		authStore = d.Auth
	})
	personWithPassword(t, pool, "reauth-limit@example.test")
	cookie := sessionCookie(t, login(t, app, "reauth-limit@example.test", sessionPassword))
	start := "/api/v1/admin/security/two-factor"

	resp := cookieRequest(t, app, http.MethodPost, start, cookie.Value, true, `{"password":"`+sessionPassword+`"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("start enrollment = %d, want 200", resp.StatusCode)
	}
	var enrollment struct {
		Data struct {
			URI string `json:"uri"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&enrollment); err != nil {
		t.Fatalf("decode enrollment: %v", err)
	}
	secret := enrollmentSecretFromURI(t, enrollment.Data.URI)
	if r := cookieRequest(t, app, http.MethodPost, start+"/verify", cookie.Value, true,
		`{"code":"`+testTOTPCode(t, secret)+`"}`); r.StatusCode != http.StatusNoContent {
		t.Fatalf("complete enrollment = %d, want 204", r.StatusCode)
	}

	for i := range 10 {
		if r := cookieRequest(t, app, http.MethodDelete, start, cookie.Value, true, `{"code":"abcdef"}`); r.StatusCode != http.StatusUnauthorized {
			t.Fatalf("wrong reauthentication code %d = %d, want 401", i+1, r.StatusCode)
		}
	}
	if r := cookieRequest(t, app, http.MethodDelete, start, cookie.Value, true, `{"code":"abcdef"}`); r.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("eleventh wrong reauthentication code = %d, want 429", r.StatusCode)
	}

	var failures int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM login_history h JOIN users u ON u.id = h.user_id
		WHERE u.email = 'reauth-limit@example.test' AND NOT h.success AND h.method = 'reauth_totp'`).Scan(&failures); err != nil {
		t.Fatalf("count reauthentication failures: %v", err)
	}
	if failures != 10 {
		t.Fatalf("recorded reauthentication failures = %d, want 10", failures)
	}

	restarted := httpapi.New(httpapi.Deps{Auth: authStore, TwoFactorEnabled: true})
	if r := cookieRequest(t, restarted, http.MethodDelete, start, cookie.Value, true, `{"code":"abcdef"}`); r.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("wrong reauthentication code after restart = %d, want 429", r.StatusCode)
	}
}

func TestTwoFactorManagementRejectsBearerTokens(t *testing.T) {
	app, pool := newApp(t, func(d *httpapi.Deps) {
		d.TwoFactorEnabled = true
		if err := d.Auth.ConfigureTwoFactor("test-only two-factor key", "Test CMS"); err != nil {
			t.Fatalf("configure two-factor: %v", err)
		}
	})
	userID := testdb.User(t, pool, "editor")
	personal, _, err := auth.NewStore(pool).CreateToken(t.Context(), userID, "two-factor test", nil)
	if err != nil {
		t.Fatalf("create personal token: %v", err)
	}
	oauth := createOAuthAccessToken(t, pool, userID, []string{string(auth.CapEntriesRead)})

	for name, token := range map[string]string{"personal token": personal, "OAuth token": oauth} {
		if status, body := request(t, app, http.MethodPost, "/api/v1/admin/security/two-factor/recovery-codes", token, `{}`); status != http.StatusForbidden {
			t.Fatalf("%s regenerated recovery codes: %d %s, want 403", name, status, body)
		}
		if status, body := request(t, app, http.MethodDelete, "/api/v1/admin/security/two-factor", token, `{}`); status != http.StatusForbidden {
			t.Fatalf("%s disabled two-step verification: %d %s, want 403", name, status, body)
		}
	}
}

func TestTwoFactorPolicyEndpoint(t *testing.T) {
	app, _ := newApp(t, func(d *httpapi.Deps) {
		d.TwoFactorEnabled = true
		if err := d.Auth.ConfigureTwoFactor("test-only two-factor key", "Test CMS"); err != nil {
			t.Fatalf("configure two-factor: %v", err)
		}
	})
	status, body := request(t, app, http.MethodGet, "/api/v1/admin/security/two-factor-policy", adminToken, "")
	if status != http.StatusOK {
		t.Fatalf("get two-factor policy = %d %s, want 200", status, body)
	}
	if !strings.Contains(string(body), `"required_roles":[]`) && !strings.Contains(string(body), `"required_roles":null`) {
		t.Fatalf("default two-factor policy body = %s", body)
	}
	status, body = request(t, app, http.MethodPut, "/api/v1/admin/security/two-factor-policy", adminToken,
		`{"required_roles":["administrator","editor"]}`)
	if status != http.StatusOK || !strings.Contains(string(body), `"administrator"`) {
		t.Fatalf("put two-factor policy = %d %s, want 200 with roles", status, body)
	}
	status, _ = request(t, app, http.MethodPut, "/api/v1/admin/security/two-factor-policy", adminToken,
		`{"required_roles":["owner"]}`)
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("invalid two-factor policy = %d, want 422", status)
	}
}
