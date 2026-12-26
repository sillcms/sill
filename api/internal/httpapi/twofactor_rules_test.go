package httpapi_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/testdb"
)

const (
	twoStepPolicyPath = "/api/v1/admin/security/two-factor-policy"
	twoStepDay        = 24 * time.Hour
)

func twoStepApp(t *testing.T, opts ...func(*httpapi.Deps)) (*fiber.App, *pgxpool.Pool, *auth.Store) {
	t.Helper()
	var store *auth.Store
	app, pool := newApp(t, append(opts, func(d *httpapi.Deps) {
		store = d.Auth
		d.TwoFactorEnabled = true
		if err := d.Auth.ConfigureTwoFactor("test-only two-factor key", "Test CMS"); err != nil {
			t.Fatal(err)
		}
		// addTestPasskey adds passkeys for this address.
		if err := d.Auth.ConfigurePasskeys("localhost", []string{testPasskeyOrigin}); err != nil {
			t.Fatal(err)
		}
	})...)
	return app, pool, store
}

func putTwoStepPolicy(t *testing.T, app *fiber.App, body string) {
	t.Helper()
	if status, out := request(t, app, http.MethodPut, twoStepPolicyPath, adminToken, body); status != http.StatusOK {
		t.Fatalf("PUT two-factor policy %s = %d %s", body, status, out)
	}
}

// twoStepSignIn signs in with the password and returns the status with the
// session's deadline for a second step, nil when it has none.
func twoStepSignIn(t *testing.T, app *fiber.App, email string) (int, *time.Time) {
	t.Helper()
	resp := login(t, app, email, sessionPassword)
	if resp.StatusCode != http.StatusOK {
		return resp.StatusCode, nil
	}
	return resp.StatusCode, twoStepDeadline(t, app, sessionCookie(t, resp).Value)
}

func twoStepDeadline(t *testing.T, app *fiber.App, cookie string) *time.Time {
	t.Helper()
	status, body := cookieCall(t, app, http.MethodGet, "/api/v1/admin/session", cookie, "")
	var out struct {
		Data struct {
			Deadline *time.Time `json:"two_factor_deadline"`
		}
	}
	if err := json.Unmarshal(body, &out); err != nil || status != http.StatusOK {
		t.Fatalf("GET session = %d %s, %v", status, body, err)
	}
	return out.Data.Deadline
}

func wantDeadlineIn(t *testing.T, what string, got *time.Time, want time.Duration) {
	t.Helper()
	if got == nil {
		t.Errorf("%s: no deadline, want one in %s", what, want)
		return
	}
	if d := time.Until(*got) - want; d < -time.Minute || d > time.Minute {
		t.Errorf("%s: deadline in %s, want in %s", what, time.Until(*got).Round(time.Minute), want)
	}
}

// passTwoStepTime moves the stored times of the rule and of every role back, as
// if d had gone by.
func passTwoStepTime(t *testing.T, pool *pgxpool.Pool, d time.Duration) {
	t.Helper()
	for _, sql := range []string{
		`UPDATE two_factor_policy SET required_since = (SELECT coalesce(jsonb_object_agg(key, (value #>> '{}')::timestamptz - make_interval(secs => $1)), '{}') FROM jsonb_each(required_since))`,
		`UPDATE users SET role_since = role_since - make_interval(secs => $1), two_factor_reminded_at = two_factor_reminded_at - make_interval(secs => $1)`,
	} {
		if _, err := pool.Exec(t.Context(), sql, d.Seconds()); err != nil {
			t.Fatal(err)
		}
	}
}

