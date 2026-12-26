package httpapi_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"gocms/api/internal/auth"
	"gocms/api/internal/auth/oidctest"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/notifications"
)

// copiedInvite creates an invite whose link is returned, and returns its token.
func copiedInvite(t *testing.T, app *fiber.App, email, role, extra string) string {
	t.Helper()
	status, body := request(t, app, http.MethodPost, "/api/v1/admin/invites", adminToken,
		`{"email":"`+email+`","role":"`+role+`","send_email":false`+extra+`}`)
	if status != http.StatusCreated {
		t.Fatalf("create invite = %d %s", status, body)
	}
	match := inviteLink.FindStringSubmatch(decodeInvite(t, body).Data.Link)
	if match == nil {
		t.Fatalf("no link in %s", body)
	}
	return match[1]
}

func requestNewInvite(t *testing.T, app *fiber.App, token string, csrf bool) int {
	t.Helper()
	resp := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/invite/request", "", csrf, `{"token":"`+token+`"}`)
	return resp.StatusCode
}

// renewalSent counts the notifications and queued emails that told an
// inviter about a request for a new invite for email.
func renewalSent(t *testing.T, pool *pgxpool.Pool, email string) (notes, mails int) {
	t.Helper()
	if err := pool.QueryRow(t.Context(), `SELECT
		(SELECT count(*) FROM notifications WHERE event = $1 AND body LIKE '%' || $2 || '%'),
		(SELECT count(*) FROM email_outbox WHERE body LIKE '%' || $2 || '%')`,
		notifications.EventInviteRenewal, email).Scan(&notes, &mails); err != nil {
		t.Fatal(err)
	}
	return notes, mails
}

