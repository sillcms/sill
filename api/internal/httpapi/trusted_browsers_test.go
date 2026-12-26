package httpapi_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/testdb"
)

const (
	trustedBrowsersPath = "/api/v1/admin/security/trusted-browsers"
	trustCookieName     = "cms_trusted_browser"
)

// browserRequest sends a request with the CSRF header and these cookies.
func browserRequest(t *testing.T, app *fiber.App, method, path, body string, cookies ...*http.Cookie) (*http.Response, string) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(auth.CSRFHeader, "1")
	for _, c := range cookies {
		if c != nil {
			req.AddCookie(&http.Cookie{Name: c.Name, Value: c.Value})
		}
	}
	resp, err := app.Test(req, fiber.TestConfig{Timeout: 10 * time.Second})
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, string(out)
}

func passwordSignIn(t *testing.T, app *fiber.App, email, password string, trust *http.Cookie) (*http.Response, string) {
	t.Helper()
	return browserRequest(t, app, http.MethodPost, "/api/v1/admin/session", `{"email":"`+email+`","password":"`+password+`"}`, trust)
}

// twoStepUser is an editor with an authenticator app, and their recovery codes.
func twoStepUser(t *testing.T, app *fiber.App, store *auth.Store) (email string, codes []string, secret string) {
	t.Helper()
	email = uuid.NewString() + "@example.test"
	u, err := store.CreateUser(t.Context(), email, "Person", auth.RoleEditor)
	if err != nil {
		t.Fatal(err)
	}
	reset, _, err := store.CreateResetToken(t.Context(), email)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.ResetPassword(t.Context(), reset, sessionPassword); err != nil {
		t.Fatal(err)
	}
	signedIn, err := store.Login(t.Context(), email, sessionPassword, auth.LoginMetadata{})
	if err != nil {
		t.Fatal(err)
	}
	_, session, err := store.ResolveSession(t.Context(), signedIn.SessionToken)
	if err != nil {
		t.Fatal(err)
	}
	enrollment, err := store.StartTwoFactorEnrollment(t.Context(), u.ID)
	if err != nil {
		t.Fatal(err)
	}
	secret = enrollmentSecretFromURI(t, enrollment.URI)
	if err := store.CompleteTwoFactorEnrollment(t.Context(), u.ID, session.ID, testTOTPCode(t, secret)); err != nil {
		t.Fatal(err)
	}
	return email, enrollment.RecoveryCodes, secret
}

// signInTrusting gives the second step with a recovery code and asks to trust the
// browser. It returns the session's and the browser's cookie.
func signInTrusting(t *testing.T, app *fiber.App, email, code string) (session, trust *http.Cookie) {
	t.Helper()
	resp, body := passwordSignIn(t, app, email, sessionPassword, nil)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("password step = %d %s, want 202", resp.StatusCode, body)
	}
	resp, body = browserRequest(t, app, http.MethodPost, "/api/v1/admin/session/two-factor",
		`{"recovery_code":"`+code+`","trust_browser":true}`, sessionCookie(t, resp))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("second step = %d %s, want 200", resp.StatusCode, body)
	}
	return sessionCookie(t, resp), responseCookie(resp, trustCookieName)
}

