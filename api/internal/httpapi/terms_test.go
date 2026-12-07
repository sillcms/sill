package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/terms"
)

func termSlug(prefix string) string {
	return prefix + "-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
}

func TestTermAPI(t *testing.T) {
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
	public := "public-token-123456"
	slug := termSlug("api-category")
	createBody := map[string]any{
		"taxonomy": "category", "lang": "en", "slug": slug,
		"name": "API category", "description": "Created through the API",
	}

	status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/terms", authorToken, createBody)
	if status != fiber.StatusForbidden {
		t.Fatalf("author create term status = %d body %s, want 403", status, raw)
	}
	invalid := map[string]any{"taxonomy": "category", "lang": "en", "slug": "Bad_Slug", "name": "Bad"}
	status, raw = apiRequest(t, app, http.MethodPost, "/api/v1/admin/terms", editorToken, invalid)
	if status != fiber.StatusUnprocessableEntity {
		t.Fatalf("invalid term status = %d body %s, want 422", status, raw)
	}

	status, raw = apiRequest(t, app, http.MethodPost, "/api/v1/admin/terms", editorToken, createBody)
	if status != fiber.StatusCreated {
		t.Fatalf("create term status = %d body %s, want 201", status, raw)
	}
	term := decodeData[terms.Term](t, raw)
	if term.Slug != slug || term.Taxonomy != "category" {
		t.Fatalf("created term = %+v", term)
	}

	updateBody := createBody
	updateBody["name"] = "Renamed API category"
	status, raw = apiRequest(t, app, http.MethodPut, "/api/v1/admin/terms/"+term.ID.String(), editorToken, updateBody)
	if status != fiber.StatusOK {
		t.Fatalf("update term status = %d body %s, want 200", status, raw)
	}
	term = decodeData[terms.Term](t, raw)
	if term.Name != "Renamed API category" {
		t.Fatalf("updated term name = %q", term.Name)
	}

	entryBody := map[string]any{"type": "post", "slug": termSlug("api-entry"), "lang": "en", "title": "Term API entry"}
	status, raw = apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries", editorToken, entryBody)
	if status != fiber.StatusCreated {
		t.Fatalf("create entry status = %d body %s, want 201", status, raw)
	}
	entry := decodeData[content.Entry](t, raw)

	status, raw = apiRequest(t, app, http.MethodPut, "/api/v1/admin/entries/"+entry.ID.String()+"/terms", editorToken,
		map[string]any{"term_ids": []string{term.ID.String()}})
	if status != fiber.StatusOK {
		t.Fatalf("assign terms status = %d body %s, want 200", status, raw)
	}
	assigned := decodeData[[]terms.Term](t, raw)
	if len(assigned) != 1 || assigned[0].ID != term.ID {
		t.Fatalf("assigned terms = %+v, want %s", assigned, term.ID)
	}

	status, raw = apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries/"+entry.ID.String()+"/status", editorToken,
		map[string]any{"status": "published"})
	if status != fiber.StatusOK {
		t.Fatalf("publish entry status = %d body %s, want 200", status, raw)
	}

	status, raw = apiRequest(t, app, http.MethodGet, "/api/v1/public/terms?taxonomy=category&lang=en", public, nil)
	if status != fiber.StatusOK {
		t.Fatalf("public terms status = %d body %s, want 200", status, raw)
	}
	list := decodeData[[]terms.CountedTerm](t, raw)
	var counted *terms.CountedTerm
	for i := range list {
		if list[i].ID == term.ID {
			counted = &list[i]
		}
	}
	if counted == nil {
		t.Fatal("created term missing from public list")
	}
	if counted.Count != 1 {
		t.Fatalf("public term count = %d, want 1", counted.Count)
	}

	termPath := "/api/v1/public/terms/category/en/" + term.Slug
	status, raw = apiRequest(t, app, http.MethodGet, termPath, public, nil)
	if status != fiber.StatusOK {
		t.Fatalf("public term detail status = %d body %s, want 200", status, raw)
	}
	detail := decodeData[terms.Term](t, raw)
	if detail.ID != term.ID {
		t.Fatalf("public detail id = %s, want %s", detail.ID, term.ID)
	}

	status, raw = apiRequest(t, app, http.MethodGet, termPath+"/entries", public, nil)
	if status != fiber.StatusOK {
		t.Fatalf("public term entries status = %d body %s, want 200", status, raw)
	}
	entries := decodeData[[]content.Entry](t, raw)
	if len(entries) != 1 || entries[0].ID != entry.ID {
		t.Fatalf("public term entries = %+v, want entry %s", entries, entry.ID)
	}

	status, raw = apiRequest(t, app, http.MethodGet, "/api/v1/public/entries/post/en/"+entry.Slug, public, nil)
	if status != fiber.StatusOK {
		t.Fatalf("public entry status = %d body %s, want 200", status, raw)
	}
	var payload struct {
		Data  content.Entry   `json:"data"`
		Terms []terms.Summary `json:"terms"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("decode public entry: %v", err)
	}
	if len(payload.Terms) != 1 || payload.Terms[0].ID != term.ID || payload.Terms[0].Slug != term.Slug || payload.Terms[0].Name != term.Name {
		t.Fatalf("public entry terms = %+v, want term %s", payload.Terms, term.ID)
	}

	if _, err := pool.Exec(ctx, `INSERT INTO languages (code, url_prefix) VALUES ('de', 'de') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatalf("ensure de language: %v", err)
	}
	germanBody := map[string]any{"taxonomy": "tag", "lang": "de", "slug": termSlug("german"), "name": "German"}
	status, raw = apiRequest(t, app, http.MethodPost, "/api/v1/admin/terms", editorToken, germanBody)
	if status != fiber.StatusCreated {
		t.Fatalf("create german term status = %d body %s, want 201", status, raw)
	}
	german := decodeData[terms.Term](t, raw)
	status, raw = apiRequest(t, app, http.MethodPut, "/api/v1/admin/entries/"+entry.ID.String()+"/terms", editorToken,
		map[string]any{"term_ids": []string{german.ID.String()}})
	if status != fiber.StatusUnprocessableEntity {
		t.Fatalf("language mismatch status = %d body %s, want 422", status, raw)
	}

	status, raw = apiRequest(t, app, http.MethodPut, "/api/v1/admin/entries/"+entry.ID.String()+"/terms", editorToken,
		map[string]any{"term_ids": []string{uuid.NewString()}})
	if status != fiber.StatusUnprocessableEntity {
		t.Fatalf("unknown term status = %d body %s, want 422", status, raw)
	}

	status, raw = apiRequest(t, app, http.MethodDelete, "/api/v1/admin/terms/"+term.ID.String(), editorToken, nil)
	if status != fiber.StatusNoContent {
		t.Fatalf("delete term status = %d body %s, want 204", status, raw)
	}
	status, raw = apiRequest(t, app, http.MethodGet, "/api/v1/admin/entries/"+entry.ID.String()+"/terms", editorToken, nil)
	if status != fiber.StatusOK {
		t.Fatalf("entry terms after delete status = %d body %s, want 200", status, raw)
	}
	assigned = decodeData[[]terms.Term](t, raw)
	if len(assigned) != 0 {
		t.Fatalf("entry terms after delete = %+v, want none", assigned)
	}
}

