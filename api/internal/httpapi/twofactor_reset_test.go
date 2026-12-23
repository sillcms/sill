package httpapi_test

import (
	"net/http"
	"testing"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/testdb"
)

func TestAdministratorResetsUnreadableTwoFactor(t *testing.T) {
	var store *auth.Store
	app, pool := newApp(t, func(d *httpapi.Deps) {
		store = d.Auth
		d.TwoFactorEnabled = true
		if err := d.Auth.ConfigureTwoFactor("test-only two-factor key", "Test CMS"); err != nil {
			t.Fatal(err)
		}
	})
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
}