func TestTrustedBrowserSignsInWithThePasswordAlone(t *testing.T) {
	app, _, store := twoStepApp(t, func(d *httpapi.Deps) { d.SiteURL = "https://example.test" })
	email, codes, _ := twoStepUser(t, app, store)
	if _, trust := signInTrusting(t, app, email, codes[0]); trust != nil {
		t.Error("a site that never allowed it trusted a browser")
	}
	putTwoStepPolicy(t, app, `{"required_roles":[],"allow_trusted_browsers":true}`)
	resp, body := passwordSignIn(t, app, email, sessionPassword, nil)
	if want := `{"data":{"can_trust_browser":true,"can_use_recovery_code":true,"method":"totp","setup_required":false,"two_factor_required":true}}`; resp.StatusCode != http.StatusAccepted || body != want {
		t.Errorf("password step = %d %s, want 202 %s", resp.StatusCode, body, want)
	}

	session, trust := signInTrusting(t, app, email, codes[1])
	if trust == nil {
		t.Fatal("no cookie for the trusted browser")
	}
	if !trust.HttpOnly || !trust.Secure || trust.SameSite != http.SameSiteStrictMode || trust.Path != "/api/v1/admin" || trust.Domain != "" {
		t.Errorf("cookie = %+v, want HttpOnly, Secure, Strict and only for the admin API", trust)
	}
	if left := time.Until(trust.Expires); left < 30*twoStepDay-time.Minute || left > 30*twoStepDay {
		t.Errorf("the cookie ends in %s, want 30 days", left)
	}

	resp, body = passwordSignIn(t, app, email, sessionPassword, trust)
	if resp.StatusCode != http.StatusOK || responseCookie(resp, trustCookieName) != nil {
		t.Errorf("sign-in on the trusted browser = %d %s with trust cookie %v, want 200 and no new one", resp.StatusCode, body, responseCookie(resp, trustCookieName))
	}

	_, body = browserRequest(t, app, http.MethodGet, trustedBrowsersPath, "", session, trust)
	var list struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &list); err != nil || len(list.Data) != 1 || list.Data[0]["current"] != true || list.Data[0]["last_used_at"] == nil {
		t.Fatalf("list = %s, %v; want this browser with a last use", body, err)
	}
	keys := make([]string, 0, 6)
	for key := range list.Data[0] {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	if want := []string{"created_at", "current", "device", "expires_at", "id", "last_used_at"}; !slices.Equal(keys, want) {
		t.Errorf("fields = %v, want %v and never the token", keys, want)
	}

	id, _ := list.Data[0]["id"].(string)
	if resp, body := browserRequest(t, app, http.MethodDelete, trustedBrowsersPath+"/"+id, "", session); resp.StatusCode != http.StatusNoContent {
		t.Errorf("remove one = %d %s, want 204", resp.StatusCode, body)
	}
	if resp, _ := browserRequest(t, app, http.MethodDelete, trustedBrowsersPath+"/"+id, "", session); resp.StatusCode != http.StatusNotFound {
		t.Errorf("remove it again = %d, want 404", resp.StatusCode)
	}
	if resp, _ := passwordSignIn(t, app, email, sessionPassword, trust); resp.StatusCode != http.StatusAccepted {
		t.Errorf("sign-in after the removal = %d, want 202", resp.StatusCode)
	}
	_, second := signInTrusting(t, app, email, codes[2])
	if resp, body := browserRequest(t, app, http.MethodDelete, trustedBrowsersPath, "", session); resp.StatusCode != http.StatusNoContent {
		t.Errorf("remove all = %d %s, want 204", resp.StatusCode, body)
	}
	if resp, _ := passwordSignIn(t, app, email, sessionPassword, second); resp.StatusCode != http.StatusAccepted {
		t.Errorf("sign-in after all were removed = %d, want 202", resp.StatusCode)
	}
}