func TestTwoStepGracePeriodCountsFromTheRuleOrTheRole(t *testing.T) {
	app, pool, _ := twoStepApp(t)
	id, email, _ := passwordUser(t, app, pool, auth.RoleEditor)
	passTwoStepTime(t, pool, 100*twoStepDay)

	putTwoStepPolicy(t, app, `{"required_roles":["editor"],"grace_days":14}`)
	status, deadline := twoStepSignIn(t, app, email)
	if status != http.StatusOK {
		t.Fatalf("sign-in on the first of 14 days = %d, want 200", status)
	}
	wantDeadlineIn(t, "an editor from before the rule", deadline, 14*twoStepDay)

	passTwoStepTime(t, pool, 10*twoStepDay)
	_, deadline = twoStepSignIn(t, app, email)
	wantDeadlineIn(t, "ten days later", deadline, 4*twoStepDay)

	_, joined, _ := passwordUser(t, app, pool, auth.RoleEditor)
	_, deadline = twoStepSignIn(t, app, joined)
	wantDeadlineIn(t, "an account made on day ten", deadline, 14*twoStepDay)

	authorID, author, _ := passwordUser(t, app, pool, auth.RoleAuthor)
	passTwoStepTime(t, pool, 3*twoStepDay)
	if _, deadline = twoStepSignIn(t, app, author); deadline != nil {
		t.Errorf("an author has the deadline %s, want none for a role the rule leaves out", deadline)
	}
	if status, out := request(t, app, http.MethodPut, "/api/v1/admin/users/"+authorID.String()+"/role", adminToken, `{"role":"editor"}`); status != http.StatusOK {
		t.Fatalf("change role = %d %s", status, out)
	}
	_, deadline = twoStepSignIn(t, app, author)
	wantDeadlineIn(t, "an author made editor on day thirteen", deadline, 14*twoStepDay)

	// The same role again, and a change that is no role change, start nothing.
	for _, body := range []string{`{"role":"editor"}`, `{"can_publish":false}`} {
		if status, out := request(t, app, http.MethodPatch, "/api/v1/admin/users/"+id.String(), adminToken, body); status != http.StatusOK {
			t.Fatalf("PATCH user %s = %d %s", body, status, out)
		}
	}
	_, deadline = twoStepSignIn(t, app, email)
	wantDeadlineIn(t, "the first editor on day thirteen", deadline, twoStepDay)

	passTwoStepTime(t, pool, twoStepDay)
	resp := login(t, app, email, sessionPassword)
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusAccepted || !strings.Contains(string(body), `"setup_required":true`) {
		t.Errorf("sign-in after the deadline = %d %s, want 202 with setup_required", resp.StatusCode, body)
	}
	if status, _ := twoStepSignIn(t, app, joined); status != http.StatusOK {
		t.Errorf("sign-in of the later account = %d, want 200 until its own deadline", status)
	}
}

