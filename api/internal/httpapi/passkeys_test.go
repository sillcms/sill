package httpapi_test

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/httpapi"
)

func passkeyApp(t *testing.T) (*fiber.App, *pgxpool.Pool) {
	t.Helper()
	return newApp(t, func(d *httpapi.Deps) {
		if err := d.Auth.ConfigurePasskeys("localhost", []string{testPasskeyOrigin}); err != nil {
			t.Fatalf("configure passkeys: %v", err)
		}
		if err := d.Auth.ConfigureTwoFactor("test-only two-factor key", "Test CMS"); err != nil {
			t.Fatalf("configure two-factor: %v", err)
		}
		d.PasskeysEnabled = true
		d.TwoFactorEnabled = true
	})
}

func readResponseBody(t *testing.T, resp *http.Response) []byte {
	t.Helper()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	return body
}

type registeredPasskey struct {
	credential *testPasskeyCredential
	handle     []byte
}

func registerPasskeyForTest(t *testing.T, app *fiber.App, cookie, name string) registeredPasskey {
	t.Helper()
	begin := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/security/passkeys/register/begin", cookie, true,
		`{"password":"`+sessionPassword+`"}`)
	beginBody := readResponseBody(t, begin)
	if begin.StatusCode != http.StatusOK {
		t.Fatalf("begin registration status = %d %s, want 200", begin.StatusCode, beginBody)
	}
	credential := newTestPasskeyCredential(t)
	attestation := createTestAttestation(t, newTestAuthenticator(t), credential, beginBody)
	finish := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/security/passkeys/register/finish", cookie, true,
		`{"name":"`+name+`","credential":`+attestation+`}`)
	if finish.StatusCode != http.StatusCreated {
		t.Fatalf("finish registration status = %d %s, want 201", finish.StatusCode, readResponseBody(t, finish))
	}
	var opts testCreationOptions
	if err := json.Unmarshal(beginBody, &opts); err != nil {
		t.Fatalf("parse creation options: %v", err)
	}
	handle, err := base64.RawURLEncoding.DecodeString(opts.Data.PublicKey.User.ID)
	if err != nil {
		t.Fatalf("decode user handle: %v", err)
	}
	return registeredPasskey{credential: credential, handle: handle}
}

func passkeyLoginChallenge(t *testing.T, app *fiber.App) []byte {
	t.Helper()
	resp := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/session/passkey/begin", "", false, "")
	body := readResponseBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("begin passkey login status = %d %s, want 200", resp.StatusCode, body)
	}
	return body
}