func TestEntryTermsUseEntryEditPermission(t *testing.T) {
	app, pool := testApp(t)
	ctx := context.Background()
	authStore := auth.NewStore(pool)
	owner, err := authStore.CreateUser(ctx, uuid.NewString()+"@example.test", "Owner", auth.RoleAuthor)
	if err != nil {
		t.Fatalf("create owner: %v", err)
	}
	other, err := authStore.CreateUser(ctx, uuid.NewString()+"@example.test", "Other", auth.RoleAuthor)
	if err != nil {
		t.Fatalf("create other author: %v", err)
	}
	otherToken, _, err := authStore.CreateToken(ctx, other.ID, "test", nil)
	if err != nil {
		t.Fatalf("create other token: %v", err)
	}
	entry, err := content.NewStore(pool, testNotifier{}).Create(ctx, content.Input{
		Type: "post", Slug: termSlug("permission-entry"), Lang: "en", Title: "Permission entry",
	}, &owner)
	if err != nil {
		t.Fatalf("create entry: %v", err)
	}

	status, raw := apiRequest(t, app, http.MethodPut, "/api/v1/admin/entries/"+entry.ID.String()+"/terms", otherToken,
		map[string]any{"term_ids": []string{}})
	if status != fiber.StatusForbidden {
		t.Fatalf("other author replace terms status = %d body %s, want 403", status, raw)
	}
	status, raw = apiRequest(t, app, http.MethodGet, "/api/v1/admin/entries/"+entry.ID.String()+"/terms", otherToken, nil)
	if status != fiber.StatusForbidden {
		t.Fatalf("other author read terms status = %d body %s, want 403", status, raw)
	}
}
