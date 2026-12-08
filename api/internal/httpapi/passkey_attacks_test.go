package httpapi_test

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
)

func attackAssertion(t *testing.T, cred *testPasskeyCredential, beginBody, handle []byte, origin, typ string, flags byte) string {
	t.Helper()
	var opts testAssertionOptions
	if err := json.Unmarshal(beginBody, &opts); err != nil {
		t.Fatalf("parse options: %v", err)
	}
	clientData, _ := json.Marshal(testClientData{Type: typ, Challenge: opts.Data.PublicKey.Challenge, Origin: origin})
	authData := testAuthenticatorData("localhost", flags, cred.counter)
	credID := base64.RawURLEncoding.EncodeToString(cred.id)
	body, _ := json.Marshal(map[string]any{
		"type": "public-key", "id": credID, "rawId": credID,
		"response": map[string]any{
			"authenticatorData": base64.RawURLEncoding.EncodeToString(authData),
			"clientDataJSON":    base64.RawURLEncoding.EncodeToString(clientData),
			"signature":         base64.RawURLEncoding.EncodeToString(testSign(authData, clientData, cred.key)),
			"userHandle":        base64.RawURLEncoding.EncodeToString(handle),
		},
		"clientExtensionResults": map[string]any{},
	})
	return string(body)
}

func finishLogin(t *testing.T, app *fiber.App, body string) int {
	t.Helper()
	return cookieRequest(t, app, http.MethodPost, "/api/v1/admin/session/passkey/finish", "", true, body).StatusCode
}

func reviewUser(t *testing.T, app *fiber.App, email string) (string, string) {
	t.Helper()
	_, pool := app, (any)(nil)
	_ = pool
	resp := login(t, app, email, sessionPassword)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login %s = %d", email, resp.StatusCode)
	}
	return sessionCookie(t, resp).Value, email
}

func TestPasskeyAttacks(t *testing.T) {
	app, pool := passkeyApp(t)
	personWithPassword(t, pool, "a@example.test")
	personWithPassword(t, pool, "b@example.test")
	cookieA, _ := reviewUser(t, app, "a@example.test")
	_, _ = reviewUser(t, app, "b@example.test")
	reg := registerPasskeyForTest(t, app, cookieA, "A key")

	t.Run("synced passkey counter 0 signs in twice", func(t *testing.T) {
		for i := range 2 {
			if s := finishLogin(t, app, createTestAssertion(t, reg.credential, passkeyLoginChallenge(t, app), reg.handle)); s != http.StatusOK {
				t.Fatalf("zero-counter sign-in %d = %d, want 200", i, s)
			}
		}
	})
	t.Run("login assertion replay refused", func(t *testing.T) {
		a := createTestAssertion(t, reg.credential, passkeyLoginChallenge(t, app), reg.handle)
		if s := finishLogin(t, app, a); s != http.StatusOK {
			t.Fatalf("first = %d", s)
		}
		if s := finishLogin(t, app, a); s != http.StatusUnauthorized {
			t.Fatalf("replay = %d, want 401", s)
		}
	})
	t.Run("registration challenge cannot sign in", func(t *testing.T) {
		begin := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/security/passkeys/register/begin", cookieA, true, `{"password":"`+sessionPassword+`"}`)
		body := readResponseBody(t, begin)
		if s := finishLogin(t, app, createTestAssertion(t, reg.credential, body, reg.handle)); s != http.StatusUnauthorized {
			t.Fatalf("register challenge used for login = %d, want 401", s)
		}
	})
	t.Run("login challenge cannot register", func(t *testing.T) {
		body := passkeyLoginChallenge(t, app)
		// login options have no user; reuse attestation builder with login challenge
		var o testAssertionOptions
		_ = json.Unmarshal(body, &o)
		fake := `{"data":{"publicKey":{"challenge":"` + o.Data.PublicKey.Challenge + `","user":{"id":""}}}}`
		att := createTestAttestation(t, newTestAuthenticator(t), newTestPasskeyCredential(t), []byte(fake))
		resp := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/security/passkeys/register/finish", cookieA, true, `{"name":"x","credential":`+att+`}`)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("login challenge used to register = %d, want 401", resp.StatusCode)
		}
	})
	t.Run("wrong origin refused", func(t *testing.T) {
		a := attackAssertion(t, reg.credential, passkeyLoginChallenge(t, app), reg.handle, "https://evil.test", "webauthn.get", 0x05)
		if s := finishLogin(t, app, a); s != http.StatusUnauthorized {
			t.Fatalf("wrong origin = %d, want 401", s)
		}
	})
	t.Run("wrong ceremony type refused", func(t *testing.T) {
		a := attackAssertion(t, reg.credential, passkeyLoginChallenge(t, app), reg.handle, testPasskeyOrigin, "webauthn.create", 0x05)
		if s := finishLogin(t, app, a); s != http.StatusUnauthorized {
			t.Fatalf("type create on login = %d, want 401", s)
		}
	})
	t.Run("no user verification refused", func(t *testing.T) {
		a := attackAssertion(t, reg.credential, passkeyLoginChallenge(t, app), reg.handle, testPasskeyOrigin, "webauthn.get", 0x01)
		if s := finishLogin(t, app, a); s != http.StatusUnauthorized {
			t.Fatalf("UV=0 = %d, want 401", s)
		}
	})
	t.Run("expired challenge refused", func(t *testing.T) {
		body := passkeyLoginChallenge(t, app)
		if _, err := pool.Exec(t.Context(), `UPDATE passkey_challenges SET expires_at = now() - interval '1 second'`); err != nil {
			t.Fatal(err)
		}
		if s := finishLogin(t, app, createTestAssertion(t, reg.credential, body, reg.handle)); s != http.StatusUnauthorized {
			t.Fatalf("expired = %d, want 401", s)
		}
	})
}

