package httpapi

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/auth"
)

func TestSettingsAPI(t *testing.T) {
	app, pool := testApp(t)
	ctx := context.Background()
	authStore := auth.NewStore(pool)
	token := func(role auth.Role) string {
		t.Helper()
		u, err := authStore.CreateUser(ctx, uuid.NewString()+"@example.test", "Settings", role)
		if err != nil {
			t.Fatalf("create %s: %v", role, err)
		}
		tok, _, err := authStore.CreateToken(ctx, u.ID, "test", nil)
		if err != nil {
			t.Fatalf("create token: %v", err)
		}
		return tok
	}
	admin := token(auth.RoleAdministrator)
	editor := token(auth.RoleEditor)
	name := "Site " + uuid.NewString()[:8]
	body := map[string]any{"languages": map[string]any{"en": map[string]any{"site_name": name}}}

	if status, raw := apiRequest(t, app, http.MethodPut, "/api/v1/admin/settings", editor, body); status != fiber.StatusForbidden {
		t.Fatalf("editor put = %d %s, want 403", status, raw)
	}
	if status, raw := apiRequest(t, app, http.MethodGet, "/api/v1/admin/settings", editor, nil); status != fiber.StatusForbidden {
		t.Fatalf("editor get = %d %s, want 403", status, raw)
	}

	unknown := map[string]any{"languages": map[string]any{"en": map[string]any{"site_name": name}}, "footer_html": "<script>"}
	status, raw := apiRequest(t, app, http.MethodPut, "/api/v1/admin/settings", admin, unknown)
	if status != fiber.StatusUnprocessableEntity || !strings.Contains(string(raw), "footer_html") {
		t.Fatalf("unknown key put = %d %s, want 422 naming the key", status, raw)
	}
	bad := map[string]any{"bing_site_verification": "not-a-token"}
	if status, raw := apiRequest(t, app, http.MethodPut, "/api/v1/admin/settings", admin, bad); status != fiber.StatusUnprocessableEntity {
		t.Fatalf("bad value put = %d %s, want 422", status, raw)
	}

	if status, raw := apiRequest(t, app, http.MethodPut, "/api/v1/admin/settings", admin, body); status != fiber.StatusOK {
		t.Fatalf("admin put = %d %s, want 200", status, raw)
	}
	status, raw = apiRequest(t, app, http.MethodGet, "/api/v1/admin/settings", admin, nil)
	if status != fiber.StatusOK || !strings.Contains(string(raw), name) {
		t.Fatalf("admin get = %d %s, want the saved name", status, raw)
	}
	status, raw = apiRequest(t, app, http.MethodGet, "/api/v1/public/settings", "public-token-123456", nil)
	if status != fiber.StatusOK || !strings.Contains(string(raw), name) {
		t.Fatalf("public get = %d %s, want the saved name", status, raw)
	}
	if status, _ := apiRequest(t, app, http.MethodGet, "/api/v1/public/settings", "", nil); status != fiber.StatusUnauthorized {
		t.Fatalf("public get without token = %d, want 401", status)
	}
}
