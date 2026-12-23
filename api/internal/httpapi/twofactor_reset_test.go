package httpapi_test

import (
	"bytes"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/testdb"
)

func captureResetLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return &buf
}

func TestAdministratorResetsUnreadableTwoFactor(t *testing.T) {
	var store *auth.Store
	app, pool := newApp(t, func(d *httpapi.Deps) {
		store = d.Auth
		d.TwoFactorEnabled = true
		if err := d.Auth.ConfigureTwoFactor("test-only two-factor key", "Test CMS"); err != nil {
			t.Fatal(err)
		}
	})
	logs := captureResetLog(t)
	target := testdb.User(t, pool, "editor")
	if _, err := store.StartTwoFactorEnrollment(t.Context(), target); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE user_totp SET enabled = true WHERE user_id = $1`, target); err != nil {
		t.Fatal(err)
	}
	editorToken, _, err := store.CreateToken(t.Context(), testdb.User(t, pool, "editor"), "editor", nil)
	if err != nil {
		t.Fatal(err)
	}
	scopedToken, _, err := store.IssueToken(t.Context(), testdb.User(t, pool, "administrator"), auth.Credential{},
		auth.NewToken{Name: "scoped", Scopes: []string{string(auth.CapUsersManage)}})
	if err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/admin/users/" + target.String() + "/two-factor"
	reset := func(step, token string, want int) {
		t.Helper()
		if status, body := request(t, app, http.MethodDelete, path, token, ""); status != want {
			t.Fatalf("%s: DELETE two-factor = %d %s, want %d", step, status, body, want)
		}
	}
	reset("working setup", adminToken, fiber.StatusConflict)
	if _, err := pool.Exec(t.Context(), `UPDATE user_totp SET secret_ciphertext = 'sealed-under-a-lost-key' WHERE user_id = $1`, target); err != nil {
		t.Fatal(err)
	}
	reset("editor", editorToken, fiber.StatusForbidden)
	reset("scoped token", scopedToken, fiber.StatusForbidden)
	reset("unreadable setup", adminToken, fiber.StatusNoContent)
	reset("no setup left", adminToken, fiber.StatusNotFound)

	actor, _, err := store.ResolveToken(t.Context(), adminToken)
	if err != nil {
		t.Fatal(err)
	}
	var line string
	for _, candidate := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
		if strings.Contains(candidate, `"event":"auth.two_factor_reset"`) {
			line = candidate
		}
	}
	if line == "" {
		t.Fatalf("no reset log line in %s", logs.String())
	}
	if !strings.Contains(line, `"administrator_id":"`+actor.ID.String()+`"`) || !strings.Contains(line, `"target_id":"`+target.String()+`"`) {
		t.Fatalf("reset log line misses a user id: %s", line)
	}
	if strings.Contains(line, "@example.test") {
		t.Fatalf("reset log line carries an email address: %s", line)
	}
}

func TestAdministratorResettingOwnUnreadableTwoFactorProvesPassword(t *testing.T) {
	var store *auth.Store
	app, pool := newApp(t, func(d *httpapi.Deps) {
		store = d.Auth
		d.TwoFactorEnabled = true
		if err := d.Auth.ConfigureTwoFactor("test-only two-factor key", "Test CMS"); err != nil {
			t.Fatal(err)
		}
	})
	administrator, _, cookie := passwordUser(t, app, pool, auth.RoleAdministrator)
	if _, err := store.StartTwoFactorEnrollment(t.Context(), administrator); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE user_totp SET enabled = true, secret_ciphertext = 'sealed-under-a-lost-key' WHERE user_id = $1`, administrator); err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/admin/users/" + administrator.String() + "/two-factor"

	token, _, err := store.CreateToken(t.Context(), administrator, "automation", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, password := range []string{"wrong password", sessionPassword} {
		if status, body := request(t, app, http.MethodDelete, path, token, `{"password":"`+password+`"}`); status != fiber.StatusForbidden {
			t.Fatalf("self-reset with an API token = %d %s, want 403 for any password", status, body)
		}
	}

	status, body := cookieCall(t, app, http.MethodDelete, path, cookie, "")
	if status != fiber.StatusUnprocessableEntity {
		t.Fatalf("self-reset without password = %d %s, want 422", status, body)
	}
	status, body = cookieCall(t, app, http.MethodDelete, path, cookie, `{"password":"wrong password"}`)
	if status != fiber.StatusUnauthorized || !strings.Contains(string(body), "invalid password") {
		t.Fatalf("self-reset with a wrong password = %d %s, want 401 invalid password", status, body)
	}
	var failures int
	if err := pool.QueryRow(t.Context(),
		`SELECT count(*) FROM login_history WHERE user_id = $1 AND method = 'reauth_password' AND success = false`, administrator).Scan(&failures); err != nil {
		t.Fatal(err)
	}
	if failures != 1 {
		t.Fatalf("reauthentication failures = %d, want 1", failures)
	}
	status, body = cookieCall(t, app, http.MethodDelete, path, cookie, `{"password":"`+sessionPassword+`"}`)
	if status != fiber.StatusNoContent {
		t.Fatalf("self-reset with the password = %d %s, want 204", status, body)
	}
	var left int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM user_totp WHERE user_id = $1`, administrator).Scan(&left); err != nil {
		t.Fatal(err)
	}
	if left != 0 {
		t.Fatalf("two-step rows left = %d, want 0", left)
	}
}