// The answer to a wrong password is the same for everybody.
func TestAWrongPasswordTellsNothingAboutTrust(t *testing.T) {
	app, pool, store := twoStepApp(t)
	putTwoStepPolicy(t, app, `{"required_roles":[],"allow_trusted_browsers":true}`)
	email, codes, _ := twoStepUser(t, app, store)
	_, trust := signInTrusting(t, app, email, codes[0])
	if trust == nil {
		t.Fatal("no cookie for the trusted browser")
	}
	plain := uuid.NewString() + "@example.test"
	personWithPassword(t, pool, plain)
	answer := func(email string, trust *http.Cookie) string {
		resp, body := passwordSignIn(t, app, email, "wrong password!!", trust)
		var problem map[string]any
		if err := json.Unmarshal([]byte(body), &problem); err != nil {
			t.Fatalf("answer %s: %v", body, err)
		}
		delete(problem, "request_id")
		headers := resp.Header.Clone()
		// These differ between any two answers; the test compares every other value.
		for _, name := range []string{"Date", "Ratelimit-Remaining", "X-Request-Id"} {
			headers.Del(name)
		}
		out, err := json.Marshal([]any{resp.StatusCode, problem, headers})
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	want := answer(plain, nil)
	for name, got := range map[string]string{
		"someone with a second step":        answer(email, nil),
		"the trusted browser":               answer(email, trust),
		"another person on that browser":    answer(plain, trust),
		"nobody's address, trusted browser": answer("nobody@example.test", trust),
	} {
		if got != want {
			t.Errorf("%s:\n got %s\nwant %s", name, got, want)
		}
	}
}

func TestTrustSkipsNothingThatAsksAgain(t *testing.T) {
	app, pool, store := twoStepApp(t)
	putTwoStepPolicy(t, app, `{"required_roles":[],"allow_trusted_browsers":true}`)
	email, codes, _ := twoStepUser(t, app, store)
	if _, err := pool.Exec(t.Context(), `UPDATE users SET role = 'administrator' WHERE email = $1`, email); err != nil {
		t.Fatal(err)
	}
	other := testdb.User(t, pool, "editor")
	addTestAuthenticator(t, pool, other, true)
	_, trust := signInTrusting(t, app, email, codes[0])
	resp, body := passwordSignIn(t, app, email, sessionPassword, trust)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("trusted sign-in = %d %s, want 200", resp.StatusCode, body)
	}
	session := sessionCookie(t, resp)
	for _, tt := range []struct {
		name, method, path, body string
		status                   int
	}{
		{"changing the password", http.MethodPut, "/api/v1/admin/session/password", `{"current_password":"wrong password!!","new_password":"another long passphrase"}`, http.StatusUnauthorized},
		{"resetting somebody's second step", http.MethodDelete, "/api/v1/admin/users/" + other.String() + "/two-factor", `{}`, http.StatusUnprocessableEntity},
		{"turning two-step off", http.MethodDelete, "/api/v1/admin/security/two-factor", `{}`, http.StatusUnprocessableEntity},
		{"new recovery codes", http.MethodPost, "/api/v1/admin/security/two-factor/recovery-codes", `{}`, http.StatusUnprocessableEntity},
	} {
		if resp, body := browserRequest(t, app, tt.method, tt.path, tt.body, session, trust); resp.StatusCode != tt.status {
			t.Errorf("%s without a proof = %d %s, want %d", tt.name, resp.StatusCode, body, tt.status)
		}
	}
}

