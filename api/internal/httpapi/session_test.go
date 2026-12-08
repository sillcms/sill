package httpapi_test

import (
	"encoding/json"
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

func TestSessionPolicyEndpoint(t *testing.T) {
	app, _ := newApp(t)
	status, body := request(t, app, http.MethodGet, "/api/v1/admin/security/session-policy", adminToken, "")
	if status != http.StatusOK {
		t.Fatalf("get policy = %d %s, want 200", status, body)
	}
	if !strings.Contains(string(body), `"idle_timeout_seconds":7200`) {
		t.Fatalf("default policy body = %s", body)
	}
	status, body = request(t, app, http.MethodPut, "/api/v1/admin/security/session-policy", adminToken,
		`{"idle_timeout_seconds":900,"absolute_lifetime_seconds":3600}`)
	if status != http.StatusOK || !strings.Contains(string(body), `"absolute_lifetime_seconds":3600`) {
		t.Fatalf("put policy = %d %s, want 200 with the new lifetime", status, body)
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
