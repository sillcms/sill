package httpapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"gocms/api/internal/auth"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/testdb"
)

type stubBreaches struct {
	count int
	err   error
	calls int
}

func (s *stubBreaches) Breaches(context.Context, string) (int, error) {
	s.calls++
	return s.count, s.err
}

func setPasswordPolicy(t *testing.T, pool *pgxpool.Pool, in auth.PasswordPolicyInput) {
	t.Helper()
	if _, err := auth.NewStore(pool).PutPasswordPolicy(t.Context(), in); err != nil {
		t.Fatalf("put password policy: %v", err)
	}
}

func TestPasswordResetRequestAnswersAlikeAndMailsOnlyAccounts(t *testing.T) {
	app, pool := newApp(t)
	personWithPassword(t, pool, "member@example.test")
	oldCookie := sessionCookie(t, login(t, app, "member@example.test", sessionPassword))

	if r := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/password-reset/request", "", false, `{"email":"member@example.test"}`); r.StatusCode != http.StatusForbidden {
		t.Fatalf("request without CSRF header = %d, want 403", r.StatusCode)
	}
	for _, email := range []string{" Member@Example.test ", "nobody@example.test"} {
		r := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/password-reset/request", "", true, `{"email":"`+email+`"}`)
		if r.StatusCode != http.StatusAccepted {
			t.Fatalf("request for %q = %d, want 202", email, r.StatusCode)
		}
	}
	rows, err := pool.Query(t.Context(), `SELECT args->>'email' FROM river_job WHERE kind = 'password_reset_mail' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	var queued []string
	for rows.Next() {
		var email string
		if err := rows.Scan(&email); err != nil {
			t.Fatal(err)
		}
		queued = append(queued, email)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if strings.Join(queued, ",") != "member@example.test,nobody@example.test" {
		t.Fatalf("queued reset mails = %v, want one per request", queued)
	}

	mailer := &recordingMailer{}
	worker := auth.NewPasswordResetWorker(pool, mailer, "https://admin.example/")
	for _, email := range queued {
		if err := worker.Work(t.Context(), &river.Job[auth.PasswordResetMailArgs]{Args: auth.PasswordResetMailArgs{Email: email}}); err != nil {
			t.Fatalf("work reset job for %s: %v", email, err)
		}
	}
	if len(mailer.sent) != 1 || mailer.sent[0].To != "member@example.test" {
		t.Fatalf("sent = %+v, want one mail to the account only", mailer.sent)
	}
	match := resetLink.FindStringSubmatch(mailer.sent[0].Text)
	if match == nil {
		t.Fatalf("no reset link in %q", mailer.sent[0].Text)
	}
	body := `{"token":"` + match[1] + `","password":"a brand new password"}`
	if r := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/password-reset", "", true, body); r.StatusCode != http.StatusNoContent {
		t.Fatalf("reset with requested link = %d, want 204", r.StatusCode)
	}
	if r := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/password-reset", "", true, body); r.StatusCode != http.StatusBadRequest {
		t.Fatalf("second use of the link = %d, want 400", r.StatusCode)
	}
	if r := cookieRequest(t, app, http.MethodGet, "/api/v1/admin/session", oldCookie.Value, false, ""); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("session from before the reset = %d, want 401", r.StatusCode)
	}
}

func TestPasswordResetRequestIsRateLimitedByEmail(t *testing.T) {
	app, _ := newApp(t)
	for i := range 3 {
		if r := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/password-reset/request", "", true, `{"email":"limit@example.test"}`); r.StatusCode != http.StatusAccepted {
			t.Fatalf("request %d = %d, want 202", i+1, r.StatusCode)
		}
	}
	r := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/password-reset/request", "", true, `{"email":"LIMIT@example.test"}`)
	if r.StatusCode != http.StatusTooManyRequests || r.Header.Get("Retry-After") == "" {
		t.Fatalf("fourth request = %d (Retry-After %q), want 429 with Retry-After", r.StatusCode, r.Header.Get("Retry-After"))
	}
	if r := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/password-reset/request", "", true, `{"email":"other@example.test"}`); r.StatusCode != http.StatusAccepted {
		t.Fatalf("request for another email = %d, want 202", r.StatusCode)
	}
}

func TestPasswordResetRequestWithoutMail(t *testing.T) {
	app, _ := newApp(t, func(d *httpapi.Deps) { d.Auth = auth.NewStore(d.Pool) })
	r := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/password-reset/request", "", true, `{"email":"x@example.test"}`)
	if r.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("request without mail = %d, want 503", r.StatusCode)
	}
}

func TestChangePasswordRevokesOtherSessions(t *testing.T) {
	app, pool := newApp(t)
	personWithPassword(t, pool, "changer@example.test")
	current := sessionCookie(t, login(t, app, "changer@example.test", sessionPassword))
	other := sessionCookie(t, login(t, app, "changer@example.test", sessionPassword))

	wrong := `{"current_password":"not the password","new_password":"a different long password"}`
	if r := cookieRequest(t, app, http.MethodPut, "/api/v1/admin/session/password", current.Value, true, wrong); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("change with wrong current password = %d, want 401", r.StatusCode)
	}
	short := `{"current_password":"` + sessionPassword + `","new_password":"short"}`
	if r := cookieRequest(t, app, http.MethodPut, "/api/v1/admin/session/password", current.Value, true, short); r.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("change to a short password = %d, want 422", r.StatusCode)
	}
	ok := `{"current_password":"` + sessionPassword + `","new_password":"a different long password"}`
	if status, body := request(t, app, http.MethodPut, "/api/v1/admin/session/password", adminToken, ok); status != http.StatusForbidden {
		t.Fatalf("change with an API token = %d %s, want 403", status, body)
	}
	if r := cookieRequest(t, app, http.MethodPut, "/api/v1/admin/session/password", current.Value, true, ok); r.StatusCode != http.StatusNoContent {
		t.Fatalf("change password = %d, want 204", r.StatusCode)
	}
	if r := cookieRequest(t, app, http.MethodGet, "/api/v1/admin/session", current.Value, false, ""); r.StatusCode != http.StatusOK {
		t.Fatalf("current session after change = %d, want 200", r.StatusCode)
	}
	if r := cookieRequest(t, app, http.MethodGet, "/api/v1/admin/session", other.Value, false, ""); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("other session after change = %d, want 401", r.StatusCode)
	}
	if r := login(t, app, "changer@example.test", sessionPassword); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("login with old password = %d, want 401", r.StatusCode)
	}
	if r := login(t, app, "changer@example.test", "a different long password"); r.StatusCode != http.StatusOK {
		t.Fatalf("login with new password = %d, want 200", r.StatusCode)
	}
}

type passwordCheckBody struct {
	Data auth.PasswordCheck `json:"data"`
}

func TestPasswordCheckReportsEveryFailure(t *testing.T) {
	breaches := &stubBreaches{count: 42}
	app, pool := newApp(t, func(d *httpapi.Deps) { d.Auth.SetPasswordBreachChecker(breaches) })
	setPasswordPolicy(t, pool, auth.PasswordPolicyInput{MinLength: 12, BreachCheck: true, BlockSiteName: true})
	if _, err := pool.Exec(t.Context(), `INSERT INTO site_language_settings (lang, site_name) VALUES ('en', 'Harbor Notes')
		ON CONFLICT (lang) DO UPDATE SET site_name = EXCLUDED.site_name`); err != nil {
		t.Fatal(err)
	}
	editor := roleToken(t, pool, "editor")
	check := func(password string) auth.PasswordCheck {
		t.Helper()
		status, raw := request(t, app, http.MethodPost, "/api/v1/admin/password-check", editor, `{"password":"`+password+`"}`)
		if status != http.StatusOK {
			t.Fatalf("password check = %d %s, want 200", status, raw)
		}
		var body passwordCheckBody
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Fatal(err)
		}
		return body.Data
	}
	codes := func(c auth.PasswordCheck) string {
		var out []string
		for _, f := range c.Failures {
			out = append(out, f.Code)
		}
		return strings.Join(out, ",")
	}

	got := check("harbor-notes 2024!")
	if got.OK || codes(got) != "contains_name,breached" || !got.BreachChecked || got.BreachCount == nil || *got.BreachCount != 42 {
		t.Fatalf("site name password = %+v, want contains_name and breached with count 42", got)
	}
	got = check("short")
	if got.OK || codes(got) != "too_short" || got.BreachChecked || got.BreachCount != nil || breaches.calls != 1 {
		t.Fatalf("short password = %+v (breach calls %d), want too_short without a breach lookup", got, breaches.calls)
	}
	breaches.count = 0
	got = check("quiet granite lantern")
	if !got.OK || codes(got) != "" || !got.BreachChecked || got.BreachCount == nil || *got.BreachCount != 0 {
		t.Fatalf("good password = %+v, want ok with breach count 0", got)
	}
	breaches.err = errors.New("service down")
	got = check("quiet granite lantern")
	if !got.OK || got.BreachChecked || got.BreachCount != nil {
		t.Fatalf("password with breach service down = %+v, want ok and not breach checked", got)
	}
	if status, _ := request(t, app, http.MethodPost, "/api/v1/admin/password-check", "", `{"password":"x"}`); status != http.StatusUnauthorized {
		t.Fatalf("anonymous password check = %d, want 401", status)
	}
}

func TestNameMatchUsesTheOwnersName(t *testing.T) {
	app, pool := newApp(t)
	setPasswordPolicy(t, pool, auth.PasswordPolicyInput{MinLength: 12, BlockSiteName: true})
	personWithPassword(t, pool, "rosalind@example.test")
	cookie := sessionCookie(t, login(t, app, "rosalind@example.test", sessionPassword))
	body := `{"current_password":"` + sessionPassword + `","new_password":"my name is Person!!"}`
	r := cookieRequest(t, app, http.MethodPut, "/api/v1/admin/session/password", cookie.Value, true, body)
	if r.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("password with own name = %d, want 422", r.StatusCode)
	}
	body = `{"current_password":"` + sessionPassword + `","new_password":"Rosalind password 1"}`
	if r := cookieRequest(t, app, http.MethodPut, "/api/v1/admin/session/password", cookie.Value, true, body); r.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("password with own email = %d, want 422", r.StatusCode)
	}
}

func TestPasswordPolicySummaryForNonAdministrators(t *testing.T) {
	app, pool := newApp(t)
	status, body := request(t, app, http.MethodPut, "/api/v1/admin/security/password-policy", adminToken,
		`{"min_length":14,"breach_check":true,"block_site_name":true,"lockout_attempts":5,"lockout_minutes":30,"change_every_days":90}`)
	if status != http.StatusOK {
		t.Fatalf("put full policy = %d %s, want 200", status, body)
	}
	for _, want := range []string{`"block_site_name":true`, `"lockout_attempts":5`, `"lockout_minutes":30`, `"change_every_days":90`} {
		if !strings.Contains(string(body), want) {
			t.Errorf("full policy %s lacks %s", body, want)
		}
	}
	if status, body := request(t, app, http.MethodPut, "/api/v1/admin/security/password-policy", adminToken,
		`{"min_length":14,"lockout_attempts":5,"lockout_minutes":0}`); status != http.StatusUnprocessableEntity {
		t.Fatalf("lockout without minutes = %d %s, want 422", status, body)
	}
	author := roleToken(t, pool, "author")
	status, body = request(t, app, http.MethodGet, "/api/v1/admin/security/password-policy", author, "")
	if status != http.StatusOK {
		t.Fatalf("author reads policy = %d %s, want 200", status, body)
	}
	var summary struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(body, &summary); err != nil {
		t.Fatal(err)
	}
	if summary.Data["min_length"] != float64(14) || summary.Data["max_length"] != float64(128) ||
		summary.Data["breach_check"] != true || summary.Data["block_site_name"] != true {
		t.Fatalf("summary = %s", body)
	}
	for _, hidden := range []string{"lockout_attempts", "lockout_minutes", "change_every_days"} {
		if _, ok := summary.Data[hidden]; ok {
			t.Errorf("summary shows %s: %s", hidden, body)
		}
	}
	if status, _ := request(t, app, http.MethodPut, "/api/v1/admin/security/password-policy", author, `{"min_length":8}`); status != http.StatusForbidden {
		t.Fatalf("author writes policy = %d, want 403", status)
	}
}

func TestLockoutHoldsBackSignInsByEmail(t *testing.T) {
	app, pool := newApp(t)
	setPasswordPolicy(t, pool, auth.PasswordPolicyInput{MinLength: 12, LockoutAttempts: 3, LockoutMinutes: 15})
	personWithPassword(t, pool, "locked@example.test")
	if r := login(t, app, "locked@example.test", sessionPassword); r.StatusCode != http.StatusOK {
		t.Fatalf("first login = %d, want 200", r.StatusCode)
	}
	for _, email := range []string{"locked@example.test", "ghost@example.test"} {
		for i := range 3 {
			if r := login(t, app, email, "wrong password"); r.StatusCode != http.StatusUnauthorized {
				t.Fatalf("%s wrong password %d = %d, want 401", email, i+1, r.StatusCode)
			}
		}
		password := "wrong password"
		if email == "locked@example.test" {
			password = sessionPassword
		}
		if r := login(t, app, email, password); r.StatusCode != http.StatusTooManyRequests {
			t.Fatalf("%s after three failures = %d, want 429", email, r.StatusCode)
		}
	}
	if _, err := pool.Exec(t.Context(), `UPDATE login_history SET created_at = created_at - interval '16 minutes'`); err != nil {
		t.Fatal(err)
	}
	if r := login(t, app, "locked@example.test", sessionPassword); r.StatusCode != http.StatusOK {
		t.Fatalf("login after the lockout window = %d, want 200", r.StatusCode)
	}
}

func TestSessionCarriesPasswordChangeDate(t *testing.T) {
	app, pool := newApp(t)
	id, _, cookie := passwordUser(t, app, pool, auth.RoleEditor)
	changed := time.Date(2026, time.January, 2, 15, 4, 5, 0, time.UTC)
	if _, err := pool.Exec(t.Context(), `UPDATE users SET password_changed_at = $1 WHERE id = $2`, changed, id); err != nil {
		t.Fatal(err)
	}
	status, body := cookieCall(t, app, http.MethodGet, "/api/v1/admin/session", cookie, "")
	if status != http.StatusOK {
		t.Fatalf("session = %d %s", status, body)
	}
	var out struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatal(err)
	}
	got, ok := out.Data["password_changed_at"].(string)
	parsed, parseErr := time.Parse(time.RFC3339, got)
	if !ok || parseErr != nil || !parsed.Equal(changed) {
		t.Fatalf("password_changed_at in the session = %q, want the stored time", got)
	}
	if status, body := request(t, app, http.MethodGet, "/api/v1/admin/session", scopedToken(t, pool, id, auth.CapEntriesRead), ""); status != http.StatusOK || strings.Contains(string(body), "password_changed_at") {
		t.Errorf("session of a limited token = %d %s, want it without password_changed_at", status, body)
	}
	_, _, admin := passwordUser(t, app, pool, auth.RoleAdministrator)
	viewer := &http.Cookie{Name: auth.SessionCookieName, Value: admin}
	if resp, body := browserRequest(t, app, http.MethodPost, "/api/v1/admin/users/"+id.String()+"/impersonate", `{"reason":"date"}`, viewer); resp.StatusCode != http.StatusCreated {
		t.Fatalf("view as = %d %s, want 201", resp.StatusCode, body)
	}
	if status, body := cookieCall(t, app, http.MethodGet, "/api/v1/admin/session", admin, ""); status != http.StatusOK || strings.Contains(string(body), "password_changed_at") {
		t.Errorf("session while viewing as someone = %d %s, want it without password_changed_at", status, body)
	}
}

func TestSessionCarriesPasswordChangeReminder(t *testing.T) {
	app, pool := newApp(t)
	id, _, cookie := passwordUser(t, app, pool, auth.RoleEditor)
	session := func() auth.Profile {
		t.Helper()
		status, body := cookieCall(t, app, http.MethodGet, "/api/v1/admin/session", cookie, "")
		if status != http.StatusOK {
			t.Fatalf("session = %d %s", status, body)
		}
		return decodeProfile(t, body)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE users SET password_changed_at = now() - interval '40 days' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	if p := session(); p.PasswordChangeDue || p.PasswordAgeDays != nil {
		t.Fatalf("policy off: due=%v age=%v, want no reminder", p.PasswordChangeDue, p.PasswordAgeDays)
	}
	setPasswordPolicy(t, pool, auth.PasswordPolicyInput{MinLength: 12, ChangeEveryDays: 30})
	p := session()
	if !p.PasswordChangeDue || p.PasswordAgeDays == nil || *p.PasswordAgeDays != 40 {
		t.Fatalf("40-day-old password: due=%v age=%v, want due at 40 days", p.PasswordChangeDue, p.PasswordAgeDays)
	}

	// Changing the password restarts the clock.
	body := `{"current_password":"` + sessionPassword + `","new_password":"a brand new passphrase 7"}`
	if status, out := cookieCall(t, app, http.MethodPut, "/api/v1/admin/session/password", cookie, body); status != http.StatusNoContent {
		t.Fatalf("change password = %d %s", status, out)
	}
	if p := session(); p.PasswordChangeDue {
		t.Fatal("reminder still due right after a password change")
	}

	// A user without a password (passkey or single sign-on) is never reminded.
	token, _, err := auth.NewStore(pool).CreateToken(t.Context(), testdb.User(t, pool, "editor"), "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	status, out := request(t, app, http.MethodGet, "/api/v1/admin/session", token, "")
	if status != http.StatusOK {
		t.Fatalf("token session = %d %s", status, out)
	}
	if p := decodeProfile(t, out); p.PasswordChangeDue || p.PasswordAgeDays != nil {
		t.Fatalf("no-password user: due=%v age=%v, want no reminder", p.PasswordChangeDue, p.PasswordAgeDays)
	}
}
