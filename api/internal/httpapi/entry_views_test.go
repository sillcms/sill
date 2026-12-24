package httpapi_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/testdb"
)

const viewsPath = "/api/v1/admin/entry-views"

type viewJSON struct {
	ID      string          `json:"id"`
	Name    string          `json:"name"`
	Shared  bool            `json:"shared"`
	CanEdit bool            `json:"can_edit"`
	Config  json.RawMessage `json:"config"`
}

type viewList struct {
	Data struct {
		Views         []viewJSON `json:"views"`
		Total         int64      `json:"total"`
		DefaultViewID *string    `json:"default_view_id"`
		DefaultView   *viewJSON  `json:"default_view"`
		CanSave       bool       `json:"can_save"`
		CanShare      bool       `json:"can_share"`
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

	catID := uuid.NewString()
	v := createView(t, app, alice, `{"name":"Live news","config":{"status":"published","category":"`+catID+`","sort":"title","columns":[{"id":"stage","shown":true},{"id":"by","shown":true},{"id":"author","shown":false}]}}`)
	if v.Shared || !v.CanEdit {
		t.Fatalf("created view = %+v, want personal and editable", v)
	}
	// The saved filters and columns come back exactly as chosen.
	wantConfig := `{"status":"published","category":"` + catID + `","sort":"title","columns":[{"id":"stage","shown":true},{"id":"by","shown":true},{"id":"author","shown":false}]}`
	if !sameJSON(t, v.Config, wantConfig) {
		t.Fatalf("created config = %s, want %s", v.Config, wantConfig)
	}
	if got := viewsFor(t, app, alice).Data.Views; len(got) != 1 || !sameJSON(t, got[0].Config, wantConfig) {
		t.Fatalf("listed config = %+v, want %s", got, wantConfig)
	}
	status, out := request(t, app, http.MethodGet, viewsPath+"/"+v.ID, alice, "")
	var one struct {
		Data viewJSON `json:"data"`
	}
	if err := json.Unmarshal(out, &one); status != http.StatusOK || err != nil || !sameJSON(t, one.Data.Config, wantConfig) {
		t.Fatalf("get view = %d %s, want config %s", status, out, wantConfig)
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
	if status, out := request(t, app, http.MethodPut, viewsPath+"/"+v.ID, alice, `{"name":"Live","config":{"status":"draft","type":"page"}}`); status != http.StatusOK {
		t.Fatalf("rename = %d: %s", status, out)
	}
	if status, _ := request(t, app, http.MethodPut, viewsPath+"/default", alice, `{"view_id":"`+v.ID+`"}`); status != http.StatusNoContent {
		t.Fatalf("set default = %d, want 204", status)
	}
	l := viewsFor(t, app, alice)
	if len(l.Data.Views) != 1 || l.Data.Views[0].Name != "Live" || l.Data.DefaultViewID == nil || *l.Data.DefaultViewID != v.ID {
		t.Fatalf("list after rename = %+v", l.Data)
	}
	if !sameJSON(t, l.Data.Views[0].Config, `{"type":"page","status":"draft"}`) {
		t.Fatalf("overwritten config = %s, want the new filters only", l.Data.Views[0].Config)
	}
	// A rename that sends no config leaves the stored one alone.
	if status, out := request(t, app, http.MethodPut, viewsPath+"/"+v.ID, alice, `{"name":"Live now"}`); status != http.StatusOK {
		t.Fatalf("name-only rename = %d: %s", status, out)
	}
	if renamed := viewsFor(t, app, alice).Data.Views[0]; renamed.Name != "Live now" || !sameJSON(t, renamed.Config, `{"type":"page","status":"draft"}`) {
		t.Fatalf("after a name-only rename = %+v, want the new name and the old config", renamed)
	}
	if status, _ := request(t, app, http.MethodPut, viewsPath+"/"+v.ID, alice, `{"name":"Live now","config":null}`); status != http.StatusUnprocessableEntity {
		t.Fatalf("null config = %d, want 422", status)
	}
	if status, _ := request(t, app, http.MethodPost, viewsPath, alice, `{"name":"No config"}`); status != http.StatusUnprocessableEntity {
		t.Fatalf("create without a config = %d, want 422", status)
	}
	if l.Data.DefaultView == nil || l.Data.DefaultView.ID != v.ID {
		t.Fatalf("default_view = %+v, want the default itself", l.Data.DefaultView)
	}
	if status, _ := request(t, app, http.MethodDelete, viewsPath+"/"+v.ID, alice, ""); status != http.StatusNoContent {
		t.Fatalf("delete = %d, want 204", status)
	}
	l = viewsFor(t, app, alice)
	if len(l.Data.Views) != 0 || l.Data.DefaultViewID != nil {
		t.Fatalf("list after delete = %+v", l.Data)
	}
}

func TestEntryViewsRefuseInvalidConfig(t *testing.T) {
	app, pool := newApp(t)
	store := auth.NewStore(pool)
	alice := tokenForUser(t, store, testdb.User(t, pool, "editor"), nil)
	good := createView(t, app, alice, `{"name":"Good","config":{"status":"draft"}}`)
	bad := []string{
		`{"tag":"x"}`,
		`{"category":"not-a-uuid"}`,
		`{"author":"nope"}`,
		`{"status":"archived"}`,
		`{"type":"media"}`,
		`{"sort":"-secret"}`,
		`{"lang":"English!"}`,
		`{"q":"` + strings.Repeat("a", 201) + `"}`,
		`{"unknown":true}`,
		`{"columns":[{"id":"password","shown":true}]}`,
		`{"columns":[{"id":"stage","shown":true},{"id":"stage","shown":false}]}`,
		`{"columns":"stage"}`,
		`null`,
		`{"columns":[{"id":"author"}]}`,
		`{"columns":[{"shown":true}]}`,
		`{"columns":[{"id":"author","shown":null}]}`,
		`{"columns":[{"id":null,"shown":true}]}`,
		`{"columns":[{"id":"author","shown":"yes"}]}`,
		`{"columns":[{"id":"author","shown":true,"width":3}]}`,
		`{"columns":[null]}`,
		`{"columns":null}`,
		`{"status":null}`,
		`{"author":null}`,
		`{"q":null}`,
		`{"STATUS":"published"}`,
		`{"Status":"published"}`,
		`{"columns":[{"ID":"author","Shown":true}]}`,
		`{"Columns":[{"id":"author","shown":true}]}`,
	}
	for _, cfg := range bad {
		body := `{"name":"Bad","config":` + cfg + `}`
		if status, out := request(t, app, http.MethodPost, viewsPath, alice, body); status != http.StatusUnprocessableEntity {
			t.Errorf("create with config %s = %d, want 422: %s", cfg, status, out)
		}
		if status, out := request(t, app, http.MethodPut, viewsPath+"/"+good.ID, alice, body); status != http.StatusUnprocessableEntity {
			t.Errorf("update with config %s = %d, want 422: %s", cfg, status, out)
		}
	}
	if got := viewsFor(t, app, alice).Data.Views; len(got) != 1 || !sameJSON(t, got[0].Config, `{"status":"draft"}`) {
		t.Fatalf("views after refused writes = %+v, want the good view untouched", got)
	}
}

func TestEntryViewsListIsBounded(t *testing.T) {
	app, pool := newApp(t)
	store := auth.NewStore(pool)
	alice := tokenForUser(t, store, testdb.User(t, pool, "editor"), nil)
	var last viewJSON
	for i := range 12 {
		last = createView(t, app, alice, fmt.Sprintf(`{"name":"View %02d","config":{}}`, i))
	}
	if status, _ := request(t, app, http.MethodPut, viewsPath+"/default", alice, `{"view_id":"`+last.ID+`"}`); status != http.StatusNoContent {
		t.Fatalf("set default = %d", status)
	}
	get := func(q string) viewList {
		status, body := request(t, app, http.MethodGet, viewsPath+q, alice, "")
		if status != http.StatusOK {
			t.Fatalf("GET %s = %d: %s", q, status, body)
		}
		var l viewList
		if err := json.Unmarshal(body, &l); err != nil {
			t.Fatal(err)
		}
		return l
	}
	first := get("?limit=5")
	if len(first.Data.Views) != 5 || first.Data.Total != 12 {
		t.Fatalf("first page = %d views, total %d, want 5 of 12", len(first.Data.Views), first.Data.Total)
	}
	// The default is on the last page, yet the first response resolves it.
	if first.Data.DefaultView == nil || first.Data.DefaultView.ID != last.ID {
		t.Fatalf("default_view = %+v, want %s", first.Data.DefaultView, last.ID)
	}
	rest := get("?limit=5&offset=10")
	if len(rest.Data.Views) != 2 || rest.Data.Views[1].ID != last.ID {
		t.Fatalf("last page = %+v, want the final two views", rest.Data.Views)
	}
	// More visible views than either bound, so both bounds must cut the page.
	if _, err := pool.Exec(t.Context(), `INSERT INTO entry_views (name, config)
		SELECT 'Shared ' || lpad(i::text, 3, '0'), '{}' FROM generate_series(1, 108) i`); err != nil {
		t.Fatal(err)
	}
	if l := get(""); len(l.Data.Views) != 50 || l.Data.Total != 120 {
		t.Fatalf("default page = %d of %d views, want 50 of 120", len(l.Data.Views), l.Data.Total)
	}
	if l := get("?limit=100000"); len(l.Data.Views) != 100 || l.Data.Total != 120 {
		t.Fatalf("clamped page = %d of %d views, want 100 of 120", len(l.Data.Views), l.Data.Total)
	}
	if status, _ := request(t, app, http.MethodGet, viewsPath+"?offset=-1", alice, ""); status != http.StatusBadRequest {
		t.Fatalf("negative offset = %d, want 400", status)
	}
}

func TestEntryColumnsArePerUserAndType(t *testing.T) {
	app, pool := newApp(t)
	store := auth.NewStore(pool)
	alice := tokenForUser(t, store, testdb.User(t, pool, "editor"), nil)
	bob := tokenForUser(t, store, testdb.User(t, pool, "editor"), nil)
	readOnly := tokenForUser(t, store, testdb.User(t, pool, "editor"), []string{"entries:read"})
	cols := func(token, typ string) string {
		status, body := request(t, app, http.MethodGet, viewsPath+"/columns?type="+typ, token, "")
		if status != http.StatusOK {
			t.Fatalf("get columns %s = %d: %s", typ, status, body)
		}
		var out struct {
			Data struct {
				Columns json.RawMessage `json:"columns"`
			} `json:"data"`
		}
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatal(err)
		}
		return string(out.Data.Columns)
	}
	mine := `[{"id":"stage","shown":true},{"id":"by","shown":true},{"id":"author","shown":false}]`
	if status, out := request(t, app, http.MethodPut, viewsPath+"/columns", alice, `{"type":"post","columns":`+mine+`}`); status != http.StatusNoContent {
		t.Fatalf("put columns = %d: %s", status, out)
	}
	if got := cols(alice, "post"); got != mine {
		t.Fatalf("alice posts = %s, want %s", got, mine)
	}
	for _, other := range []struct{ token, typ string }{{alice, "page"}, {alice, "all"}, {bob, "post"}} {
		if got := cols(other.token, other.typ); got != "[]" {
			t.Fatalf("columns for %s = %s, want none", other.typ, got)
		}
	}
	for _, body := range []string{`{"type":"media","columns":[]}`, `{"type":"post","columns":[{"id":"x","shown":true}]}`} {
		if status, _ := request(t, app, http.MethodPut, viewsPath+"/columns", alice, body); status != http.StatusUnprocessableEntity {
			t.Fatalf("put %s = %d, want 422", body, status)
		}
	}
	// A column without shown, or with a null, is a malformed body, not a
	// hidden column.
	for _, body := range []string{`{"type":"post","columns":[{"id":"author"}]}`, `{"type":"post","columns":[{"id":"author","shown":null}]}`} {
		if status, _ := request(t, app, http.MethodPut, viewsPath+"/columns", alice, body); status != http.StatusBadRequest {
			t.Fatalf("put %s = %d, want 400", body, status)
		}
	}
	if status, _ := request(t, app, http.MethodPut, viewsPath+"/columns", readOnly, `{"type":"post","columns":`+mine+`}`); status != http.StatusForbidden {
		t.Fatalf("put without preferences:manage_own = %d, want 403", status)
	}
	if status, _ := request(t, app, http.MethodPut, viewsPath+"/columns", alice, `{"type":"post","columns":[]}`); status != http.StatusNoContent {
		t.Fatalf("clear columns = %d", status)
	}
	if got := cols(alice, "post"); got != "[]" {
		t.Fatalf("after clearing = %s, want none", got)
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

// A token narrows what the administrator behind it may do: without
// settings:manage it cannot write shared views, and without
// preferences:manage_own it cannot write any, and the list says so.
func TestEntryViewsScopedAdministratorToken(t *testing.T) {
	app, pool := newApp(t)
	store := auth.NewStore(pool)
	id := testdb.User(t, pool, "administrator")
	full := tokenForUser(t, store, id, nil)
	shared := createView(t, app, full, `{"name":"Team","shared":true,"config":{}}`)
	personal := createView(t, app, full, `{"name":"Mine","config":{}}`)

	noShare := tokenForUser(t, store, id, []string{"entries:read", "preferences:manage_own"})
	if status, _ := request(t, app, http.MethodPost, viewsPath, noShare, `{"name":"Team 2","shared":true,"config":{}}`); status != http.StatusForbidden {
		t.Fatalf("shared create without settings:manage = %d, want 403", status)
	}
	if status, _ := request(t, app, http.MethodPut, viewsPath+"/"+shared.ID, noShare, `{"name":"Renamed","config":{}}`); status != http.StatusForbidden {
		t.Fatalf("shared update without settings:manage = %d, want 403", status)
	}
	if status, _ := request(t, app, http.MethodDelete, viewsPath+"/"+shared.ID, noShare, ""); status != http.StatusForbidden {
		t.Fatalf("shared delete without settings:manage = %d, want 403", status)
	}
	l := viewsFor(t, app, noShare).Data
	if !l.CanSave || l.CanShare {
		t.Fatalf("capabilities = save %v share %v, want save only", l.CanSave, l.CanShare)
	}
	for _, v := range l.Views {
		if v.CanEdit != !v.Shared {
			t.Fatalf("view %q shared=%v can_edit=%v, want only the personal one editable", v.Name, v.Shared, v.CanEdit)
		}
	}
	if status, _ := request(t, app, http.MethodPut, viewsPath+"/"+personal.ID, noShare, `{"name":"Mine 2","config":{}}`); status != http.StatusOK {
		t.Fatalf("personal update = %d, want 200", status)
	}

	readOnly := tokenForUser(t, store, id, []string{"entries:read", "settings:manage"})
	l = viewsFor(t, app, readOnly).Data
	if l.CanSave || l.CanShare {
		t.Fatalf("capabilities = save %v share %v, want neither", l.CanSave, l.CanShare)
	}
	for _, v := range l.Views {
		if v.CanEdit {
			t.Fatalf("view %q is editable for a token without preferences:manage_own", v.Name)
		}
	}
	if status, _ := request(t, app, http.MethodDelete, viewsPath+"/"+personal.ID, readOnly, ""); status != http.StatusForbidden {
		t.Fatalf("personal delete without preferences:manage_own = %d, want 403", status)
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

// sameJSON compares two JSON documents ignoring key order, which jsonb
// does not keep.
func sameJSON(t *testing.T, got json.RawMessage, want string) bool {
	t.Helper()
	var a, b any
	if err := json.Unmarshal(got, &a); err != nil {
		t.Fatalf("response JSON %s: %v", got, err)
	}
	if err := json.Unmarshal([]byte(want), &b); err != nil {
		t.Fatal(err)
	}
	return reflect.DeepEqual(a, b)
}

func tokenForUser(t *testing.T, store *auth.Store, userID uuid.UUID, scopes []string) string {
	t.Helper()
	tok, _, err := store.IssueToken(t.Context(), userID, auth.Credential{}, auth.NewToken{Name: "views", Scopes: scopes})
	if err != nil {
		t.Fatalf("issue token: %v", err)
	}
	return tok
}