// While the days to replace an app run, its code still proves the person but
// does not count as the second step. Once they are over, the same code leads to
// the set-up of one that counts.
func TestAnAppThatStoppedCountingStillProvesThePerson(t *testing.T) {
	app, pool, store := twoStepApp(t, func(d *httpapi.Deps) { d.PasskeysEnabled = true })
	id, email, _ := passwordUser(t, app, pool, auth.RoleEditor)
	enrollment, err := store.StartTwoFactorEnrollment(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	secret := enrollmentSecretFromURI(t, enrollment.URI)
	if _, err := pool.Exec(t.Context(), `UPDATE user_totp SET enabled = true WHERE user_id = $1`, id); err != nil {
		t.Fatal(err)
	}
	putTwoStepPolicy(t, app, `{"required_roles":["editor"],"grace_days":14}`)
	passTwoStepTime(t, pool, 100*twoStepDay)
	putTwoStepPolicy(t, app, `{"required_roles":["editor"],"grace_days":14,"allowed_methods":["passkey"]}`)

	type challenge struct {
		Data struct {
			Method   string `json:"method"`
			SetUp    bool   `json:"setup_required"`
			CanTrust bool   `json:"can_trust_browser"`
			Recovery bool   `json:"can_use_recovery_code"`
		} `json:"data"`
	}
	signIn := func() (*http.Response, challenge) {
		t.Helper()
		resp := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/session", "", true,
			`{"email":"`+email+`","password":"`+sessionPassword+`","keep_signed_in":true}`)
		var out challenge
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatalf("decode first step: %v", err)
		}
		return resp, out
	}
	resp, first := signIn()
	if resp.StatusCode != http.StatusAccepted || first.Data.Method != "totp" || first.Data.SetUp || first.Data.CanTrust || first.Data.Recovery {
		t.Fatalf("first step in the days = %d %+v, want 202 for the app without trust, recovery codes or set-up", resp.StatusCode, first.Data)
	}
	pending := sessionCookie(t, resp)
	resp = cookieRequest(t, app, http.MethodPost, "/api/v1/admin/session/two-factor", pending.Value, true,
		`{"recovery_code":"`+enrollment.RecoveryCodes[0]+`"}`)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("a recovery code of an app that no longer counts = %d, want 409, as the first step says", resp.StatusCode)
	}
	resp = cookieRequest(t, app, http.MethodPost, "/api/v1/admin/session/two-factor", pending.Value, true,
		`{"code":"`+testTOTPCode(t, secret)+`","trust_browser":true}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the app code in the days = %d, want 200", resp.StatusCode)
	}
	if responseCookie(resp, trustCookieName) != nil {
		t.Fatal("the transitional proof trusted the browser")
	}
	kept := sessionCookie(t, resp)
	wantIn(t, "the transitional session", kept.Expires, 14*twoStepDay)
	if status, _ := cookieCall(t, app, http.MethodGet, "/api/v1/admin/session", kept.Value, ""); status != http.StatusOK {
		t.Fatalf("the transitional session opens the admin = %d, want 200", status)
	}

	putTwoStepPolicy(t, app, `{"required_roles":["editor"],"grace_days":0,"allowed_methods":["passkey"]}`)
	if status, _ := cookieCall(t, app, http.MethodGet, "/api/v1/admin/session", kept.Value, ""); status != http.StatusUnauthorized {
		t.Fatalf("the transitional session outlived its days = %d, want 401", status)
	}
	resp, first = signIn()
	if resp.StatusCode != http.StatusAccepted || first.Data.Method != "totp" || first.Data.SetUp {
		t.Fatalf("first step after the days = %d %+v, want 202 for the app", resp.StatusCode, first.Data)
	}
	pending = sessionCookie(t, resp)
	resp = cookieRequest(t, app, http.MethodPost, "/api/v1/admin/session/two-factor", pending.Value, true,
		`{"code":"`+testTOTPCodeAt(t, secret, time.Now().Add(30*time.Second))+`"}`)
	var next challenge
	if err := json.NewDecoder(resp.Body).Decode(&next); err != nil {
		t.Fatalf("decode second step: %v", err)
	}
	if resp.StatusCode != http.StatusAccepted || next.Data.Method != "passkey" || !next.Data.SetUp {
		t.Fatalf("the app code after the days = %d %+v, want 202 with the passkey set-up", resp.StatusCode, next.Data)
	}
	waiting := sessionCookie(t, resp).Value
	if status, _ := cookieCall(t, app, http.MethodGet, "/api/v1/admin/session", waiting, ""); status != http.StatusUnauthorized {
		t.Fatalf("the session that waits for set-up opens the admin = %d, want 401", status)
	}
	resp = cookieRequest(t, app, http.MethodPost, "/api/v1/admin/security/passkeys/register/begin", waiting, true, `{"password":"`+sessionPassword+`"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the waiting session starts the passkey set-up = %d, want 200", resp.StatusCode)
	}
}

