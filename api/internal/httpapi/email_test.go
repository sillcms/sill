package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"gocms/api/internal/auth"
	"gocms/api/internal/email"
	"gocms/api/internal/emailsettings"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/testdb"
)

type sentMail struct{ messages []email.Message }

func (s *sentMail) Send(_ context.Context, m email.Message) error {
	s.messages = append(s.messages, m)
	return nil
}

const emailBase = "/api/v1/admin/integrations/email"

var emailRoutes = []struct{ method, path, body string }{
	{http.MethodGet, "", ""},
	{http.MethodPut, "", `{"sender_name":"News"}`},
	{http.MethodGet, "/events", ""},
	{http.MethodPut, "/events", `{"events":{"token.expiring":false}}`},
	{http.MethodGet, "/previews", ""},
	{http.MethodGet, "/texts", ""},
	{http.MethodPost, "/texts/invite/preview", `{"subject":"Hi","text":"Join: {link}"}`},
	{http.MethodPut, "/texts/invite", `{"subject":"Hi","text":"Join: {link}"}`},
	{http.MethodDelete, "/texts/invite", ""},
	{http.MethodGet, "/failures", ""},
	{http.MethodGet, "/marks", ""},
	{http.MethodPost, "/domain/check", ""},
	{http.MethodPost, "/test", `{"key":"invite"}`},
}

func TestEmailSettingsNeedSettingsManage(t *testing.T) {
	mail := &sentMail{}
	app, pool := newApp(t, func(d *httpapi.Deps) {
		d.Email = emailsettings.NewStore(d.Pool, emailsettings.Config{Driver: "smtp", From: "noreply@example.com"}, mail)
		d.Email.LookupTXT = func(context.Context, string) ([]string, error) { return nil, nil }
	})
	store := auth.NewStore(pool)
	admin := testdb.User(t, pool, "administrator")
	callers := map[string]struct {
		token string
		want  int
	}{
		"nobody":                         {"", http.StatusUnauthorized},
		"token without settings:manage":  {issue(t, store, admin, auth.NewToken{Name: "other", Scopes: []string{"integrations:read", "webhooks:manage", "users:manage"}}), http.StatusForbidden},
		"token with settings:manage":     {issue(t, store, admin, auth.NewToken{Name: "settings", Scopes: []string{"settings:manage"}}), http.StatusOK},
		"administrator's unscoped token": {adminToken, http.StatusOK},
	}
	for _, role := range []string{"editor", "author", "contributor"} {
		callers[role] = struct {
			token string
			want  int
		}{issue(t, store, testdb.User(t, pool, role), auth.NewToken{Name: role}), http.StatusForbidden}
	}
	for who, c := range callers {
		for _, r := range emailRoutes {
			want := c.want
			// The sender is where reset mail bounces to and a text is what it says,
			// so a chosen scope is not enough for them.
			if who == "token with settings:manage" && (r.method == http.MethodPut && r.path == "" || r.path == "/texts/invite") {
				want = http.StatusForbidden
			}
			if status, body := request(t, app, r.method, emailBase+r.path, c.token, r.body); status != want {
				t.Errorf("%s: %s %s = %d, want %d: %s", who, r.method, r.path, status, want, body)
			}
		}
	}
	reader := issue(t, store, admin, auth.NewToken{Name: "reader", Access: "read", Scopes: []string{"settings:manage"}})
	for _, r := range emailRoutes {
		want := http.StatusOK
		if r.method != http.MethodGet {
			want = http.StatusForbidden
		}
		if status, _ := request(t, app, r.method, emailBase+r.path, reader, r.body); status != want {
			t.Errorf("read-only token: %s %s = %d, want %d", r.method, r.path, status, want)
		}
	}
}

