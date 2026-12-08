package httpapi_test

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/httpapi"
)

func passkeyApp(t *testing.T) (*fiber.App, *pgxpool.Pool) {
	t.Helper()
	return newApp(t, func(d *httpapi.Deps) {
		if err := d.Auth.ConfigurePasskeys("localhost", []string{testPasskeyOrigin}); err != nil {
			t.Fatalf("configure passkeys: %v", err)
		}
		d.PasskeysEnabled = true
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

func TestPasskeyRoutesAbsentWhenDisabled(t *testing.T) {
	app, _ := newApp(t)
	resp := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/security/passkeys/register/begin", "", true, `{}`)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("disabled begin status = %d, want 404", resp.StatusCode)
	}
}
