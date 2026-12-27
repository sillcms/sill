package httpapi_test

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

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
	administrator, _, cookie := passwordUser(t, app, pool, auth.RoleAdministrator)
	path := "/api/v1/admin/users/" + target.String() + "/two-factor"
	proof := `{"password":"` + sessionPassword + `"}`
	reset := func(step, token string, want int) {
		t.Helper()
		if status, body := request(t, app, http.MethodDelete, path, token, proof); status != want {
			t.Fatalf("%s: DELETE two-factor = %d %s, want %d", step, status, body, want)
		}
	}
	if _, err := pool.Exec(t.Context(), `UPDATE user_totp SET secret_ciphertext = 'sealed-under-a-lost-key' WHERE user_id = $1`, target); err != nil {
		t.Fatal(err)
	}
	reset("editor", editorToken, fiber.StatusForbidden)
	reset("scoped token", scopedToken, fiber.StatusForbidden)
	reset("administrator's token", adminToken, fiber.StatusForbidden)
	for _, want := range []int{fiber.StatusNoContent, fiber.StatusNotFound} {
		if status, body := cookieCall(t, app, http.MethodDelete, path, cookie, proof); status != want {
			t.Fatalf("administrator's session: DELETE two-factor = %d %s, want %d", status, body, want)
		}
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
	if !strings.Contains(line, `"administrator_id":"`+administrator.String()+`"`) || !strings.Contains(line, `"target_id":"`+target.String()+`"`) {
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

func TestTwoFactorEnrollmentVerificationHonorsRecordedFailureLimit(t *testing.T) {
	var store *auth.Store
	app, pool := newApp(t, func(d *httpapi.Deps) {
		store = d.Auth
		d.TwoFactorEnabled = true
		if err := d.Auth.ConfigureTwoFactor("test-only two-factor key", "Test CMS"); err != nil {
			t.Fatal(err)
		}
	})
	administrator, _, cookie := passwordUser(t, app, pool, auth.RoleAdministrator)
	for range 10 {
		ok, err := store.VerifyPassword(t.Context(), administrator, "wrong password", auth.LoginMetadata{})
		if err != nil || ok {
			t.Fatalf("VerifyPassword = %v, %v, want a recorded failure", ok, err)
		}
	}
	enrollment, err := store.StartTwoFactorEnrollment(t.Context(), administrator)
	if err != nil {
		t.Fatal(err)
	}
	code := testTOTPCode(t, enrollmentSecretFromURI(t, enrollment.URI))
	status, body := cookieCall(t, app, http.MethodPost, "/api/v1/admin/security/two-factor/verify", cookie, `{"code":"`+code+`"}`)
	if status != fiber.StatusTooManyRequests {
		t.Fatalf("enrollment verification after 10 recorded failures = %d %s, want 429", status, body)
	}
}

// Every route that checks the current password counts against one limit, so
// guesses sent at once over several routes get no more tries than one route.
func TestPasswordChecksShareOneLimit(t *testing.T) {
	app, pool := newApp(t, func(d *httpapi.Deps) {
		d.TwoFactorEnabled = true
		d.PasskeysEnabled = true
		if err := d.Auth.ConfigureTwoFactor("test-only two-factor key", "Test CMS"); err != nil {
			t.Fatal(err)
		}
	})
	administrator, _, cookie := passwordUser(t, app, pool, auth.RoleAdministrator)
	const wrong = "wrong password"
	routes := []struct{ method, path, body string }{
		{http.MethodPut, "/api/v1/admin/session/password", `{"current_password":"` + wrong + `","new_password":"another long passphrase"}`},
		{http.MethodDelete, "/api/v1/admin/session/account", `{"current_password":"` + wrong + `"}`},
		{http.MethodPost, "/api/v1/admin/security/two-factor", `{"password":"` + wrong + `"}`},
		{http.MethodPost, "/api/v1/admin/security/passkeys/register/begin", `{"password":"` + wrong + `"}`},
		{http.MethodDelete, "/api/v1/admin/users/" + administrator.String() + "/two-factor", `{"password":"` + wrong + `"}`},
	}
	const guesses = 40
	statuses := make([]int, guesses)
	errs := make([]error, guesses)
	begin := make(chan struct{})
	var wg sync.WaitGroup
	for i := range guesses {
		r := routes[i%len(routes)]
		req := httptest.NewRequest(r.method, r.path, strings.NewReader(r.body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(auth.CSRFHeader, "1")
		req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: cookie})
		wg.Go(func() {
			<-begin
			resp, err := app.Test(req, fiber.TestConfig{Timeout: 30 * time.Second})
			if err != nil {
				errs[i] = err
				return
			}
			statuses[i] = resp.StatusCode
			_ = resp.Body.Close()
		})
	}
	close(begin)
	wg.Wait()
	refused := 0
	for i, status := range statuses {
		if errs[i] != nil {
			t.Fatal(errs[i])
		}
		switch status {
		case fiber.StatusUnauthorized:
		case fiber.StatusTooManyRequests:
			refused++
		default:
			t.Fatalf("guess %d on %s = %d, want 401 or 429", i, routes[i%len(routes)].path, status)
		}
	}
	var checked int
	if err := pool.QueryRow(t.Context(),
		`SELECT count(*) FROM login_history WHERE user_id = $1 AND method = 'reauth_password'`, administrator).Scan(&checked); err != nil {
		t.Fatal(err)
	}
	if checked != 10 || checked+refused != guesses {
		t.Fatalf("checked %d and refused %d of %d parallel guesses, want exactly 10 checked", checked, refused, guesses)
	}
}
