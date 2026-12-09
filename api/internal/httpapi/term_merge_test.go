package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/terms"
)

func TestTermSlugChangeAndMergeReportRedirects(t *testing.T) {
	app, pool := testApp(t)
	ctx := context.Background()
	authStore := auth.NewStore(pool)
	editor, err := authStore.CreateUser(ctx, uuid.NewString()+"@example.test", "Editor", auth.RoleEditor)
	if err != nil {
		t.Fatalf("create editor: %v", err)
	}
	editorToken, _, err := authStore.CreateToken(ctx, editor.ID, "test", nil)
	if err != nil {
		t.Fatalf("create editor token: %v", err)
	}
	author, err := authStore.CreateUser(ctx, uuid.NewString()+"@example.test", "Author", auth.RoleAuthor)
	if err != nil {
		t.Fatalf("create author: %v", err)
	}
	authorToken, _, err := authStore.CreateToken(ctx, author.ID, "test", nil)
	if err != nil {
		t.Fatalf("create author token: %v", err)
	}
	create := func(slug string) terms.Term {
		t.Helper()
		status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/terms", editorToken,
			map[string]any{"taxonomy": "tag", "lang": "en", "slug": slug, "name": slug})
		if status != fiber.StatusCreated {
			t.Fatalf("create term status = %d body %s", status, raw)
		}
		return decodeData[terms.Term](t, raw)
	}
	merged, kept := create(termSlug("merged")), create(termSlug("kept"))

	renamed := termSlug("renamed")
	status, raw := apiRequest(t, app, http.MethodPut, "/api/v1/admin/terms/"+merged.ID.String(), editorToken,
		map[string]any{"taxonomy": "tag", "lang": "en", "slug": renamed, "name": "Renamed"})
	if status != fiber.StatusOK {
		t.Fatalf("rename status = %d body %s", status, raw)
	}
	var update struct {
		Data     terms.Term      `json:"data"`
		Redirect *terms.Redirect `json:"redirect"`
	}
	if err := json.Unmarshal(raw, &update); err != nil {
		t.Fatalf("decode rename: %v", err)
	}
	if update.Data.Slug != renamed || update.Redirect == nil ||
		update.Redirect.SourcePath != "/tag/"+merged.Slug+"/" || update.Redirect.Target != "/tag/"+renamed+"/" {
		t.Fatalf("rename response = %s", raw)
	}

	path := "/api/v1/admin/terms/" + merged.ID.String() + "/merge"
	if status, raw := apiRequest(t, app, http.MethodPost, path, authorToken, map[string]any{"into_id": kept.ID}); status != fiber.StatusForbidden {
		t.Fatalf("author merge status = %d body %s, want 403", status, raw)
	}
	if status, raw := apiRequest(t, app, http.MethodPost, path, editorToken, map[string]any{}); status != fiber.StatusUnprocessableEntity {
		t.Fatalf("merge without into_id status = %d body %s, want 422", status, raw)
	}
	status, raw = apiRequest(t, app, http.MethodPost, path, editorToken, map[string]any{"into_id": kept.ID})
	if status != fiber.StatusOK {
		t.Fatalf("merge status = %d body %s", status, raw)
	}
	result := decodeData[terms.MergeResult](t, raw)
	if result.Term.ID != kept.ID || result.EntriesMoved != 0 || result.Redirect == nil ||
		result.Redirect.SourcePath != "/tag/"+renamed+"/" || result.Redirect.Target != "/tag/"+kept.Slug+"/" {
		t.Fatalf("merge response = %s", raw)
	}
	if status, raw := apiRequest(t, app, http.MethodPost, path, editorToken, map[string]any{"into_id": kept.ID}); status != fiber.StatusNotFound {
		t.Fatalf("second merge status = %d body %s, want 404", status, raw)
	}
}