func TestOnlyANewRequirementStartsTheTwoStepDeadline(t *testing.T) {
	app, pool, _ := twoStepApp(t)
	_, email, _ := passwordUser(t, app, pool, auth.RoleEditor)
	putTwoStepPolicy(t, app, `{"required_roles":["editor"],"grace_days":14}`)
	passTwoStepTime(t, pool, 10*twoStepDay)
	for _, tt := range []struct {
		save string
		want time.Duration
	}{
		{`{"required_roles":["editor"],"grace_days":14}`, 4 * twoStepDay},
		{`{"required_roles":["author","editor"]}`, 4 * twoStepDay},
		{`{"required_roles":["editor"],"grace_days":30}`, 20 * twoStepDay},
		{`{"required_roles":[],"grace_days":30}`, 0},
		{`{"required_roles":["editor"]}`, 30 * twoStepDay},
	} {
		putTwoStepPolicy(t, app, tt.save)
		_, deadline := twoStepSignIn(t, app, email)
		if tt.want == 0 {
			if deadline != nil {
				t.Errorf("after %s the deadline is %s, want none", tt.save, deadline)
			}
			continue
		}
		wantDeadlineIn(t, "after "+tt.save, deadline, tt.want)
	}
	for _, body := range []string{`{"required_roles":["editor"],"grace_days":91}`, `{"required_roles":["editor"],"grace_days":-1}`} {
		if status, out := request(t, app, http.MethodPut, twoStepPolicyPath, adminToken, body); status != http.StatusUnprocessableEntity || !strings.Contains(string(out), "grace_days") {
			t.Errorf("PUT %s = %d %s, want 422 on grace_days", body, status, out)
		}
	}
}

// Without days, the rule works as it did before there were any.
func TestTwoStepRuleWithoutGraceDaysAsksAtTheNextSignIn(t *testing.T) {
	app, pool, _ := twoStepApp(t)
	_, email, cookie := passwordUser(t, app, pool, auth.RoleEditor)
	putTwoStepPolicy(t, app, `{"required_roles":["editor"]}`)
	if deadline := twoStepDeadline(t, app, cookie); deadline != nil {
		t.Errorf("an open session shows the deadline %s, want none", deadline)
	}
	if status, _ := twoStepSignIn(t, app, email); status != http.StatusAccepted {
		t.Errorf("sign-in = %d, want 202 at once", status)
	}
	_, joined, _ := passwordlessUser(t, pool, auth.RoleEditor)
	setTestPassword(t, pool, joined)
	if status, _ := twoStepSignIn(t, app, joined); status != http.StatusAccepted {
		t.Errorf("sign-in of a new editor = %d, want 202 at once", status)
	}
}

func passwordlessUser(t *testing.T, pool *pgxpool.Pool, role auth.Role) (uuid.UUID, string, *auth.Store) {
	t.Helper()
	store := auth.NewStore(pool)
	u, err := store.CreateUser(t.Context(), uuid.NewString()+"@example.test", "Person", role)
	if err != nil {
		t.Fatal(err)
	}
	return u.ID, u.Email, store
}

func setTestPassword(t *testing.T, pool *pgxpool.Pool, email string) {
	t.Helper()
	store := auth.NewStore(pool)
	token, _, err := store.CreateResetToken(t.Context(), email)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.ResetPassword(t.Context(), token, sessionPassword); err != nil {
		t.Fatal(err)
	}
}

var requestIDs = regexp.MustCompile(`"request_id":"[^"]*"`)

// The time that is left is for the person themselves: the sign-in answers say
// nothing about it, and neither does a limited token.
func TestNobodyElseLearnsTheTwoStepDeadline(t *testing.T) {
	app, pool, store := twoStepApp(t)
	id, email, _ := passwordUser(t, app, pool, auth.RoleEditor)
	answer := func(email, password string) string {
		t.Helper()
		resp := login(t, app, email, password)
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		names := make([]string, 0, len(resp.Header))
		for name := range resp.Header {
			names = append(names, name)
		}
		slices.Sort(names)
		return fmt.Sprintf("%d %s %v", resp.StatusCode, requestIDs.ReplaceAll(body, nil), names)
	}
	beforeRight := answer(email, sessionPassword)
	putTwoStepPolicy(t, app, `{"required_roles":["editor"],"grace_days":14}`)
	wrong, unknown := answer(email, "not the password"), answer("nobody@example.test", "not the password")
	if wrong != unknown {
		t.Errorf("a wrong password answers\n%s\nand an unknown address\n%s", wrong, unknown)
	}
	if right := answer(email, sessionPassword); right != beforeRight {
		t.Errorf("a right password answers\n%s\nwhile the time runs, and\n%s\nwithout the rule", right, beforeRight)
	}
	scoped, _, err := store.IssueToken(t.Context(), id, auth.Credential{}, auth.NewToken{Name: "scoped", Scopes: []string{string(auth.CapEntriesRead)}})
	if err != nil {
		t.Fatal(err)
	}
	if status, body := request(t, app, http.MethodGet, "/api/v1/admin/session", scoped, ""); status != http.StatusOK || strings.Contains(string(body), "two_factor_deadline") {
		t.Errorf("GET session with a scoped token = %d %s, want no deadline", status, body)
	}
}

