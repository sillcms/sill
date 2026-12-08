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

func TestRevisionRoutesAndOwnership(t *testing.T) {
	app, pool := testApp(t)
	ctx := context.Background()
	authStore := auth.NewStore(pool)
	owner, err := authStore.CreateUser(ctx, uuid.NewString()+"@example.test", "Owner", auth.RoleContributor)
	if err != nil {
		t.Fatal(err)
	}
	other, err := authStore.CreateUser(ctx, uuid.NewString()+"@example.test", "Other", auth.RoleContributor)
	if err != nil {
		t.Fatal(err)
	}
	ownerToken, _, err := authStore.CreateToken(ctx, owner.ID, "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	otherToken, _, err := authStore.CreateToken(ctx, other.ID, "test", nil)
	if err != nil {
		t.Fatal(err)
	}

	store := content.NewStore(pool, &testdb.Notifier{})
	in := content.Input{Type: "page", Slug: "revision-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12], Lang: "en", Title: "Before"}
	entry, err := store.Create(ctx, in, &owner)
	if err != nil {
		t.Fatal(err)
	}
	in.Title = "After"
	if _, err := store.Update(ctx, entry.ID, in, &owner); err != nil {
		t.Fatal(err)
	}
	revisions, err := store.ListRevisions(ctx, entry.ID)
	if err != nil || len(revisions) != 1 {
		t.Fatalf("revisions = %v, err = %v", revisions, err)
	}

	base := "/api/v1/admin/entries/" + entry.ID.String() + "/revisions"
	status, raw := apiRequest(t, app, http.MethodGet, base, ownerToken, nil)
	if status != fiber.StatusOK || strings.Contains(string(raw), `"body"`) {
		t.Fatalf("list status/body = %d %s", status, raw)
	}
	status, raw = apiRequest(t, app, http.MethodGet, base+"/not-a-uuid", ownerToken, nil)
	if status != fiber.StatusBadRequest {
		t.Fatalf("invalid revision status/body = %d %s", status, raw)
	}
	status, raw = apiRequest(t, app, http.MethodGet, base, otherToken, nil)
	if status != fiber.StatusForbidden {
		t.Fatalf("other contributor status/body = %d %s", status, raw)
	}
	status, raw = apiRequest(t, app, http.MethodGet, base+"/"+revisions[0].ID.String(), ownerToken, nil)
	if status != fiber.StatusOK || !strings.Contains(string(raw), `"title":"Before"`) {
		t.Fatalf("get status/body = %d %s", status, raw)
	}
	status, raw = apiRequest(t, app, http.MethodPost, base+"/"+revisions[0].ID.String()+"/restore", ownerToken, nil)
	if status != fiber.StatusOK || !strings.Contains(string(raw), `"title":"Before"`) {
		t.Fatalf("restore status/body = %d %s", status, raw)
	}
}