func TestPasskeyRegistration(t *testing.T) {
	app, pool := passkeyApp(t)
	personWithPassword(t, pool, "passkey@example.test")
	loginResp := login(t, app, "passkey@example.test", sessionPassword)
	if loginResp.StatusCode != http.StatusOK {
		t.Fatalf("login status = %d, want 200", loginResp.StatusCode)
	}
	cookie := sessionCookie(t, loginResp).Value
	beginPath := "/api/v1/admin/security/passkeys/register/begin"
	finishPath := "/api/v1/admin/security/passkeys/register/finish"

	if resp := cookieRequest(t, app, http.MethodPost, beginPath, cookie, false, `{"password":"`+sessionPassword+`"}`); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("begin without CSRF status = %d, want 403", resp.StatusCode)
	}
	if status, _ := request(t, app, http.MethodPost, beginPath, adminToken, `{"password":"`+sessionPassword+`"}`); status != http.StatusForbidden {
		t.Fatalf("begin with bearer token status = %d, want 403", status)
	}
	if resp := cookieRequest(t, app, http.MethodPost, beginPath, cookie, true, `{}`); resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("begin without password status = %d, want 422", resp.StatusCode)
	}
	if resp := cookieRequest(t, app, http.MethodPost, beginPath, cookie, true, `{"password":"wrong password!!"}`); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("begin with wrong password status = %d, want 401", resp.StatusCode)
	}
	var failures int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM login_history WHERE email = 'passkey@example.test' AND method = 'reauth_password' AND NOT success`).Scan(&failures); err != nil {
		t.Fatalf("count reauthentication failures: %v", err)
	}
	if failures != 1 {
		t.Fatalf("reauthentication failures = %d, want 1", failures)
	}

	begin := cookieRequest(t, app, http.MethodPost, beginPath, cookie, true, `{"password":"`+sessionPassword+`"}`)
	beginBody := readResponseBody(t, begin)
	if begin.StatusCode != http.StatusOK {
		t.Fatalf("begin status = %d %s, want 200", begin.StatusCode, beginBody)
	}
	if !strings.Contains(string(beginBody), `"publicKey"`) || !strings.Contains(string(beginBody), `"challenge"`) {
		t.Fatalf("begin body %s lacks publicKey.challenge", beginBody)
	}
	credential := createTestAttestation(t, newTestAuthenticator(t), newTestPasskeyCredential(t), beginBody)

	finish := cookieRequest(t, app, http.MethodPost, finishPath, cookie, true,
		`{"name":"Work Mac","credential":`+credential+`}`)
	finishBody := readResponseBody(t, finish)
	if finish.StatusCode != http.StatusCreated {
		t.Fatalf("finish status = %d %s, want 201", finish.StatusCode, finishBody)
	}
	var created struct {
		Data struct {
			ID         string   `json:"id"`
			Name       string   `json:"name"`
			Transports []string `json:"transports"`
		} `json:"data"`
	}
	if err := json.Unmarshal(finishBody, &created); err != nil {
		t.Fatalf("parse finish body %s: %v", finishBody, err)
	}
	if created.Data.ID == "" || created.Data.Name != "Work Mac" || len(created.Data.Transports) != 1 || created.Data.Transports[0] != "internal" {
		t.Fatalf("created passkey = %+v, want named passkey with internal transport", created.Data)
	}

	replay := cookieRequest(t, app, http.MethodPost, finishPath, cookie, true,
		`{"name":"Replay","credential":`+credential+`}`)
	if replay.StatusCode != http.StatusUnauthorized {
		t.Fatalf("replay finish status = %d, want 401", replay.StatusCode)
	}
}

func TestPasskeySignIn(t *testing.T) {
	app, pool := passkeyApp(t)
	personWithPassword(t, pool, "passkey-login@example.test")
	loginResp := login(t, app, "passkey-login@example.test", sessionPassword)
	if loginResp.StatusCode != http.StatusOK {
		t.Fatalf("login status = %d, want 200", loginResp.StatusCode)
	}
	cookie := sessionCookie(t, loginResp).Value
	registered := registerPasskeyForTest(t, app, cookie, "Sign-in key")
	var userID string
	if err := pool.QueryRow(t.Context(), `SELECT id FROM users WHERE email = 'passkey-login@example.test'`).Scan(&userID); err != nil {
		t.Fatalf("read user id: %v", err)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO user_totp (user_id, secret_ciphertext, recovery_code_hashes, enabled)
		VALUES ($1, 'ciphertext', '[]', true)`, userID); err != nil {
		t.Fatalf("enable two-factor row: %v", err)
	}

	challenge := passkeyLoginChallenge(t, app)
	registered.credential.counter = 1
	assertion := createTestAssertion(t, registered.credential, challenge, registered.handle)
	if resp := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/session/passkey/finish", "", false, assertion); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("finish without CSRF status = %d, want 403", resp.StatusCode)
	}
	finish := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/session/passkey/finish", "", true, assertion)
	finishBody := readResponseBody(t, finish)
	if finish.StatusCode != http.StatusOK {
		t.Fatalf("finish passkey login status = %d %s, want 200", finish.StatusCode, finishBody)
	}
	passkeyCookie := sessionCookie(t, finish).Value
	me := cookieRequest(t, app, http.MethodGet, "/api/v1/admin/session", passkeyCookie, false, "")
	if me.StatusCode != http.StatusOK {
		t.Fatalf("passkey session status = %d, want a full verified session", me.StatusCode)
	}
	var successes int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM login_history
		WHERE user_id = $1 AND method = 'passkey' AND success`, userID).Scan(&successes); err != nil {
		t.Fatalf("count passkey successes: %v", err)
	}
	if successes != 1 {
		t.Fatalf("passkey login successes = %d, want 1", successes)
	}

	// Reusing the same sign count is clone evidence: refuse it and count the failure.
	challenge = passkeyLoginChallenge(t, app)
	cloned := createTestAssertion(t, registered.credential, challenge, registered.handle)
	resp := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/session/passkey/finish", "", true, cloned)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("cloned sign-in status = %d, want 401", resp.StatusCode)
	}
	store := auth.NewStore(pool)
	failures, err := store.CountFailedTwoFactorAttempts(t.Context(), uuid.MustParse(userID), 15*time.Minute)
	if err != nil {
		t.Fatalf("count two-factor failures: %v", err)
	}
	if failures != 1 {
		t.Fatalf("two-factor failure count after cloned passkey = %d, want 1", failures)
	}

	for range 9 {
		if _, err := pool.Exec(t.Context(), `INSERT INTO login_history (id, user_id, email, success, method)
			VALUES (gen_random_uuid(), $1, 'passkey-login@example.test', false, 'passkey')`, userID); err != nil {
			t.Fatalf("insert passkey failure: %v", err)
		}
	}
	challenge = passkeyLoginChallenge(t, app)
	registered.credential.counter = 2
	assertion = createTestAssertion(t, registered.credential, challenge, registered.handle)
	resp = cookieRequest(t, app, http.MethodPost, "/api/v1/admin/session/passkey/finish", "", true, assertion)
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("limited passkey sign-in status = %d, want 429", resp.StatusCode)
	}
}

func TestPasskeyRoutesAbsentWhenDisabled(t *testing.T) {
	app, _ := newApp(t)
	for _, path := range []string{
		"/api/v1/admin/security/passkeys/register/begin",
		"/api/v1/admin/security/passkeys/register/finish",
		"/api/v1/admin/session/passkey/begin",
		"/api/v1/admin/session/passkey/finish",
	} {
		resp := cookieRequest(t, app, http.MethodPost, path, "", true, `{}`)
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("disabled %s status = %d, want 404", path, resp.StatusCode)
		}
	}
}