func TestPasskeyEnumerationAndDelete(t *testing.T) {
	app, pool := passkeyApp(t)
	personWithPassword(t, pool, "a@example.test")
	personWithPassword(t, pool, "b@example.test")
	cookieA, _ := reviewUser(t, app, "a@example.test")
	cookieB, _ := reviewUser(t, app, "b@example.test")
	reg := registerPasskeyForTest(t, app, cookieA, "A key")
	t.Run("unknown handle and no-passkey user look the same", func(t *testing.T) {
		var handleB []byte
		// B has a handle only after begin; give B one by beginning registration.
		cookieRequest(t, app, http.MethodPost, "/api/v1/admin/security/passkeys/register/begin", cookieB, true, `{"password":"`+sessionPassword+`"}`)
		if err := pool.QueryRow(t.Context(), `SELECT h.handle FROM passkey_handles h JOIN users u ON u.id=h.user_id WHERE u.email='b@example.test'`).Scan(&handleB); err != nil {
			t.Fatal(err)
		}
		r1 := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/session/passkey/finish", "", true, createTestAssertion(t, reg.credential, passkeyLoginChallenge(t, app), []byte("nobody-nobody-nobody")))
		r2 := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/session/passkey/finish", "", true, createTestAssertion(t, reg.credential, passkeyLoginChallenge(t, app), handleB))
		b1, b2 := readResponseBody(t, r1), readResponseBody(t, r2)
		var p1, p2 struct{ Detail, Code string }
		_ = json.Unmarshal(b1, &p1)
		_ = json.Unmarshal(b2, &p2)
		if r1.StatusCode != r2.StatusCode || p1 != p2 {
			t.Fatalf("unknown=%d %s, no-passkey=%d %s", r1.StatusCode, b1, r2.StatusCode, b2)
		}
	})
	t.Run("deleted user cannot sign in", func(t *testing.T) {
		if _, err := pool.Exec(t.Context(), `DELETE FROM users WHERE email='a@example.test'`); err != nil {
			t.Fatal(err)
		}
		if s := finishLogin(t, app, createTestAssertion(t, reg.credential, passkeyLoginChallenge(t, app), reg.handle)); s != http.StatusUnauthorized {
			t.Fatalf("deleted user = %d, want 401", s)
		}
	})
}

