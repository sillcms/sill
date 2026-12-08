package httpapi

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/testdb"
)

func TestCreateTranslationGroupForbiddenThroughAPI(t *testing.T) {
	app, pool := testApp(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `INSERT INTO languages (code, url_prefix) VALUES ('de', 'de') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatalf("ensure de language: %v", err)
	}
	authStore := auth.NewStore(pool)
	owner, err := authStore.CreateUser(ctx, uuid.NewString()+"@example.test", "Owner", auth.RoleAuthor)
	if err != nil {
		t.Fatal(err)
	}
	other, err := authStore.CreateUser(ctx, uuid.NewString()+"@example.test", "Other", auth.RoleAuthor)
	if err != nil {
		t.Fatal(err)
	}
	otherToken, _, err := authStore.CreateToken(ctx, other.ID, "test", nil)
	if err != nil {
		t.Fatal(err)
	}

	source, err := content.NewStore(pool, &testdb.Notifier{}).Create(ctx, content.Input{
		Type: "page", Slug: "api-group-source-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12], Lang: "en", Title: "Source",
	}, &owner)
	if err != nil {
		t.Fatalf("create source: %v", err)
	}
	body := map[string]any{
		"type":              "page",
		"slug":              "api-group-target-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12],
		"lang":              "de",
		"title":             "Target",
		"translation_group": source.TranslationGroup.String(),
	}
	status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries", otherToken, body)
	if status != fiber.StatusForbidden {
		t.Fatalf("other author status = %d body %s, want 403", status, raw)
	}

	body["translation_group"] = uuid.NewString()
	body["slug"] = "api-group-missing-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	status, raw = apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries", otherToken, body)
	if status != fiber.StatusUnprocessableEntity {
		t.Fatalf("missing group status = %d body %s, want 422", status, raw)
	}
}