func addTestPasskey(t *testing.T, pool *pgxpool.Pool, user uuid.UUID, cloned bool) {
	t.Helper()
	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO passkey_credentials (id, user_id, rp_id, credential_id, public_key, clone_warning)
		VALUES ($1, $2, 'localhost', $3, $3, $4)`, id, user, id[:], cloned); err != nil {
		t.Fatal(err)
	}
}

func addTestAuthenticator(t *testing.T, pool *pgxpool.Pool, user uuid.UUID, enabled bool) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), `INSERT INTO user_totp (user_id, secret_ciphertext, enabled, recovery_code_hashes) VALUES ($1, 'x', $2, '[]')`, user, enabled); err != nil {
		t.Fatal(err)
	}
}

func TestWhoIsMissingASecondStep(t *testing.T) {
	app, pool, store := twoStepApp(t)
	app1, passkey, cloned, unfinished := testdb.User(t, pool, "editor"), testdb.User(t, pool, "editor"), testdb.User(t, pool, "editor"), testdb.User(t, pool, "editor")
	none, left := testdb.User(t, pool, "author"), testdb.User(t, pool, "author")
	addTestAuthenticator(t, pool, app1, true)
	addTestAuthenticator(t, pool, unfinished, false)
	addTestPasskey(t, pool, passkey, false)
	addTestPasskey(t, pool, cloned, true)
	if _, err := store.DeactivateUser(t.Context(), left); err != nil {
		t.Fatal(err)
	}

	status, body := request(t, app, http.MethodGet, twoStepPolicyPath, adminToken, "")
	want := `"people":[{"role":"administrator","with_second_step":0,"without_second_step":1},` +
		`{"role":"editor","with_second_step":2,"without_second_step":2},` +
		`{"role":"author","with_second_step":0,"without_second_step":1},` +
		`{"role":"contributor","with_second_step":0,"without_second_step":0}]`
	if status != http.StatusOK || !strings.Contains(string(body), want) {
		t.Errorf("GET policy = %d %s, want %s", status, body, want)
	}

	list := func(token, query string) []string {
		t.Helper()
		status, body := request(t, app, http.MethodGet, "/api/v1/admin/users?"+query, token, "")
		var out struct {
			Data []struct {
				ID            string `json:"id"`
				HasSecondStep bool   `json:"has_second_step"`
			}
			Total int
		}
		if err := json.Unmarshal(body, &out); err != nil || status != http.StatusOK || out.Total != len(out.Data) {
			t.Fatalf("GET users?%s = %d %s, %v", query, status, body, err)
		}
		var ids []string
		for _, u := range out.Data {
			if u.HasSecondStep && strings.Contains(query, "missing") {
				t.Errorf("%s is listed as missing a second step they have", u.ID)
			}
			ids = append(ids, u.ID)
		}
		slices.Sort(ids)
		return ids
	}
	ids := func(users ...uuid.UUID) []string {
		var out []string
		for _, u := range users {
			out = append(out, u.String())
		}
		slices.Sort(out)
		return out
	}
	if got, want := list(adminToken, "second_step=missing&role=editor"), ids(cloned, unfinished); !slices.Equal(got, want) {
		t.Errorf("editors without a second step = %v, want %v", got, want)
	}
	if got, want := list(adminToken, "second_step=missing&role=author&status=active"), ids(none); !slices.Equal(got, want) {
		t.Errorf("active authors without a second step = %v, want %v", got, want)
	}
	if status, body := request(t, app, http.MethodGet, "/api/v1/admin/users?second_step=nope", adminToken, ""); status != http.StatusUnprocessableEntity {
		t.Errorf("an unknown filter = %d %s, want 422", status, body)
	}
	// Someone who may only pick a reviewer must not find out who has none.
	editorToken, _, err := store.CreateToken(t.Context(), app1, "editor", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := list(editorToken, "second_step=missing&role=editor"), ids(app1, passkey, cloned, unfinished); !slices.Equal(got, want) {
		t.Errorf("an editor's search with the filter = %v, want everyone, %v", got, want)
	}
}

// A token limited to users:manage lists and deactivates people, but must not
// learn which accounts a password alone opens.
func TestScopedTokensDoNotLearnWhoHasASecondStep(t *testing.T) {
	app, pool, _ := twoStepApp(t)
	person := testdb.User(t, pool, "author")
	limited := scopedToken(t, pool, testdb.User(t, pool, "administrator"), auth.CapUsersManage)
	settings := scopedToken(t, pool, testdb.User(t, pool, "administrator"), auth.CapSettingsManage)
	const field = `"has_second_step"`
	for _, tt := range []struct {
		name, method, path, token string
		status                    int
		want, wantNot             string
	}{
		{"the list with a limited token", http.MethodGet, "/api/v1/admin/users", limited, http.StatusOK, person.String(), field},
		{"the filter with a limited token", http.MethodGet, "/api/v1/admin/users?second_step=missing", limited, http.StatusForbidden, "scoped tokens cannot filter by second_step", person.String()},
		{"a deactivation with a limited token", http.MethodPost, "/api/v1/admin/users/" + person.String() + "/deactivate", limited, http.StatusOK, person.String(), field},
		{"the counts with a limited token", http.MethodGet, twoStepPolicyPath, settings, http.StatusOK, `"people":[]`, "with_second_step"},
		{"the list with a full token", http.MethodGet, "/api/v1/admin/users", adminToken, http.StatusOK, field + ":false", "scoped"},
	} {
		status, body := request(t, app, tt.method, tt.path, tt.token, "")
		if status != tt.status || !strings.Contains(string(body), tt.want) || strings.Contains(string(body), tt.wantNot) {
			t.Errorf("%s = %d %s, want %d with %s and without %s", tt.name, status, body, tt.status, tt.want, tt.wantNot)
		}
	}
}

func queuedKinds(t *testing.T, pool *pgxpool.Pool, kind string) int {
	t.Helper()
	return len(testdb.QueuedArgs[json.RawMessage](t, pool, kind))
}

func TestTwoStepReminderGoesOutOnceADay(t *testing.T) {
	app, pool, store := twoStepApp(t)
	missing, other, has := testdb.User(t, pool, "editor"), testdb.User(t, pool, "author"), testdb.User(t, pool, "editor")
	addTestPasskey(t, pool, has, false)
	left := testdb.User(t, pool, "editor")
	if _, err := store.DeactivateUser(t.Context(), left); err != nil {
		t.Fatal(err)
	}
	const kind = "two_factor_reminder_mail"
	path := func(id uuid.UUID) string { return "/api/v1/admin/users/" + id.String() + "/two-factor-reminder" }
	remind := func(what string, id uuid.UUID, token string, want, wantQueued int) {
		t.Helper()
		status, body := request(t, app, http.MethodPost, path(id), token, "")
		if status != want {
			t.Errorf("%s = %d %s, want %d", what, status, body, want)
		}
		if got := queuedKinds(t, pool, kind); got != wantQueued {
			t.Errorf("%s: %d reminders queued in all, want %d", what, got, wantQueued)
		}
	}
	editorToken, _, err := store.CreateToken(t.Context(), has, "editor", nil)
	if err != nil {
		t.Fatal(err)
	}
	remind("an editor's reminder", missing, editorToken, http.StatusForbidden, 0)
	limited := scopedToken(t, pool, testdb.User(t, pool, "administrator"), auth.CapUsersManage)
	remind("a limited token's reminder", missing, limited, http.StatusForbidden, 0)
	remind("a limited token's reminder to someone with a passkey", has, limited, http.StatusForbidden, 0)
	remind("the first reminder", missing, adminToken, http.StatusAccepted, 1)
	remind("a second one on the same day", missing, adminToken, http.StatusTooManyRequests, 1)
	remind("one to someone else", other, adminToken, http.StatusAccepted, 2)
	remind("one to someone with a passkey", has, adminToken, http.StatusUnprocessableEntity, 2)
	remind("one to a deactivated user", left, adminToken, http.StatusUnprocessableEntity, 2)
	remind("one to nobody", uuid.New(), adminToken, http.StatusNotFound, 2)

	passTwoStepTime(t, pool, 23*time.Hour)
	_, _, cookie := passwordUser(t, app, pool, auth.RoleAdministrator)
	resp := cookieRequest(t, app, http.MethodPost, path(missing), cookie, true, "")
	wait, err := strconv.Atoi(resp.Header.Get(fiber.HeaderRetryAfter))
	if resp.StatusCode != http.StatusTooManyRequests || err != nil || wait < 3500 || wait > 3600 {
		t.Errorf("23 hours later = %d with Retry-After %q, want 429 and about an hour", resp.StatusCode, resp.Header.Get(fiber.HeaderRetryAfter))
	}
	passTwoStepTime(t, pool, time.Hour)
	remind("one a day later", missing, adminToken, http.StatusAccepted, 3)

	noMail, _, _ := twoStepApp(t, func(d *httpapi.Deps) { d.Auth.SetEmailJobs(nil) })
	if status, body := request(t, noMail, http.MethodPost, path(testdb.User(t, pool, "editor")), adminToken, ""); status != http.StatusServiceUnavailable {
		t.Errorf("without a mail server = %d %s, want 503", status, body)
	}
}

func TestAdministratorResetsSomeonesTwoStepVerification(t *testing.T) {
	app, pool, store := twoStepApp(t)
	logs := captureResetLog(t)
	target, targetEmail, targetCookie := passwordUser(t, app, pool, auth.RoleEditor)
	addTestAuthenticator(t, pool, target, true)
	addTestPasskey(t, pool, target, false)
	targetToken, _, err := store.CreateToken(t.Context(), target, "automation", nil)
	if err != nil {
		t.Fatal(err)
	}
	admin, _, adminCookie := passwordUser(t, app, pool, auth.RoleAdministrator)
	_, _, editorCookie := passwordUser(t, app, pool, auth.RoleEditor)
	path := "/api/v1/admin/users/" + target.String() + "/two-factor"
	right := `{"password":"` + sessionPassword + `"}`
	const kind = "two_factor_reset_mail"
	untouched := func(what string) {
		t.Helper()
		var steps, sessions int
		if err := pool.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM user_totp WHERE user_id = $1) + (SELECT count(*) FROM passkey_credentials WHERE user_id = $1),
			(SELECT count(*) FROM admin_sessions WHERE user_id = $1)`, target).Scan(&steps, &sessions); err != nil {
			t.Fatal(err)
		}
		if queued := queuedKinds(t, pool, kind); steps != 2 || sessions != 1 || queued != 0 {
			t.Fatalf("%s left %d second steps, %d sessions and queued %d mails; want 2, 1 and 0", what, steps, sessions, queued)
		}
	}
	if status, body := request(t, app, http.MethodDelete, path, adminToken, right); status != http.StatusForbidden {
		t.Fatalf("reset with an API token = %d %s, want 403", status, body)
	}
	untouched("an API token")
	for _, tt := range []struct {
		name, cookie, body string
		want               int
	}{
		{"an editor", editorCookie, right, http.StatusForbidden},
		{"no password", adminCookie, "", http.StatusUnprocessableEntity},
		{"a wrong password", adminCookie, `{"password":"wrong password"}`, http.StatusUnauthorized},
	} {
		if status, body := cookieCall(t, app, http.MethodDelete, path, tt.cookie, tt.body); status != tt.want {
			t.Fatalf("reset with %s = %d %s, want %d", tt.name, status, body, tt.want)
		}
		untouched(tt.name)
	}

	if status, body := cookieCall(t, app, http.MethodDelete, path, adminCookie, right); status != http.StatusNoContent {
		t.Fatalf("reset = %d %s, want 204", status, body)
	}
	var steps int
	if err := pool.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM user_totp WHERE user_id = $1) + (SELECT count(*) FROM passkey_credentials WHERE user_id = $1)`, target).Scan(&steps); err != nil || steps != 0 {
		t.Errorf("second steps left = %d, %v; want none", steps, err)
	}
	if status, _ := cookieCall(t, app, http.MethodGet, "/api/v1/admin/session", targetCookie, ""); status != http.StatusUnauthorized {
		t.Errorf("their open session answers %d, want 401", status)
	}
	if status, _ := request(t, app, http.MethodGet, "/api/v1/admin/session", targetToken, ""); status != http.StatusOK {
		t.Errorf("their API token answers %d, want 200 as before", status)
	}
	if status, _ := cookieCall(t, app, http.MethodGet, "/api/v1/admin/session", adminCookie, ""); status != http.StatusOK {
		t.Errorf("the administrator's session answers %d, want 200", status)
	}
	if status, _ := twoStepSignIn(t, app, targetEmail); status != http.StatusOK {
		t.Errorf("sign-in with the same password = %d, want 200", status)
	}
	if queued := queuedKinds(t, pool, kind); queued != 1 {
		t.Errorf("%d mails queued, want 1", queued)
	}
	for _, want := range []string{`"event":"auth.two_factor_reset"`, `"administrator_id":"` + admin.String() + `"`, `"target_id":"` + target.String() + `"`} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("the log lacks %s:\n%s", want, logs)
		}
	}
	if status, body := cookieCall(t, app, http.MethodDelete, path, adminCookie, right); status != http.StatusNotFound {
		t.Errorf("a second reset = %d %s, want 404", status, body)
	}
}

// The account page refuses to turn off what the role needs, and the reset of
// someone else must not be a way around that for the caller's own account.
func TestAdministratorCannotResetTheirOwnWorkingTwoStepVerification(t *testing.T) {
	app, pool, store := twoStepApp(t)
	admin, _, cookie := passwordUser(t, app, pool, auth.RoleAdministrator)
	if _, err := store.StartTwoFactorEnrollment(t.Context(), admin); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE user_totp SET enabled = true WHERE user_id = $1`, admin); err != nil {
		t.Fatal(err)
	}
	if status, body := cookieCall(t, app, http.MethodDelete, "/api/v1/admin/users/"+admin.String()+"/two-factor", cookie, `{"password":"`+sessionPassword+`"}`); status != http.StatusConflict {
		t.Errorf("reset of the own account = %d %s, want 409", status, body)
	}
}

