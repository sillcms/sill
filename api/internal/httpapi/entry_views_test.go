package httpapi_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/testdb"
)

const viewsPath = "/api/v1/admin/entry-views"

type viewJSON struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Shared  bool   `json:"shared"`
	CanEdit bool   `json:"can_edit"`
}

type viewList struct {
	Data struct {
		Views         []viewJSON `json:"views"`
		DefaultViewID *string    `json:"default_view_id"`
	} `json:"data"`
}

func viewsFor(t *testing.T, app *fiber.App, token string) viewList {
	t.Helper()
	status, body := request(t, app, http.MethodGet, viewsPath, token, "")
	if status != http.StatusOK {
		t.Fatalf("list views = %d: %s", status, body)
	}
	var l viewList
	if err := json.Unmarshal(body, &l); err != nil {
		t.Fatal(err)
	}
	return l
}

func createView(t *testing.T, app *fiber.App, token, body string) viewJSON {
	t.Helper()
	status, out := request(t, app, http.MethodPost, viewsPath, token, body)
	if status != http.StatusCreated {
		t.Fatalf("create view = %d: %s", status, out)
	}
	var v struct {
		Data viewJSON `json:"data"`
	}
	if err := json.Unmarshal(out, &v); err != nil {
		t.Fatal(err)
	}
	return v.Data
}

func TestEntryViewsPersonalLifecycle(t *testing.T) {
	app, pool := newApp(t)
	store := auth.NewStore(pool)
	alice := tokenForUser(t, store, testdb.User(t, pool, "editor"), nil)
	bob := tokenForUser(t, store, testdb.User(t, pool, "editor"), nil)

	v := createView(t, app, alice, `{"name":"Live news","config":{"status":"published","tag":"x","columns":[{"id":"stage","shown":true}]}}`)
	if v.Shared || !v.CanEdit {
		t.Fatalf("created view = %+v, want personal and editable", v)
	}
	if status, _ := request(t, app, http.MethodPost, viewsPath, alice, `{"name":"live NEWS","config":{}}`); status != http.StatusConflict {
		t.Fatalf("duplicate name = %d, want 409", status)
	}
	if status, _ := request(t, app, http.MethodPost, viewsPath, alice, `{"name":" ","config":{}}`); status != http.StatusUnprocessableEntity {
		t.Fatalf("blank name = %d, want 422", status)
	}
	if status, _ := request(t, app, http.MethodPost, viewsPath, alice, `{"name":"Bad","config":[1]}`); status != http.StatusUnprocessableEntity {
		t.Fatalf("array config = %d, want 422", status)
	}

	// A second user does not see it, and cannot read, change or delete it.
	if got := viewsFor(t, app, bob).Data.Views; len(got) != 0 {
		t.Fatalf("bob sees %+v, want none", got)
	}
	for _, m := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
		if status, _ := request(t, app, m, viewsPath+"/"+v.ID, bob, `{"name":"x","config":{}}`); status != http.StatusNotFound {
			t.Fatalf("bob %s = %d, want 404", m, status)
		}
	}
	if status, _ := request(t, app, http.MethodPut, viewsPath+"/default", bob, `{"view_id":"`+v.ID+`"}`); status != http.StatusNotFound {
		t.Fatalf("bob default = %d, want 404", status)
	}

	// Rename, set default, then delete: the picker and the default go with it.
	if status, out := request(t, app, http.MethodPut, viewsPath+"/"+v.ID, alice, `{"name":"Live","config":{"status":"published"}}`); status != http.StatusOK {
		t.Fatalf("rename = %d: %s", status, out)
	}
	if status, _ := request(t, app, http.MethodPut, viewsPath+"/default", alice, `{"view_id":"`+v.ID+`"}`); status != http.StatusNoContent {
		t.Fatalf("set default = %d, want 204", status)
	}
	l := viewsFor(t, app, alice)
	if len(l.Data.Views) != 1 || l.Data.Views[0].Name != "Live" || l.Data.DefaultViewID == nil || *l.Data.DefaultViewID != v.ID {
		t.Fatalf("list after rename = %+v", l.Data)
	}
	if status, _ := request(t, app, http.MethodDelete, viewsPath+"/"+v.ID, alice, ""); status != http.StatusNoContent {
		t.Fatalf("delete = %d, want 204", status)
	}
	l = viewsFor(t, app, alice)
	if len(l.Data.Views) != 0 || l.Data.DefaultViewID != nil {
		t.Fatalf("list after delete = %+v", l.Data)
	}
}