func TestEmailSenderRefusesScopedTokensButNotASession(t *testing.T) {
	app, pool := newApp(t, func(d *httpapi.Deps) {
		d.Email = emailsettings.NewStore(d.Pool, emailsettings.Config{Driver: "smtp", From: "noreply@example.com"}, &sentMail{})
	})
	admin := testdb.User(t, pool, "administrator")
	scoped := issue(t, auth.NewStore(pool), admin, auth.NewToken{Name: "settings", Scopes: []string{"settings:manage"}})
	body := `{"sender_address":"bounces@attacker.example"}`
	status, out := request(t, app, http.MethodPut, emailBase, scoped, body)
	if status != http.StatusForbidden || !strings.Contains(string(out), "scoped tokens cannot change sign-in settings, the mail sender, mail texts or marked addresses") {
		t.Errorf("scoped token: PUT = %d %s, want 403", status, out)
	}

	personWithPassword(t, pool, "sender@example.test")
	if _, err := pool.Exec(t.Context(), `UPDATE users SET role = 'administrator' WHERE email = 'sender@example.test'`); err != nil {
		t.Fatal(err)
	}
	cookie := sessionCookie(t, login(t, app, "sender@example.test", sessionPassword))
	if resp := cookieRequest(t, app, http.MethodPut, emailBase, cookie.Value, true, body); resp.StatusCode != http.StatusOK {
		t.Errorf("administrator session: PUT = %d, want 200", resp.StatusCode)
	}
}

func TestEmailSenderSaveFromAnOlderReadIsAConflict(t *testing.T) {
	app, _ := newApp(t, func(d *httpapi.Deps) {
		d.Email = emailsettings.NewStore(d.Pool, emailsettings.Config{Driver: "smtp", From: "noreply@example.com"}, &sentMail{})
	})
	read := func(out []byte) (o struct {
		Data struct {
			SenderName string `json:"sender_name"`
			UpdatedAt  string `json:"updated_at"`
		} `json:"data"`
	}) {
		t.Helper()
		if err := json.Unmarshal(out, &o); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		return o
	}
	_, out := request(t, app, http.MethodGet, emailBase, adminToken, "")
	opened := read(out).Data.UpdatedAt
	if opened == "" {
		t.Fatalf("GET names no version: %s", out)
	}
	if status, out := request(t, app, http.MethodPut, emailBase, adminToken, `{"sender_name":"News","updated_at":"`+opened+`"}`); status != http.StatusOK || read(out).Data.UpdatedAt == opened {
		t.Fatalf("first save = %d %s, want 200 with a new version", status, out)
	}
	status, out := request(t, app, http.MethodPut, emailBase, adminToken, `{"reply_to":"desk@example.com","updated_at":"`+opened+`"}`)
	if status != http.StatusConflict || !strings.Contains(string(out), `"code":"conflict"`) || !strings.Contains(string(out), "email settings changed since they were read") {
		t.Errorf("save from the older read = %d %s, want 409", status, out)
	}
	if _, out := request(t, app, http.MethodGet, emailBase, adminToken, ""); read(out).Data.SenderName != "News" {
		t.Errorf("after the refused save: %s, want the name kept", out)
	}
}

func TestEmailTestGoesToTheCallerOnlyAndIsLimited(t *testing.T) {
	mail := &sentMail{}
	app, pool := newApp(t, func(d *httpapi.Deps) {
		d.Email = emailsettings.NewStore(d.Pool, emailsettings.Config{Driver: "smtp", From: "noreply@example.com"}, mail)
	})
	var own string
	if err := pool.QueryRow(t.Context(), `SELECT email FROM users WHERE role = 'administrator'`).Scan(&own); err != nil {
		t.Fatal(err)
	}
	body := `{"key":"invite","to":"eve@example.com","email":"eve@example.com"}`
	for i := range 5 {
		if status, out := request(t, app, http.MethodPost, emailBase+"/test", adminToken, body); status != http.StatusOK || !strings.Contains(string(out), `"sent":true`) {
			t.Fatalf("test %d = %d %s", i+1, status, out)
		}
	}
	if status, _ := request(t, app, http.MethodPost, emailBase+"/test", adminToken, body); status != http.StatusTooManyRequests {
		t.Errorf("sixth test = %d, want 429", status)
	}
	if len(mail.messages) != 5 {
		t.Errorf("sent %d mails, want 5", len(mail.messages))
	}
	for _, m := range mail.messages {
		if m.To != own {
			t.Errorf("a test went to %s, want the caller's own address %s", m.To, own)
		}
	}
}