func TestInviteRequestTellsTheInviterOnce(t *testing.T) {
	app, pool := newApp(t, func(d *httpapi.Deps) {
		d.Auth.AdminURL = "https://admin.example/"
		jobs, err := river.NewClient[pgx.Tx](riverpgxv5.New(d.Pool), &river.Config{})
		if err != nil {
			t.Fatal(err)
		}
		d.Notifications = notifications.NewStore(d.Pool, "https://admin.example")
		d.Notifications.SetEmailJobs(jobs)
	})
	expired := copiedInvite(t, app, "late@example.test", "author", `,"expires_in_days":1`)
	if _, err := pool.Exec(t.Context(), `UPDATE user_invites SET expires_at = now() - interval '1 hour' WHERE email = 'late@example.test'`); err != nil {
		t.Fatal(err)
	}
	pending := copiedInvite(t, app, "early@example.test", "author", "")

	if status := requestNewInvite(t, app, expired, false); status != http.StatusForbidden {
		t.Fatalf("request without the CSRF header = %d, want 403", status)
	}
	for i := range 2 {
		if status := requestNewInvite(t, app, expired, true); status != http.StatusAccepted {
			t.Fatalf("request %d = %d, want 202", i+1, status)
		}
		if notes, mails := renewalSent(t, pool, "late@example.test"); notes != 1 || mails != 1 {
			t.Fatalf("after request %d: %d notifications and %d emails, want 1 and 1", i+1, notes, mails)
		}
	}
	status, body := request(t, app, http.MethodGet, "/api/v1/admin/notifications", adminToken, "")
	var page struct {
		Data struct {
			Items []struct {
				Event string `json:"event"`
				Body  string `json:"body"`
			} `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &page); status != http.StatusOK || err != nil {
		t.Fatalf("notifications = %d %s (%v)", status, body, err)
	}
	if len(page.Data.Items) != 1 || page.Data.Items[0].Event != notifications.EventInviteRenewal ||
		!strings.Contains(page.Data.Items[0].Body, "late@example.test") {
		t.Fatalf("inviter's notifications = %s, want one naming the invitee", body)
	}

	if status := requestNewInvite(t, app, pending, true); status != http.StatusConflict {
		t.Fatalf("request for a pending invite = %d, want 409", status)
	}
	if status := requestNewInvite(t, app, strings.Repeat("ab", 32), true); status != http.StatusNotFound {
		t.Fatalf("request with an unknown token = %d, want 404", status)
	}
	if notes, mails := renewalSent(t, pool, "early@example.test"); notes != 0 || mails != 0 {
		t.Fatalf("pending invite sent %d notifications and %d emails, want none", notes, mails)
	}

	// With no inviter left nobody can be told, so the request is refused and
	// not recorded.
	orphan := copiedInvite(t, app, "orphan@example.test", "author", `,"expires_in_days":1`)
	if _, err := pool.Exec(t.Context(), `UPDATE user_invites SET expires_at = now() - interval '1 hour', invited_by = NULL WHERE email = 'orphan@example.test'`); err != nil {
		t.Fatal(err)
	}
	if status := requestNewInvite(t, app, orphan, true); status != http.StatusConflict {
		t.Fatalf("request for an invite with no inviter = %d, want 409", status)
	}
	var recorded bool
	if err := pool.QueryRow(t.Context(), `SELECT renewal_requested_at IS NOT NULL FROM user_invites WHERE email = 'orphan@example.test'`).Scan(&recorded); err != nil || recorded {
		t.Fatalf("renewal recorded without an inviter = %v (%v), want not recorded", recorded, err)
	}

	// A new link starts a new expiry, which may be asked about again.
	var id string
	if err := pool.QueryRow(t.Context(), `SELECT id FROM user_invites WHERE email = 'late@example.test'`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	status, body = request(t, app, http.MethodPost, "/api/v1/admin/invites/"+id+"/link", adminToken, "")
	if status != http.StatusOK {
		t.Fatalf("new link = %d %s", status, body)
	}
	var cleared bool
	if err := pool.QueryRow(t.Context(), `SELECT renewal_requested_at IS NULL FROM user_invites WHERE id = $1`, id).Scan(&cleared); err != nil || !cleared {
		t.Fatalf("renewal request after a new link: cleared = %v (%v), want cleared", cleared, err)
	}
}

func lookupSSO(t *testing.T, app *fiber.App, token string) (int, string, bool) {
	t.Helper()
	resp := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/invite/lookup", "", true, `{"token":"`+token+`"}`)
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Data struct {
			SSO bool `json:"sso"`
		} `json:"data"`
		State string `json:"state"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	return resp.StatusCode, out.State, out.Data.SSO
}

// ssoAccept starts single sign-on for the invite, lets issue register the
// provider's answer and returns the callback's response.
func ssoAccept(t *testing.T, app *fiber.App, issue func(authURL string), token string) *http.Response {
	t.Helper()
	resp := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/invite/sso", "", true, `{"token":"`+token+`"}`)
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("invite sso = %d %s", resp.StatusCode, raw)
	}
	if strings.Contains(string(raw), token) {
		t.Fatal("the provider URL carries the invite token")
	}
	var start struct {
		Data struct {
			URL string `json:"url"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &start); err != nil {
		t.Fatal(err)
	}
	binding := responseCookie(resp, auth.OIDCBindingCookieName)
	if binding == nil || binding.Path != "/api/v1/admin/session/oidc" {
		t.Fatalf("binding cookie = %+v", binding)
	}
	issue(start.Data.URL)
	u, err := url.Parse(start.Data.URL)
	if err != nil {
		t.Fatal(err)
	}
	return oidcGet(t, app, "/api/v1/admin/session/oidc/callback?code=code-1&state="+url.QueryEscape(u.Query().Get("state")),
		&http.Cookie{Name: auth.OIDCBindingCookieName, Value: binding.Value})
}

func TestInviteAcceptWithSSO(t *testing.T) {
	p := oidctest.New(t)
	app, pool := newApp(t, func(d *httpapi.Deps) {
		d.Auth.AdminURL = "https://admin.example/"
		if err := d.Auth.ConfigureOIDC(auth.OIDCConfig{
			Name: "Test IdP", IssuerURL: p.URL(), ClientID: p.ClientID, ClientSecret: "secret",
			CallbackURL: "https://admin.example.test/api/v1/admin/session/oidc/callback",
			AdminURL:    "https://admin.example.test",
		}); err != nil {
			t.Fatal(err)
		}
		// Invite-only: the invite is what lets the account in.
		if _, err := d.Auth.PutOIDCPolicy(t.Context(), auth.OIDCPolicy{DefaultRole: auth.RoleContributor, InviteOnly: true}); err != nil {
			t.Fatal(err)
		}
	})
	matching := copiedInvite(t, app, "ada@example.test", "author", `,"can_publish":false`)
	other := copiedInvite(t, app, "bob@example.test", "editor", "")

	if status, _, sso := lookupSSO(t, app, matching); status != http.StatusOK || !sso {
		t.Fatalf("lookup with OIDC = %d sso=%v, want 200 and sso", status, sso)
	}

	// The provider vouches for another address: nothing is created.
	resp := ssoAccept(t, app, func(authURL string) { p.Issue(authURL, "code-1", map[string]any{"email": "ada@example.test"}) }, other)
	if loc := resp.Header.Get("Location"); loc != "https://admin.example.test/login?sso=invite_email_mismatch" {
		t.Fatalf("mismatched email Location = %q", loc)
	}
	if responseCookie(resp, auth.SessionCookieName) != nil {
		t.Fatal("a mismatched email signed in")
	}
	if status, _, _ := lookupSSO(t, app, other); status != http.StatusOK {
		t.Fatalf("lookup after mismatch = %d, want the invite still pending", status)
	}
	var users int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM users WHERE email IN ('ada@example.test', 'bob@example.test')`).Scan(&users); err != nil || users != 0 {
		t.Fatalf("users after mismatch = %d (%v), want 0", users, err)
	}

	// Without an invite, invite-only still turns the same address away.
	resp = oidcGet(t, app, "/api/v1/admin/session/oidc/start?redirect=/")
	authURL := resp.Header.Get("Location")
	p.Issue(authURL, "code-2", nil)
	state, _ := url.Parse(authURL)
	resp = oidcGet(t, app, "/api/v1/admin/session/oidc/callback?code=code-2&state="+url.QueryEscape(state.Query().Get("state")),
		&http.Cookie{Name: auth.OIDCBindingCookieName, Value: responseCookie(resp, auth.OIDCBindingCookieName).Value})
	if loc := resp.Header.Get("Location"); loc != "https://admin.example.test/login?sso=not_invited" {
		t.Fatalf("sign-in without an invite Location = %q, want not_invited", loc)
	}

	resp = ssoAccept(t, app, func(authURL string) { p.Issue(authURL, "code-1", nil) }, matching)
	if loc := resp.Header.Get("Location"); loc != "https://admin.example.test/" {
		t.Fatalf("matching accept Location = %q, want the admin", loc)
	}
	session := responseCookie(resp, auth.SessionCookieName)
	if session == nil || session.Value == "" {
		t.Fatal("matching accept set no session cookie")
	}
	resp = oidcGet(t, app, "/api/v1/admin/session", &http.Cookie{Name: auth.SessionCookieName, Value: session.Value})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("session after accept = %d, want 200", resp.StatusCode)
	}
	var role string
	var canPublish bool
	var identities, owners int
	if err := pool.QueryRow(t.Context(), `SELECT u.role, u.can_publish, (SELECT count(*) FROM user_identities i WHERE i.user_id = u.id),
		(SELECT count(*) FROM user_identities i WHERE i.user_id = u.id AND i.manages_email)
		FROM users u WHERE u.email = 'ada@example.test'`).Scan(&role, &canPublish, &identities, &owners); err != nil {
		t.Fatalf("accepted user: %v", err)
	}
	if role != "author" || canPublish || identities != 1 || owners != 1 {
		t.Fatalf("accepted user role=%s can_publish=%v identities=%d owning the email=%d, want author, false, 1, 1", role, canPublish, identities, owners)
	}
	if status, state, _ := lookupSSO(t, app, matching); status != http.StatusGone || state != "used" {
		t.Fatalf("lookup after accept = %d %q, want 410 used", status, state)
	}
}

// A link an administrator replaced while its holder was at the provider
// cannot accept the replacement invite.
func TestInviteSSOStartedBeforeTheLinkWasReplaced(t *testing.T) {
	p := oidctest.New(t)
	app, pool := newApp(t, func(d *httpapi.Deps) {
		d.Auth.AdminURL = "https://admin.example/"
		if err := d.Auth.ConfigureOIDC(auth.OIDCConfig{
			Name: "Test IdP", IssuerURL: p.URL(), ClientID: p.ClientID, ClientSecret: "secret",
			CallbackURL: "https://admin.example.test/api/v1/admin/session/oidc/callback",
			AdminURL:    "https://admin.example.test",
		}); err != nil {
			t.Fatal(err)
		}
	})
	old := copiedInvite(t, app, "ada@example.test", "author", "")
	var id string
	if err := pool.QueryRow(t.Context(), `SELECT id FROM user_invites WHERE email = 'ada@example.test'`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	var fresh string
	resp := ssoAccept(t, app, func(authURL string) {
		status, body := request(t, app, http.MethodPost, "/api/v1/admin/invites/"+id+"/link", adminToken, "")
		if status != http.StatusOK {
			t.Fatalf("new link = %d %s", status, body)
		}
		match := inviteLink.FindStringSubmatch(decodeInvite(t, body).Data.Link)
		if match == nil {
			t.Fatalf("no link in %s", body)
		}
		fresh = match[1]
		p.Issue(authURL, "code-1", map[string]any{"email": "ada@example.test"})
	}, old)
	if loc := resp.Header.Get("Location"); loc != "https://admin.example.test/login?sso=invite_unavailable" {
		t.Fatalf("callback after the link was replaced Location = %q, want invite_unavailable", loc)
	}
	if responseCookie(resp, auth.SessionCookieName) != nil {
		t.Fatal("a replaced link signed in")
	}
	var users int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM users WHERE email = 'ada@example.test'`).Scan(&users); err != nil || users != 0 {
		t.Fatalf("users after the refusal = %d (%v), want 0", users, err)
	}
	if status, _, _ := lookupSSO(t, app, fresh); status != http.StatusOK {
		t.Fatalf("lookup of the replacement = %d, want it still pending", status)
	}
}

func TestInviteSSOWhenOff(t *testing.T) {
	app, _ := inviteApp(t)
	token := copiedInvite(t, app, "plain@example.test", "author", "")
	if status, _, sso := lookupSSO(t, app, token); status != http.StatusOK || sso {
		t.Fatalf("lookup without OIDC = %d sso=%v, want 200 and no sso", status, sso)
	}
	resp := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/invite/sso", "", true, `{"token":"`+token+`"}`)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("invite sso without OIDC = %d, want 404", resp.StatusCode)
	}
}