func TestPasskeyManagementAttacks(t *testing.T) {
	app, pool := passkeyApp(t)
	personWithPassword(t, pool, "a@example.test")
	personWithPassword(t, pool, "b@example.test")
	cookieA, _ := reviewUser(t, app, "a@example.test")
	cookieB, _ := reviewUser(t, app, "b@example.test")
	reg := registerPasskeyForTest(t, app, cookieA, "A key")
	t.Run("register challenge bound to session and user", func(t *testing.T) {
		begin := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/security/passkeys/register/begin", cookieA, true, `{"password":"`+sessionPassword+`"}`)
		body := readResponseBody(t, begin)
		att := createTestAttestation(t, newTestAuthenticator(t), newTestPasskeyCredential(t), body)
		cookieA2, _ := reviewUser(t, app, "a@example.test")
		for name, c := range map[string]string{"other session": cookieA2, "other user": cookieB} {
			resp := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/security/passkeys/register/finish", c, true, `{"name":"x","credential":`+att+`}`)
			if resp.StatusCode != http.StatusUnauthorized {
				t.Fatalf("%s finishing A's challenge = %d, want 401", name, resp.StatusCode)
			}
		}
	})
	t.Run("duplicate credential id from another user", func(t *testing.T) {
		begin := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/security/passkeys/register/begin", cookieB, true, `{"password":"`+sessionPassword+`"}`)
		body := readResponseBody(t, begin)
		att := createTestAttestation(t, newTestAuthenticator(t), reg.credential, body)
		resp := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/security/passkeys/register/finish", cookieB, true, `{"name":"dup","credential":`+att+`}`)
		if resp.StatusCode != http.StatusConflict {
			t.Fatalf("duplicate = %d %s, want 409", resp.StatusCode, readResponseBody(t, resp))
		}
	})
	t.Run("bearer-like headers refused on management", func(t *testing.T) {
		for _, p := range []struct{ m, path string }{
			{http.MethodGet, "/api/v1/admin/security/passkeys"},
			{http.MethodPost, "/api/v1/admin/security/passkeys/register/begin"},
			{http.MethodPost, "/api/v1/admin/security/passkeys/register/finish"},
			{http.MethodPatch, "/api/v1/admin/security/passkeys/" + reg.id},
			{http.MethodDelete, "/api/v1/admin/security/passkeys/" + reg.id},
		} {
			if s, _ := request(t, app, p.m, p.path, "oauth-or-anything", `{}`); s != http.StatusForbidden {
				t.Fatalf("%s %s bearer = %d, want 403", p.m, p.path, s)
			}
		}
	})
	t.Run("names", func(t *testing.T) {
		path := "/api/v1/admin/security/passkeys/" + reg.id
		for in, want := range map[string]int{
			`"bell\u0007"`:                      422,
			"\"zero\u200bwidth\"":               422,
			`"` + strings.Repeat("é", 64) + `"`: 200,
			`"` + strings.Repeat("é", 65) + `"`: 422,
			`"   "`:                             200,
		} {
			resp := cookieRequest(t, app, http.MethodPatch, path, cookieA, true, `{"name":`+in+`}`)
			if resp.StatusCode != want {
				t.Fatalf("rename %s = %d, want %d", in, resp.StatusCode, want)
			}
		}
	})
}

func TestPasswordResetRemovesPasskeys(t *testing.T) {
	app, pool := passkeyApp(t)
	personWithPassword(t, pool, "a@example.test")
	cookieA, _ := reviewUser(t, app, "a@example.test")
	reg := registerPasskeyForTest(t, app, cookieA, "A key")

	token, _, err := auth.NewStore(pool).CreateResetToken(t.Context(), "a@example.test")
	if err != nil {
		t.Fatalf("reset token: %v", err)
	}
	body := `{"token":"` + token + `","password":"a brand new password"}`
	if r := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/password-reset", "", true, body); r.StatusCode != http.StatusNoContent {
		t.Fatalf("reset = %d, want 204", r.StatusCode)
	}
	if s := finishLogin(t, app, createTestAssertion(t, reg.credential, passkeyLoginChallenge(t, app), reg.handle)); s != http.StatusUnauthorized {
		t.Fatalf("passkey sign-in after reset = %d, want 401", s)
	}
}