func TestTwoStepRulesAreClosedWhileViewingAsSomeone(t *testing.T) {
	app, pool, _ := twoStepApp(t)
	_, _, cookie := passwordUser(t, app, pool, auth.RoleAdministrator)
	viewed, target := testdb.User(t, pool, "editor"), testdb.User(t, pool, "editor")
	addTestAuthenticator(t, pool, target, true)
	missing := testdb.User(t, pool, "editor")
	if status, body := cookieCall(t, app, http.MethodPost, "/api/v1/admin/users/"+viewed.String()+"/impersonate", cookie, `{"reason":"check"}`); status != http.StatusCreated {
		t.Fatalf("view as = %d %s", status, body)
	}
	for _, tt := range []struct{ method, path, body string }{
		{http.MethodGet, twoStepPolicyPath, ""},
		{http.MethodPut, twoStepPolicyPath, `{"required_roles":["editor"],"grace_days":14}`},
		{http.MethodPost, "/api/v1/admin/users/" + missing.String() + "/two-factor-reminder", ""},
		{http.MethodDelete, "/api/v1/admin/users/" + target.String() + "/two-factor", `{"password":"` + sessionPassword + `"}`},
	} {
		if status, body := cookieCall(t, app, tt.method, tt.path, cookie, tt.body); status != http.StatusForbidden {
			t.Errorf("%s %s = %d %s, want 403", tt.method, tt.path, status, body)
		}
	}
}