func TestATrustedBrowserProvesItselfAgain(t *testing.T) {
	app, pool, store := twoStepApp(t, func(d *httpapi.Deps) { d.PasskeysEnabled = true })
	putTwoStepPolicy(t, app, `{"required_roles":[],"allow_trusted_browsers":true}`)
	email, codes, secret := twoStepUser(t, app, store)
	first, trust := signInTrusting(t, app, email, codes[0])
	key := registerPasskeyForTest(t, app, first.Value, "Laptop")
	resp, body := passwordSignIn(t, app, email, sessionPassword, trust)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("trusted sign-in = %d %s, want 200", resp.StatusCode, body)
	}
	session := sessionCookie(t, resp)
	passwordOnly := `{"password":"` + sessionPassword + `"}`
	missing := "enter a current authenticator code or use a passkey"
	for _, tt := range []struct {
		name, method, path string
	}{
		{"new recovery codes", http.MethodPost, "/api/v1/admin/security/two-factor/recovery-codes"},
		{"turning the app off", http.MethodDelete, "/api/v1/admin/security/two-factor"},
		{"adding a passkey", http.MethodPost, "/api/v1/admin/security/passkeys/register/begin"},
		{"setting up an app", http.MethodPost, "/api/v1/admin/security/two-factor"},
		{"removing a passkey", http.MethodDelete, "/api/v1/admin/security/passkeys/" + key.id},
	} {
		resp, body := browserRequest(t, app, tt.method, tt.path, passwordOnly, session, trust)
		if resp.StatusCode != http.StatusUnauthorized || !strings.Contains(body, missing) {
			t.Errorf("%s with the password alone = %d %s, want 401 that asks for a second step", tt.name, resp.StatusCode, body)
		}
	}

	otherEmail := uuid.NewString() + "@example.test"
	personWithPassword(t, pool, otherEmail)
	otherKey := registerPasskeyForTest(t, app, sessionCookie(t, login(t, app, otherEmail, sessionPassword)).Value, "Other")
	otherKey.credential.counter++
	otherAssertion := createTestAssertion(t, otherKey.credential, passkeyLoginChallenge(t, app), otherKey.handle)
	resp, body = browserRequest(t, app, http.MethodPost, "/api/v1/admin/security/passkeys/register/begin",
		`{"password":"`+sessionPassword+`","passkey":`+otherAssertion+`}`, session, trust)
	if resp.StatusCode != http.StatusUnauthorized || !strings.Contains(body, "this passkey belongs to another account") {
		t.Fatalf("another person's passkey = %d %s, want 401 that says so", resp.StatusCode, body)
	}

	key.credential.counter++
	assertion := createTestAssertion(t, key.credential, passkeyLoginChallenge(t, app), key.handle)
	resp, body = browserRequest(t, app, http.MethodPost, "/api/v1/admin/security/passkeys/register/begin",
		`{"password":"`+sessionPassword+`","passkey":`+assertion+`}`, session, trust)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("adding a passkey with a passkey = %d %s, want 200", resp.StatusCode, body)
	}

	proof := func(code string) string { return `{"password":"` + sessionPassword + `","code":"` + code + `"}` }
	wrongPassword := strings.Replace(proof(testTOTPCodeAt(t, secret, time.Now().Add(30*time.Second))), sessionPassword, "wrong password!!", 1)
	resp, body = browserRequest(t, app, http.MethodPost, "/api/v1/admin/security/two-factor/recovery-codes", wrongPassword, session, trust)
	if resp.StatusCode != http.StatusUnauthorized || !strings.Contains(body, "invalid password") {
		t.Fatalf("a wrong password with a right code = %d %s, want 401 for the password", resp.StatusCode, body)
	}
	key.credential.counter++
	assertion = createTestAssertion(t, key.credential, passkeyLoginChallenge(t, app), key.handle)
	resp, body = browserRequest(t, app, http.MethodPost, "/api/v1/admin/security/two-factor/recovery-codes",
		`{"password":"`+sessionPassword+`","passkey":`+assertion+`}`, session, trust)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("new recovery codes with a passkey = %d %s, want 200", resp.StatusCode, body)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE user_totp SET last_used_step = NULL`); err != nil {
		t.Fatal(err)
	}
	resp, body = browserRequest(t, app, http.MethodDelete, "/api/v1/admin/security/two-factor", proof(testTOTPCodeAt(t, secret, time.Now().Add(30*time.Second))), session, trust)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("turning the app off with a code = %d %s, want 204", resp.StatusCode, body)
	}
	key.credential.counter++
	assertion = createTestAssertion(t, key.credential, passkeyLoginChallenge(t, app), key.handle)
	resp, body = browserRequest(t, app, http.MethodDelete, "/api/v1/admin/security/passkeys/"+key.id,
		`{"password":"`+sessionPassword+`","passkey":`+assertion+`}`, session, trust)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("removing a passkey with that passkey = %d %s, want 204", resp.StatusCode, body)
	}
	resp, body = browserRequest(t, app, http.MethodPost, "/api/v1/admin/security/two-factor", passwordOnly, session, trust)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("setting up an app with no method left = %d %s, want 200 for the password alone", resp.StatusCode, body)
	}
}

func TestWhoMayNotSeeTrustedBrowsers(t *testing.T) {
	app, pool, store := twoStepApp(t)
	putTwoStepPolicy(t, app, `{"required_roles":[],"allow_trusted_browsers":true}`)
	email, codes, _ := twoStepUser(t, app, store)
	_, trust := signInTrusting(t, app, email, codes[0])
	target, err := store.UserByEmail(t.Context(), email)
	if err != nil {
		t.Fatal(err)
	}
	everything := make([]auth.Capability, 0, len(auth.RoleCapabilities[auth.RoleAdministrator]))
	for scope := range auth.RoleCapabilities[auth.RoleAdministrator] {
		everything = append(everything, scope)
	}
	limited := scopedToken(t, pool, testdb.User(t, pool, "administrator"), everything...)
	for _, method := range []string{http.MethodGet, http.MethodDelete} {
		if status, body := request(t, app, method, trustedBrowsersPath, limited, ""); status != http.StatusForbidden {
			t.Errorf("%s with a limited token = %d %s, want 403", method, status, body)
		}
	}
	if status, body := request(t, app, http.MethodDelete, trustedBrowsersPath+"/"+uuid.NewString(), limited, ""); status != http.StatusForbidden {
		t.Errorf("DELETE of one with a limited token = %d %s, want 403", status, body)
	}
	if status, body := request(t, app, http.MethodGet, twoStepPolicyPath, limited, ""); status != http.StatusOK || strings.Contains(string(body), "allow") {
		t.Errorf("the rules with a limited token = %d %s, want them without the methods and the choice", status, body)
	}
	if status, body := request(t, app, http.MethodPut, twoStepPolicyPath, limited, `{"required_roles":[],"allow_trusted_browsers":false}`); status != http.StatusForbidden {
		t.Errorf("a change with a limited token = %d %s, want 403", status, body)
	}

	_, _, admin := passwordUser(t, app, pool, auth.RoleAdministrator)
	viewer := &http.Cookie{Name: auth.SessionCookieName, Value: admin}
	if resp, body := browserRequest(t, app, http.MethodPost, "/api/v1/admin/users/"+target.ID.String()+"/impersonate", `{"reason":"trust"}`, viewer); resp.StatusCode != http.StatusCreated {
		t.Fatalf("view as = %d %s, want 201", resp.StatusCode, body)
	}
	for _, tt := range [][2]string{{http.MethodGet, trustedBrowsersPath}, {http.MethodDelete, trustedBrowsersPath}, {http.MethodDelete, trustedBrowsersPath + "/" + uuid.NewString()}} {
		if resp, body := browserRequest(t, app, tt[0], tt[1], "", viewer); resp.StatusCode != http.StatusForbidden || !strings.Contains(body, "viewing as another user") {
			t.Errorf("%s %s while viewing as them = %d %s, want 403", tt[0], tt[1], resp.StatusCode, body)
		}
	}
	if resp, body := passwordSignIn(t, app, email, sessionPassword, trust); resp.StatusCode != http.StatusOK {
		t.Errorf("their sign-in afterwards = %d %s, want 200", resp.StatusCode, body)
	}
}

// passkeySignIn answers a passkey challenge as the browser would, with extra
// fields beside the credential.
func passkeySignIn(t *testing.T, app *fiber.App, key registeredPasskey, extra string, cookies ...*http.Cookie) (*http.Response, string) {
	t.Helper()
	key.credential.counter++
	assertion := createTestAssertion(t, key.credential, passkeyLoginChallenge(t, app), key.handle)
	return browserRequest(t, app, http.MethodPost, "/api/v1/admin/session/passkey/finish", strings.TrimSuffix(assertion, "}")+extra+"}", cookies...)
}

func TestPasskeyAsTheOnlySecondStep(t *testing.T) {
	app, pool, _ := twoStepApp(t, func(d *httpapi.Deps) { d.PasskeysEnabled = true })
	email := uuid.NewString() + "@example.test"
	personWithPassword(t, pool, email)
	putTwoStepPolicy(t, app, `{"required_roles":["editor"],"grace_days":0,"allowed_methods":["passkey"],"allow_trusted_browsers":true}`)
	resp, body := passwordSignIn(t, app, email, sessionPassword, nil)
	if want := `{"data":{"can_trust_browser":false,"can_use_recovery_code":false,"method":"passkey","setup_required":true,"two_factor_required":true}}`; resp.StatusCode != http.StatusAccepted || body != want {
		t.Fatalf("first sign-in = %d %s, want 202 %s", resp.StatusCode, body, want)
	}
	pending := sessionCookie(t, resp)
	if resp, body := browserRequest(t, app, http.MethodPost, "/api/v1/admin/security/two-factor", `{"password":"`+sessionPassword+`"}`, pending); resp.StatusCode != http.StatusConflict {
		t.Errorf("setting up an app = %d %s, want 409", resp.StatusCode, body)
	}
	if resp, _ := browserRequest(t, app, http.MethodGet, "/api/v1/admin/security/passkeys", "", pending); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("listing passkeys before the second step = %d, want 401", resp.StatusCode)
	}
	key := registerPasskeyForTest(t, app, pending.Value, "Laptop")
	if resp, body := browserRequest(t, app, http.MethodPost, "/api/v1/admin/security/passkeys/register/begin", `{"password":"`+sessionPassword+`"}`, pending); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("a second passkey with the password alone = %d %s, want 401", resp.StatusCode, body)
	}

	resp, body = passkeySignIn(t, app, key, `,"second_step":true,"trust_browser":true`, pending)
	trust := responseCookie(resp, trustCookieName)
	if resp.StatusCode != http.StatusOK || trust == nil {
		t.Fatalf("passkey sign-in = %d %s with trust cookie %v, want 200 with one", resp.StatusCode, body, trust)
	}
	resp, body = passwordSignIn(t, app, email, sessionPassword, nil)
	if want := `{"data":{"can_trust_browser":true,"can_use_recovery_code":true,"method":"passkey","setup_required":false,"two_factor_required":true}}`; resp.StatusCode != http.StatusAccepted || body != want {
		t.Errorf("password on another browser = %d %s, want 202 %s", resp.StatusCode, body, want)
	}
	if resp, body := browserRequest(t, app, http.MethodPost, "/api/v1/admin/security/passkeys/register/begin", `{"password":"`+sessionPassword+`"}`, sessionCookie(t, resp)); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("a new passkey instead of the second step = %d %s, want 401", resp.StatusCode, body)
	}
	if resp, body := passwordSignIn(t, app, email, sessionPassword, trust); resp.StatusCode != http.StatusOK {
		t.Errorf("password on the trusted browser = %d %s, want 200", resp.StatusCode, body)
	}

	// Once only the app counts, the passkey is as good as the password.
	putTwoStepPolicy(t, app, `{"required_roles":["editor"],"allowed_methods":["totp"]}`)
	resp, body = passkeySignIn(t, app, key, `,"trust_browser":true`)
	if resp.StatusCode != http.StatusAccepted || !strings.Contains(body, `"method":"totp","setup_required":true`) || responseCookie(resp, trustCookieName) != nil {
		t.Errorf("passkey that does not count = %d %s, want 202 with the app to set up and no trust", resp.StatusCode, body)
	}
}

// A passkey signs in on its own, so nothing but the waiting sign-in tells whose
// second step it is.
func TestThePasskeyOfSomebodyElseIsNoSecondStep(t *testing.T) {
	app, pool, store := twoStepApp(t, func(d *httpapi.Deps) { d.PasskeysEnabled = true })
	keys := map[string]registeredPasskey{}
	alice, bob := "alice@example.test", "bob@example.test"
	for _, email := range []string{alice, bob} {
		personWithPassword(t, pool, email)
		keys[email] = registerPasskeyForTest(t, app, sessionCookie(t, login(t, app, email, sessionPassword)).Value, "Laptop")
	}
	putTwoStepPolicy(t, app, `{"required_roles":["editor"],"grace_days":0,"allow_trusted_browsers":true}`)
	const extra = `,"second_step":true,"trust_browser":true`
	bobUser, err := store.UserByEmail(t.Context(), bob)
	if err != nil {
		t.Fatal(err)
	}
	made := func() (n int) {
		if err := pool.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM admin_sessions WHERE user_id = $1) + (SELECT count(*) FROM trusted_browsers)`, bobUser.ID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	resp, body := passwordSignIn(t, app, alice, sessionPassword, nil)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("the password of the first person = %d %s, want 202", resp.StatusCode, body)
	}
	waiting, before := sessionCookie(t, resp), made()
	resp, body = passkeySignIn(t, app, keys[bob], extra, waiting)
	if resp.StatusCode != http.StatusUnauthorized || !strings.Contains(body, `"detail":"this passkey belongs to another account"`) {
		t.Errorf("somebody else's passkey = %d %s, want 401 that says so", resp.StatusCode, body)
	}
	if cookies := resp.Header.Values("Set-Cookie"); len(cookies) != 0 || made() != before {
		t.Errorf("somebody else's passkey set %d cookies and made %d sessions and trusted browsers, want none", len(cookies), made()-before)
	}
	if strings.Contains(body, alice) || strings.Contains(body, bob) {
		t.Errorf("the answer names an account: %s", body)
	}
	failures := func(email string) (n int) {
		t.Helper()
		if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM login_history h JOIN users u ON u.id = h.user_id
			WHERE u.email = $1 AND h.method = 'passkey' AND NOT h.success`, email).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if got := failures(alice); got != 1 {
		t.Errorf("refused passkeys in the history of the waiting sign-in = %d, want 1", got)
	}
	if got := failures(bob); got != 0 {
		t.Errorf("refused passkeys in the passkey owner's history = %d, want 0", got)
	}

	resp, body = passkeySignIn(t, app, keys[alice], extra, waiting)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, alice) || responseCookie(resp, trustCookieName) == nil {
		t.Errorf("their own passkey = %d %s, want 200 for them and the trust", resp.StatusCode, body)
	}
	if resp, body := passkeySignIn(t, app, keys[bob], extra); resp.StatusCode != http.StatusUnauthorized || !strings.Contains(body, `"detail":"unauthorized"`) {
		t.Errorf("a second step without a waiting sign-in = %d %s, want 401", resp.StatusCode, body)
	}
	if resp, body := passkeySignIn(t, app, keys[bob], "", waiting); resp.StatusCode != http.StatusOK || !strings.Contains(body, bob) {
		t.Errorf("a passkey on its own = %d %s, want 200 for its owner", resp.StatusCode, body)
	}
}

func TestARemovedPasskeyCountsNoFailureForItsFormerOwner(t *testing.T) {
	app, pool, _ := twoStepApp(t, func(d *httpapi.Deps) { d.PasskeysEnabled = true })
	email := "removed-passkey@example.test"
	personWithPassword(t, pool, email)
	key := registerPasskeyForTest(t, app, sessionCookie(t, login(t, app, email, sessionPassword)).Value, "Removed")
	if _, err := pool.Exec(t.Context(), `DELETE FROM passkey_credentials WHERE id = $1`, key.id); err != nil {
		t.Fatal(err)
	}
	if resp, body := passkeySignIn(t, app, key, ""); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("removed passkey = %d %s, want 401", resp.StatusCode, body)
	}
	var failures int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM login_history h JOIN users u ON u.id = h.user_id
		WHERE u.email = $1 AND h.method = 'passkey' AND NOT h.success`, email).Scan(&failures); err != nil {
		t.Fatal(err)
	}
	if failures != 0 {
		t.Errorf("failures of the removed passkey in its former owner's history = %d, want 0", failures)
	}
}