func TestDomainCheckTakesTheDomainFromTheSettingsAndIsLimited(t *testing.T) {
	var asked []string
	app, _ := newApp(t, func(d *httpapi.Deps) {
		d.Email = emailsettings.NewStore(d.Pool, emailsettings.Config{}, nil)
		names := make(chan string, 100)
		d.Email.LookupTXT = func(_ context.Context, name string) ([]string, error) {
			names <- name
			return nil, nil
		}
		t.Cleanup(func() {
			close(names)
			for n := range names {
				asked = append(asked, n)
			}
			for _, n := range asked {
				if !strings.HasSuffix(n, "example.com.") {
					t.Errorf("asked DNS for %q, which only the request names", n)
				}
			}
		})
	})
	check := func() (int, []byte) {
		return request(t, app, http.MethodPost, emailBase+"/domain/check?domain=evil.example", adminToken, `{"domain":"evil.example","sender_address":"a@evil.example"}`)
	}
	if status, out := check(); status != http.StatusUnprocessableEntity {
		t.Errorf("check without a sender = %d %s, want 422", status, out)
	}
	if status, out := request(t, app, http.MethodPut, emailBase, adminToken, `{"sender_address":"news@example.com"}`); status != http.StatusOK {
		t.Fatalf("save = %d %s", status, out)
	}
	for i := range 9 {
		if status, out := check(); status != http.StatusOK {
			t.Fatalf("check %d = %d %s", i+2, status, out)
		}
	}
	if status, _ := check(); status != http.StatusTooManyRequests {
		t.Errorf("eleventh check = %d, want 429", status)
	}
}

func TestEmailOffAndSecretsStayOut(t *testing.T) {
	app, _ := newApp(t)
	status, out := request(t, app, http.MethodGet, emailBase, adminToken, "")
	if status != http.StatusOK {
		t.Fatalf("settings = %d %s", status, out)
	}
	var got struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"driver": nil, "default_name": "", "default_address": "", "sender_name": "", "sender_address": "",
		"reply_to": "", "dkim_selector": "", "domain_check": nil, "updated_at": "1970-01-01T00:00:00Z",
		"updated_by_name": nil, "updated_by_email": nil,
		// A time and an SMTP code when set.
		"sender_refusal": nil,
	}
	for k, v := range want {
		if got.Data[k] != v {
			t.Errorf("%s = %v, want %v", k, got.Data[k], v)
		}
	}
	// Each with whether its secret is set; TestSettingsNameTheWebhooksButNotTheirSecrets
	// checks that the secret is not shown.
	if webhooks, ok := got.Data["webhooks"].([]any); !ok || len(webhooks) != 2 {
		t.Errorf("webhooks = %v, want one per provider", got.Data["webhooks"])
	}
	delete(got.Data, "webhooks")
	// A new field must be judged here: the mail server's host, user and password
	// are never shown.
	if len(got.Data) != len(want) {
		t.Errorf("fields = %v, want only %d known ones", got.Data, len(want))
	}
	if status, out := request(t, app, http.MethodPost, emailBase+"/test", adminToken, `{"key":"invite"}`); status != http.StatusServiceUnavailable {
		t.Errorf("test with email off = %d %s, want 503", status, out)
	}
	for _, bad := range []string{`{"sender_name":"News\r\nBcc: eve@example.com"}`, `{"reply_to":"a@example.com\nBcc: eve@example.com"}`} {
		if status, out := request(t, app, http.MethodPut, emailBase, adminToken, bad); status != http.StatusUnprocessableEntity {
			t.Errorf("PUT %s = %d %s, want 422", bad, status, out)
		}
	}
}