func TestEntryViewsSharedNeedSettingsManage(t *testing.T) {
	app, pool := newApp(t)
	store := auth.NewStore(pool)
	admin := tokenForUser(t, store, testdb.User(t, pool, "administrator"), nil)
	editor := tokenForUser(t, store, testdb.User(t, pool, "editor"), nil)

	shared := createView(t, app, admin, `{"name":"Team","shared":true,"config":{"status":"draft"}}`)
	if !shared.Shared || !shared.CanEdit {
		t.Fatalf("shared view = %+v, want shared and editable by its administrator", shared)
	}
	got := viewsFor(t, app, editor).Data.Views
	if len(got) != 1 || got[0].ID != shared.ID || got[0].CanEdit {
		t.Fatalf("editor sees %+v, want the shared view, read-only", got)
	}
	if status, _ := request(t, app, http.MethodPost, viewsPath, editor, `{"name":"Mine","shared":true,"config":{}}`); status != http.StatusForbidden {
		t.Fatalf("editor create shared = %d, want 403", status)
	}
	if status, _ := request(t, app, http.MethodPut, viewsPath+"/"+shared.ID, editor, `{"name":"Renamed","config":{}}`); status != http.StatusForbidden {
		t.Fatalf("editor rename shared = %d, want 403", status)
	}
	if status, _ := request(t, app, http.MethodDelete, viewsPath+"/"+shared.ID, editor, ""); status != http.StatusForbidden {
		t.Fatalf("editor delete shared = %d, want 403", status)
	}
	// The editor can still make it their own default.
	if status, _ := request(t, app, http.MethodPut, viewsPath+"/default", editor, `{"view_id":"`+shared.ID+`"}`); status != http.StatusNoContent {
		t.Fatalf("editor default = %d, want 204", status)
	}
	if status, _ := request(t, app, http.MethodDelete, viewsPath+"/"+shared.ID, admin, ""); status != http.StatusNoContent {
		t.Fatalf("admin delete shared = %d, want 204", status)
	}
	if l := viewsFor(t, app, editor); len(l.Data.Views) != 0 || l.Data.DefaultViewID != nil {
		t.Fatalf("editor list after delete = %+v", l.Data)
	}
}

func TestEntryViewsNeedTokenScope(t *testing.T) {
	app, pool := newApp(t)
	store := auth.NewStore(pool)
	id := testdb.User(t, pool, "administrator")
	noScope := tokenForUser(t, store, id, []string{"media:upload"})
	readOnly := tokenForUser(t, store, id, []string{"entries:read"})

	if status, _ := request(t, app, http.MethodGet, viewsPath, noScope, ""); status != http.StatusForbidden {
		t.Fatalf("list without entries:read = %d, want 403", status)
	}
	if status, _ := request(t, app, http.MethodGet, viewsPath, readOnly, ""); status != http.StatusOK {
		t.Fatalf("list with entries:read = %d, want 200", status)
	}
	if status, _ := request(t, app, http.MethodPost, viewsPath, readOnly, `{"name":"A","config":{}}`); status != http.StatusForbidden {
		t.Fatalf("create without preferences:manage_own = %d, want 403", status)
	}
}

func tokenForUser(t *testing.T, store *auth.Store, userID uuid.UUID, scopes []string) string {
	t.Helper()
	tok, _, err := store.IssueToken(t.Context(), userID, auth.Credential{}, auth.NewToken{Name: "views", Scopes: scopes})
	if err != nil {
		t.Fatalf("issue token: %v", err)
	}
	return tok
}