// passkeySetUp starts adding a passkey with cookie and returns the request that
// passkeySetUp starts adding a passkey with cookie and returns the request that
// finishes it, for use outside the test's goroutine.
func passkeySetUp(t *testing.T, app *fiber.App, cookie *http.Cookie) func() (int, error) {
	t.Helper()
	resp, body := browserRequest(t, app, http.MethodPost, "/api/v1/admin/security/passkeys/register/begin", `{"password":"`+sessionPassword+`"}`, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("begin registration = %d %s, want 200", resp.StatusCode, body)
	}
	attestation := createTestAttestation(t, newTestAuthenticator(t), newTestPasskeyCredential(t), []byte(body))
	return func() (int, error) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/security/passkeys/register/finish", strings.NewReader(`{"name":"","credential":`+attestation+`}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(auth.CSRFHeader, "1")
		req.AddCookie(&http.Cookie{Name: cookie.Name, Value: cookie.Value})
		resp, err := app.Test(req, fiber.TestConfig{Timeout: 10 * time.Second})
		if err != nil {
			return 0, err
		}
		return resp.StatusCode, resp.Body.Close()
	}
}

func TestTwoSetUpsAtOnceAddOneSecondStep(t *testing.T) {
	app, pool, _ := twoStepApp(t, func(d *httpapi.Deps) { d.PasskeysEnabled = true })
	email := uuid.NewString() + "@example.test"
	personWithPassword(t, pool, email)
	putTwoStepPolicy(t, app, `{"required_roles":["editor"],"grace_days":0}`)
	status := make([]int, 2)
	ops := make([]func() error, 2)
	for i := range ops {
		resp, body := passwordSignIn(t, app, email, sessionPassword, nil)
		if resp.StatusCode != http.StatusAccepted {
			t.Fatalf("sign-in = %d %s, want 202", resp.StatusCode, body)
		}
		finish := passkeySetUp(t, app, sessionCookie(t, resp))
		ops[i] = func() (err error) {
			status[i], err = finish()
			return err
		}
	}
	for _, err := range testdb.QueueBehindTable(t, pool, "passkey_credentials", ops...) {
		if err != nil {
			t.Fatal(err)
		}
	}
	var passkeys int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM passkey_credentials`).Scan(&passkeys); err != nil {
		t.Fatal(err)
	}
	if want := []int{http.StatusCreated, http.StatusUnauthorized}; !slices.Equal(status, want) || passkeys != 1 {
		t.Errorf("two first passkeys at once = %v with %d saved, want %v with 1", status, passkeys, want)
	}
}

func TestASignInThatWaitsForSetUpEndsWithTheFirstSecondStep(t *testing.T) {
	app, pool, _ := twoStepApp(t, func(d *httpapi.Deps) { d.PasskeysEnabled = true })
	email := uuid.NewString() + "@example.test"
	personWithPassword(t, pool, email)
	signedIn := sessionCookie(t, login(t, app, email, sessionPassword))
	putTwoStepPolicy(t, app, `{"required_roles":["editor"],"grace_days":0}`)
	resp, _ := passwordSignIn(t, app, email, sessionPassword, nil)
	waiting := sessionCookie(t, resp)
	resp, body := browserRequest(t, app, http.MethodPost, "/api/v1/admin/security/two-factor", `{"password":"`+sessionPassword+`"}`, waiting)
	var started struct{ Data struct{ URI string } }
	if err := json.Unmarshal([]byte(body), &started); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("start of the set-up = %d %s, %v; want 200", resp.StatusCode, body, err)
	}
	code := testTOTPCode(t, enrollmentSecretFromURI(t, started.Data.URI))
	if status, err := passkeySetUp(t, app, signedIn)(); err != nil || status != http.StatusCreated {
		t.Fatalf("a passkey from the open session = %d, %v; want 201", status, err)
	}
	for _, path := range []string{"/api/v1/admin/security/two-factor/verify", "/api/v1/admin/session/two-factor"} {
		if resp, body := browserRequest(t, app, http.MethodPost, path, `{"code":"`+code+`"}`, waiting); resp.StatusCode != http.StatusUnauthorized || !strings.Contains(body, `"detail":"unauthorized"`) {
			t.Errorf("%s from the sign-in that waited = %d %s, want 401", path, resp.StatusCode, body)
		}
	}
	if resp, body := browserRequest(t, app, http.MethodGet, "/api/v1/admin/session", "", signedIn); resp.StatusCode != http.StatusOK {
		t.Errorf("the session that added the passkey = %d %s, want 200", resp.StatusCode, body)
	}
}

func TestSettingUpASecondStepSendsTheRenewedSession(t *testing.T) {
	app, pool, _ := twoStepApp(t, func(d *httpapi.Deps) {
		d.PasskeysEnabled = true
		if err := d.Auth.EnableSessionRotation("test-only session secret"); err != nil {
			t.Fatal(err)
		}
	})
	email := uuid.NewString() + "@example.test"
	personWithPassword(t, pool, email)
	session := sessionCookie(t, login(t, app, email, sessionPassword))
	for _, tt := range [][3]string{
		{http.MethodPost, "/api/v1/admin/security/passkeys/register/begin", `{"password":"` + sessionPassword + `"}`},
		{http.MethodPost, "/api/v1/admin/security/passkeys/register/finish", `{"credential":{}}`},
		{http.MethodGet, "/api/v1/admin/security/two-factor", ""},
	} {
		if _, err := pool.Exec(t.Context(), `UPDATE admin_sessions SET token_created_at = now() - interval '16 minutes'`); err != nil {
			t.Fatal(err)
		}
		resp, body := browserRequest(t, app, tt[0], tt[1], tt[2], session)
		renewed := responseCookie(resp, auth.SessionCookieName)
		if renewed == nil || renewed.Value == "" || renewed.Value == session.Value {
			t.Fatalf("%s %s = %d %s without a renewed session cookie", tt[0], tt[1], resp.StatusCode, body)
		}
		session = renewed
	}
}
