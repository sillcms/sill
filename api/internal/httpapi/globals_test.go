package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/globals"
	"gocms/api/internal/testdb"
)

func TestGlobalsAPI(t *testing.T) {
	app, pool := testApp(t)
	ctx := t.Context()
	authStore := auth.NewStore(pool)
	token := func(role string, scopes ...string) string {
		t.Helper()
		plaintext, _, err := authStore.IssueToken(ctx, testdb.User(t, pool, role), auth.Credential{}, auth.NewToken{Name: "globals", Scopes: scopes})
		if err != nil {
			t.Fatalf("create %s token: %v", role, err)
		}
		return plaintext
	}
	admin := token("administrator")
	editor := token("editor")
	author := token("author")
	mediaOnly := token("administrator", string(auth.CapMediaUpload))

	key := "phone_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:8]
	body := map[string]any{"key": key, "label": "Phone", "type": "text", "values": map[string]any{"en": "555 0100"}}
	if status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/globals", editor, body); status != fiber.StatusForbidden {
		t.Fatalf("editor create status = %d body %s, want 403", status, raw)
	}
	status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/globals", admin, body)
	if status != fiber.StatusCreated {
		t.Fatalf("admin create status = %d body %s, want 201", status, raw)
	}
	created := decodeData[globals.Global](t, raw)
	path := "/api/v1/admin/globals/" + created.ID.String()
	if status, raw = apiRequest(t, app, http.MethodPost, "/api/v1/admin/globals", admin, body); status != fiber.StatusConflict {
		t.Fatalf("duplicate key status = %d body %s, want 409", status, raw)
	}

	// Editors and authors read the list to pick a value in a block.
	for name, tok := range map[string]string{"editor": editor, "author": author, "admin": admin} {
		status, raw := apiRequest(t, app, http.MethodGet, "/api/v1/admin/globals", tok, nil)
		if status != fiber.StatusOK {
			t.Fatalf("%s list status = %d body %s, want 200", name, status, raw)
		}
		found := false
		for _, g := range decodeData[[]globals.Global](t, raw) {
			found = found || (g.Key == key && string(g.Values["en"]) == `"555 0100"`)
		}
		if !found {
			t.Fatalf("%s list misses %s: %s", name, key, raw)
		}
	}
	if status, raw = apiRequest(t, app, http.MethodGet, "/api/v1/admin/globals", mediaOnly, nil); status != fiber.StatusForbidden {
		t.Fatalf("token without the capability status = %d body %s, want 403", status, raw)
	}

	update := map[string]any{"label": "Phone", "type": "text", "values": map[string]any{"en": "555 0199"}}
	for _, tok := range []string{editor, author, mediaOnly} {
		if status, raw = apiRequest(t, app, http.MethodPut, path, tok, update); status != fiber.StatusForbidden {
			t.Fatalf("update without settings:manage status = %d body %s, want 403", status, raw)
		}
		if status, raw = apiRequest(t, app, http.MethodDelete, path, tok, nil); status != fiber.StatusForbidden {
			t.Fatalf("delete without settings:manage status = %d body %s, want 403", status, raw)
		}
		if status, raw = apiRequest(t, app, http.MethodGet, path+"/usage", tok, nil); status != fiber.StatusForbidden {
			t.Fatalf("usage without settings:manage status = %d body %s, want 403", status, raw)
		}
	}
	if status, raw = apiRequest(t, app, http.MethodPut, path, admin, update); status != fiber.StatusOK {
		t.Fatalf("admin update status = %d body %s, want 200", status, raw)
	}
	if status, raw = apiRequest(t, app, http.MethodGet, "/api/public/v1/globals/en", "", nil); status != fiber.StatusOK {
		t.Fatalf("public status = %d body %s", status, raw)
	}
	if got := decodeData[map[string]json.RawMessage](t, raw)[key]; string(got) != `"555 0199"` {
		t.Fatalf("public value = %s, want the updated phone", got)
	}
	if status, _ = apiRequest(t, app, http.MethodGet, "/api/public/v1/globals/zz", "", nil); status != fiber.StatusNotFound {
		t.Fatalf("unknown language status = %d, want 404", status)
	}

	entryID := uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO entries (id, type, slug, lang, translation_group, status, title, body)
		VALUES ($1, 'page', $2, 'en', $3, 'published', 'Contact', $4)`, entryID, "contact-"+key[6:], uuid.New(),
		`[{"_type":"block","markDefs":[{"_type":"global","_key":"g","key":"`+key+`"}],"children":[{"_type":"span","text":"phone","marks":["g"]}]}]`); err != nil {
		t.Fatalf("insert entry: %v", err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM entries WHERE id = $1`, entryID) })
	status, raw = apiRequest(t, app, http.MethodGet, path+"/usage", admin, nil)
	if uses := decodeData[[]globals.Use](t, raw); status != fiber.StatusOK || len(uses) != 1 || uses[0].ID != entryID {
		t.Fatalf("usage status = %d body %s, want the contact page", status, raw)
	}

	if status, raw = apiRequest(t, app, http.MethodDelete, path, admin, nil); status != fiber.StatusNoContent {
		t.Fatalf("delete status = %d body %s, want 204", status, raw)
	}
	if status, _ = apiRequest(t, app, http.MethodGet, path, admin, nil); status != fiber.StatusNotFound {
		t.Fatalf("get after delete status = %d, want 404", status)
	}
}
