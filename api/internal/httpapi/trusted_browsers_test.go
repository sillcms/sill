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
func twoStepUser(t *testing.T, app *fiber.App, store *auth.Store) (email string, codes []string) {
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
	enrollment, err := store.StartTwoFactorEnrollment(t.Context(), u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.CompleteTwoFactorEnrollment(t.Context(), u.ID, testTOTPCode(t, enrollmentSecretFromURI(t, enrollment.URI))); err != nil {
		t.Fatal(err)
	}
	return email, enrollment.RecoveryCodes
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
	email, codes := twoStepUser(t, app, store)
	if _, trust := signInTrusting(t, app, email, codes[0]); trust != nil {
		t.Error("a site that never allowed it trusted a browser")
	}
	putTwoStepPolicy(t, app, `{"required_roles":[],"allow_trusted_browsers":true}`)
	resp, body := passwordSignIn(t, app, email, sessionPassword, nil)
	if want := `{"data":{"can_trust_browser":true,"method":"totp","setup_required":false,"two_factor_required":true}}`; resp.StatusCode != http.StatusAccepted || body != want {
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
	email, codes := twoStepUser(t, app, store)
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
		var names []string
		for name := range resp.Header {
			names = append(names, name)
		}
		slices.Sort(names)
		out, err := json.Marshal([]any{resp.StatusCode, problem, names, resp.Header.Values("Set-Cookie")})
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
	email, codes := twoStepUser(t, app, store)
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

func TestWhoMayNotSeeTrustedBrowsers(t *testing.T) {
	app, pool, store := twoStepApp(t)
	putTwoStepPolicy(t, app, `{"required_roles":[],"allow_trusted_browsers":true}`)
	email, codes := twoStepUser(t, app, store)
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
func passkeySignIn(t *testing.T, app *fiber.App, key registeredPasskey, extra string) (*http.Response, string) {
	t.Helper()
	key.credential.counter++
	assertion := createTestAssertion(t, key.credential, passkeyLoginChallenge(t, app), key.handle)
	return browserRequest(t, app, http.MethodPost, "/api/v1/admin/session/passkey/finish", strings.TrimSuffix(assertion, "}")+extra+"}")
}

func TestPasskeyAsTheOnlySecondStep(t *testing.T) {
	app, pool, _ := twoStepApp(t, func(d *httpapi.Deps) { d.PasskeysEnabled = true })
	email := uuid.NewString() + "@example.test"
	personWithPassword(t, pool, email)
	putTwoStepPolicy(t, app, `{"required_roles":["editor"],"grace_days":0,"allowed_methods":["passkey"],"allow_trusted_browsers":true}`)
	resp, body := passwordSignIn(t, app, email, sessionPassword, nil)
	if want := `{"data":{"can_trust_browser":false,"method":"passkey","setup_required":true,"two_factor_required":true}}`; resp.StatusCode != http.StatusAccepted || body != want {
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

	resp, body = passkeySignIn(t, app, key, `,"trust_browser":true`)
	trust := responseCookie(resp, trustCookieName)
	if resp.StatusCode != http.StatusOK || trust == nil {
		t.Fatalf("passkey sign-in = %d %s with trust cookie %v, want 200 with one", resp.StatusCode, body, trust)
	}
	resp, body = passwordSignIn(t, app, email, sessionPassword, nil)
	if want := `{"data":{"can_trust_browser":true,"method":"passkey","setup_required":false,"two_factor_required":true}}`; resp.StatusCode != http.StatusAccepted || body != want {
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
