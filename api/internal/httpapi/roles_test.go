package httpapi_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/testdb"
)

const rolesPath = "/api/v1/admin/roles"

// saveRole creates the role in body and returns it.
func saveRole(t *testing.T, do func(method, path, body string) (int, []byte), body string) auth.RoleDetails {
	t.Helper()
	status, raw := do(http.MethodPost, rolesPath, body)
	if status != http.StatusCreated {
		t.Fatalf("create role = %d %s, want 201", status, raw)
	}
	return decodeData[auth.RoleDetails](t, raw)
}

func TestCustomRoleActsAsItsPermissionsSay(t *testing.T) {
	app, pool := newApp(t)
	store := auth.NewStore(pool)
	admin := func(method, path, body string) (int, []byte) { return request(t, app, method, path, adminToken, body) }
	role := saveRole(t, admin, `{"label":"Proofreader","description":"Checks everything","capabilities":["entries:edit_own","entries:edit_any","menus:manage"]}`)
	personWithPassword(t, pool, "proof@example.test")
	person, err := store.UserByEmail(t.Context(), "proof@example.test")
	if err != nil {
		t.Fatal(err)
	}
	if status, raw := admin(http.MethodPatch, "/api/v1/admin/users/"+person.ID.String(), `{"role":"proofreader"}`); status != http.StatusOK {
		t.Fatalf("give the role = %d %s, want 200", status, raw)
	}
	cookie := sessionCookie(t, login(t, app, person.Email, sessionPassword)).Value
	plaintext := tokenForUser(t, store, person.ID, nil)
	send := func(sign func(*http.Request)) func(method, path, body string) (int, []byte) {
		return func(method, path, body string) (int, []byte) {
			req := httptest.NewRequest(method, path, strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("If-Match", `"1"`)
			sign(req)
			resp, err := app.Test(req)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = resp.Body.Close() }()
			raw, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatal(err)
			}
			return resp.StatusCode, raw
		}
	}
	session := send(func(req *http.Request) {
		req.Header.Set(auth.CSRFHeader, "1")
		req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: cookie})
	})
	token := send(func(req *http.Request) { req.Header.Set("Authorization", "Bearer "+plaintext) })

	colleague := testdb.User(t, pool, "author")
	draft := createReleaseEntry(t, pool, &auth.User{ID: colleague, Role: auth.RoleAuthor}, "post", "a-colleagues-draft", "Draft")
	entry := "/api/v1/admin/entries/" + draft.ID.String()
	if status, raw := session(http.MethodPut, entry, `{"type":"post","lang":"en","slug":"a-colleagues-draft","title":"Proofread"}`); status != http.StatusOK {
		t.Errorf("edit a colleague's draft = %d %s, want 200", status, raw)
	}
	if status, _ := session(http.MethodPost, entry+"/status", `{"status":"published"}`); status != http.StatusForbidden {
		t.Errorf("publish it = %d, want 403", status)
	}
	if status, _ := session(http.MethodDelete, entry, ""); status != http.StatusForbidden {
		t.Errorf("delete it = %d, want 403", status)
	}
	if status, _ := session(http.MethodPost, "/api/v1/admin/entries", `{"type":"post","lang":"en","slug":"mine","title":"Mine"}`); status != http.StatusForbidden {
		t.Errorf("create an entry without the permission = %d, want 403", status)
	}

	_, raw := session(http.MethodGet, "/api/v1/admin/session", "")
	me := decodeData[auth.Profile](t, raw)
	if me.RoleName != "Proofreader" || !slices.Contains(me.Capabilities, auth.CapEntriesEditAny) || slices.Contains(me.Capabilities, auth.CapEntriesPublishAny) {
		t.Errorf("session = %s, want the role's name and its permissions", raw)
	}
	if status, raw := session(http.MethodGet, "/api/v1/admin/users?q=Person", ""); status != http.StatusOK || !strings.Contains(string(raw), `"role_name":"Proofreader"`) {
		t.Errorf("people = %d %s, want the name of the role", status, raw)
	}

	// Taking the permission away counts from the next request of what is open.
	for name, do := range map[string]func(string, string, string) (int, []byte){"session": session, "token": token} {
		if status, _ := do(http.MethodGet, "/api/v1/admin/menus", ""); status != http.StatusOK {
			t.Errorf("menus with the permission, by %s = %d, want 200", name, status)
		}
	}
	if status, raw := admin(http.MethodPut, rolesPath+"/proofreader", `{"label":"Proofreader","description":"","capabilities":["entries:edit_own"]}`); status != http.StatusOK {
		t.Fatalf("take permissions away = %d %s, want 200", status, raw)
	}
	for name, do := range map[string]func(string, string, string) (int, []byte){"session": session, "token": token} {
		if status, _ := do(http.MethodGet, "/api/v1/admin/menus", ""); status != http.StatusForbidden {
			t.Errorf("menus without the permission, by %s = %d, want 403", name, status)
		}
		if status, _ := do(http.MethodPut, entry, `{"type":"post","lang":"en","slug":"a-colleagues-draft","title":"Again"}`); status != http.StatusForbidden {
			t.Errorf("edit a colleague's draft without the permission, by %s = %d, want 403", name, status)
		}
	}
	if role.Key != "proofreader" {
		t.Errorf("key = %q, want proofreader", role.Key)
	}
}

func TestRoleRoutes(t *testing.T) {
	app, pool := newApp(t)
	store := auth.NewStore(pool)
	admin := func(method, path, body string) (int, []byte) { return request(t, app, method, path, adminToken, body) }
	role := saveRole(t, admin, `{"label":"Desk","capabilities":[]}`)
	want := func(name string, status int, raw []byte, code int, text string) {
		t.Helper()
		if status != code || !strings.Contains(string(raw), text) {
			t.Errorf("%s = %d %s, want %d with %q", name, status, raw, code, text)
		}
	}
	list := func() []auth.RoleDetails {
		t.Helper()
		_, raw := admin(http.MethodGet, rolesPath, "")
		return decodeData[[]auth.RoleDetails](t, raw)
	}

	for _, capability := range []string{"users:manage", "tokens:manage_any", "settings:manage", "webhooks:manage", "deploys:manage", "backups:manage", "exports:manage", "imports:manage"} {
		body := `{"label":"Desk","capabilities":["menus:manage","` + capability + `"]}`
		status, raw := admin(http.MethodPut, rolesPath+"/desk", body)
		want("save "+capability, status, raw, http.StatusUnprocessableEntity, capability)
		status, raw = admin(http.MethodPost, rolesPath, strings.Replace(body, "Desk", "Other", 1))
		want("create with "+capability, status, raw, http.StatusUnprocessableEntity, capability)
	}
	if roles := list(); len(roles) != 5 || slices.Contains(roles[4].Capabilities, auth.CapMenusManage) {
		t.Errorf("roles after the refusals = %+v, want the one that was there, unchanged", roles)
	}

	status, raw := admin(http.MethodPut, rolesPath+"/desk", `{"label":"Desk","capabilities":[],"updated_at":"2020-01-01T00:00:00Z"}`)
	want("a stale save", status, raw, http.StatusConflict, "changed since")
	status, raw = admin(http.MethodPut, rolesPath+"/editor", `{"label":"Editor","capabilities":[]}`)
	want("change a built-in role", status, raw, http.StatusConflict, "built-in")
	status, raw = admin(http.MethodDelete, rolesPath+"/administrator", "")
	want("delete a built-in role", status, raw, http.StatusConflict, "built-in")
	status, raw = admin(http.MethodGet, rolesPath+"/nobody", "")
	want("a role that does not exist", status, raw, http.StatusNotFound, "")
	status, raw = admin(http.MethodGet, rolesPath+"/No%20such%20key!", "")
	want("a key that cannot exist", status, raw, http.StatusNotFound, "")
	status, raw = admin(http.MethodPost, rolesPath, `{"label":"Copy","copy_of":"editor"}`)
	want("copy the editor", status, raw, http.StatusCreated, `"entries:publish_any"`)

	person := testdb.User(t, pool, string(role.Key))
	status, raw = admin(http.MethodDelete, rolesPath+"/desk", "")
	want("delete a role that somebody has", status, raw, http.StatusConflict, "people: 1")
	if roles := list(); roles[len(roles)-1].Key != "desk" || roles[len(roles)-1].People != 1 {
		t.Errorf("roles after the refused delete = %+v, want desk with one person", roles)
	}

	// Only administrators, and a token only with users:manage.
	everyone := map[string]string{"custom role": tokenForUser(t, store, person, nil)}
	for _, r := range []string{"editor", "author", "contributor"} {
		everyone[r] = tokenForUser(t, store, testdb.User(t, pool, r), nil)
	}
	administrator := testdb.User(t, pool, "administrator")
	everyone["administrator's token without users:manage"] = tokenForUser(t, store, administrator, []string{"settings:manage"})
	calls := []struct{ method, path, body string }{
		{http.MethodGet, rolesPath, ""}, {http.MethodGet, rolesPath + "/desk", ""}, {http.MethodPost, rolesPath, `{"label":"New","capabilities":[]}`},
		{http.MethodPut, rolesPath + "/desk", `{"label":"Mine","capabilities":[]}`}, {http.MethodDelete, rolesPath + "/copy", ""},
	}
	for who, token := range everyone {
		for _, call := range calls {
			if status, _ := request(t, app, call.method, call.path, token, call.body); status != http.StatusForbidden {
				t.Errorf("%s %s by %s = %d, want 403", call.method, call.path, who, status)
			}
		}
	}
	scoped := tokenForUser(t, store, administrator, []string{"users:manage"})
	for _, call := range calls {
		if status, raw := request(t, app, call.method, call.path, scoped, call.body); status >= 300 {
			t.Errorf("%s %s by a token with users:manage = %d %s, want it done", call.method, call.path, status, raw)
		}
	}
	status, raw = request(t, app, http.MethodPut, rolesPath+"/desk", scoped, `{"label":"Mine","capabilities":["menus:manage"]}`)
	want("a token gives more than it has", status, raw, http.StatusForbidden, "menus:manage")

	var assignable struct {
		Assignable []auth.RoleCapability `json:"assignable"`
	}
	if _, raw := admin(http.MethodGet, rolesPath, ""); json.Unmarshal(raw, &assignable) != nil || len(assignable.Assignable) != len(auth.CustomRoleCapabilities()) {
		t.Errorf("assignable permissions = %s", raw)
	}
}

// The author pickers offer only people the lists say may edit entries.
func TestUserListsSayWhoMayEditEntries(t *testing.T) {
	app, pool := newApp(t)
	store := auth.NewStore(pool)
	admin := func(method, path, body string) (int, []byte) { return request(t, app, method, path, adminToken, body) }
	role := saveRole(t, admin, `{"label":"Reader","capabilities":[]}`)
	reader := testdb.User(t, pool, string(role.Key))
	author := testdb.User(t, pool, "author")
	// The directory for a user manager, and the people for everyone else.
	for name, token := range map[string]string{"directory": adminToken, "people": tokenForUser(t, store, author, nil)} {
		status, raw := request(t, app, http.MethodGet, "/api/v1/admin/users", token, "")
		if status != http.StatusOK {
			t.Fatalf("%s = %d %s", name, status, raw)
		}
		may := map[uuid.UUID]any{}
		for _, u := range decodeData[[]map[string]any](t, raw) {
			may[uuid.MustParse(u["id"].(string))] = u["can_edit_entries"]
		}
		if may[reader] != false || may[author] != true {
			t.Errorf("%s: can_edit_entries = %v for the reader and %v for the author, want false and true", name, may[reader], may[author])
		}
	}

	// Filtering happens before the page is cut: eight readers sort before the
	// writers in both lists, and still leave no short page of authors to pick.
	for i := range 8 {
		if _, err := pool.Exec(t.Context(), `INSERT INTO users (id, email, name, role) VALUES ($1, $2, $3, $4)`,
			uuid.New(), "reader0"+strconv.Itoa(i)+"@example.test", "Reader 0"+strconv.Itoa(i), role.Key); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(t.Context(), `INSERT INTO users (id, email, name, role) VALUES ($1, $2, $3, 'author')`,
			uuid.New(), "writer0"+strconv.Itoa(i)+"@example.test", "Writer 0"+strconv.Itoa(i)); err != nil {
			t.Fatal(err)
		}
	}
	for name, have := range map[string]struct {
		token string
		total int64
	}{"directory": {adminToken, 10}, "people": {tokenForUser(t, store, author, nil), 10}} {
		status, raw := request(t, app, http.MethodGet, "/api/v1/admin/users?limit=8&can_edit_entries=true", have.token, "")
		if status != http.StatusOK {
			t.Fatalf("%s filtered = %d %s", name, status, raw)
		}
		var page struct {
			Data  []auth.Person `json:"data"`
			Total int64         `json:"total"`
		}
		if err := json.Unmarshal(raw, &page); err != nil {
			t.Fatalf("decode filtered %s: %v", name, err)
		}
		if len(page.Data) != 8 || page.Total != have.total {
			t.Errorf("%s filtered page = %d of %d, want a full page of 8 of %d", name, len(page.Data), page.Total, have.total)
		}
		for _, person := range page.Data {
			if !person.CanEditEntries {
				t.Errorf("%s filtered page holds %s, who cannot edit entries", name, person.Name)
			}
		}
	}
}

// A key is free again once its role is deleted, so a delete names the version
// that was seen.
func TestDeletingARoleThatWasReplaced(t *testing.T) {
	app, _ := newApp(t)
	admin := func(method, path, body string) (int, []byte) { return request(t, app, method, path, adminToken, body) }
	seen := saveRole(t, admin, `{"label":"Desk","capabilities":[]}`)
	if status, raw := admin(http.MethodDelete, rolesPath+"/desk", ""); status != http.StatusNoContent {
		t.Fatalf("delete it = %d %s", status, raw)
	}
	replacement := saveRole(t, admin, `{"label":"Desk","capabilities":["menus:manage"]}`)
	of := func(r auth.RoleDetails) string {
		return rolesPath + "/desk?updated_at=" + url.QueryEscape(r.UpdatedAt.Format(time.RFC3339Nano))
	}
	if status, raw := admin(http.MethodDelete, of(seen), ""); status != http.StatusConflict || !strings.Contains(string(raw), "changed since") {
		t.Errorf("delete with the version of the old role = %d %s, want 409", status, raw)
	}
	if status, raw := admin(http.MethodDelete, rolesPath+"/desk?updated_at=", ""); status != http.StatusBadRequest {
		t.Errorf("delete with an empty updated_at = %d %s, want 400", status, raw)
	}
	if status, raw := admin(http.MethodDelete, rolesPath+"/desk?updated_at=yesterday", ""); status != http.StatusBadRequest {
		t.Errorf("delete with a version that is no time = %d %s, want 400", status, raw)
	}
	if status, raw := admin(http.MethodDelete, of(replacement), ""); status != http.StatusNoContent {
		t.Errorf("delete with the version that was seen = %d %s, want 204", status, raw)
	}
}

// Loaders of a user that live outside the auth package.
func TestCustomRoleOutsideTheAuthPackage(t *testing.T) {
	app, pool := newApp(t)
	store := auth.NewStore(pool)
	admin := func(method, path, body string) (int, []byte) { return request(t, app, method, path, adminToken, body) }
	saveRole(t, admin, `{"label":"Writes","capabilities":["entries:create","entries:edit_own","entries:publish_own","entries:edit_any"]}`)
	saveRole(t, admin, `{"label":"Reads","capabilities":[]}`)
	writer, reader := testdb.User(t, pool, "writes"), testdb.User(t, pool, "reads")
	entry := createReleaseEntry(t, pool, &auth.User{ID: testdb.User(t, pool, "author"), Role: auth.RoleAuthor}, "post", "assigned", "Assigned")
	path := "/api/v1/admin/entries/" + entry.ID.String()

	assign := func(id uuid.UUID) int {
		status, _ := admin(http.MethodPut, path+"/assignees", `{"reviewer_id":"`+id.String()+`"}`)
		return status
	}
	if status := assign(writer); status != http.StatusOK {
		t.Errorf("assign somebody whose role edits every entry = %d, want 200", status)
	}
	if status := assign(reader); status != http.StatusUnprocessableEntity {
		t.Errorf("assign somebody whose role edits none = %d, want 422", status)
	}
	author := func(id uuid.UUID) int {
		status, _ := admin(http.MethodPost, "/api/v1/admin/entries/bulk", `{"action":"set_author","ids":["`+entry.ID.String()+`"],"author_id":"`+id.String()+`"}`)
		return status
	}
	if status := author(reader); status != http.StatusUnprocessableEntity {
		t.Errorf("make somebody the author whose role edits nothing = %d, want 422", status)
	}
	if status := author(writer); status != http.StatusOK {
		t.Errorf("make somebody the author whose role edits = %d, want 200", status)
	}

	link := createEntryLink(t, app, tokenForUser(t, store, writer, nil), entry.ID)
	expectOpen(t, app, link.Token, http.StatusOK)
	if _, raw := admin(http.MethodGet, path+"/preview-links", ""); !strings.Contains(string(raw), `"status":"active"`) {
		t.Errorf("links = %s, want an active one", raw)
	}
	if status, raw := admin(http.MethodPut, rolesPath+"/writes", `{"label":"Writes","capabilities":[]}`); status != http.StatusOK {
		t.Fatalf("take everything away = %d %s, want 200", status, raw)
	}
	expectOpen(t, app, link.Token, http.StatusNotFound)
	expectSuspended(t, app, opsUser(t, pool, "administrator"), path, link.ID)
}

// The mail gives the name of a custom role as it is: whether "a" or "an" goes
// in front depends on the word and its language.
func TestInviteMailNamesTheRole(t *testing.T) {
	app, pool := inviteApp(t)
	saveRole(t, func(method, path, body string) (int, []byte) { return request(t, app, method, path, adminToken, body) },
		`{"label":"Éditorial desk","capabilities":[]}`)
	mailer := &recordingMailer{}
	for role, want := range map[string]string{"editor": "as an editor.", "contributor": "as a contributor.", "editorial-desk": "as Éditorial desk."} {
		mailer.sent = nil
		if status, raw := request(t, app, http.MethodPost, "/api/v1/admin/invites", adminToken, `{"email":"`+role+`@example.test","role":"`+role+`"}`); status != http.StatusCreated {
			t.Fatalf("invite with the role %s = %d %s, want 201", role, status, raw)
		}
		runInviteJobs(t, pool, mailer)
		if len(mailer.sent) != 1 || !strings.Contains(mailer.sent[0].Text, want) {
			t.Errorf("mails for the role %s = %+v, want one with %q", role, mailer.sent, want)
		}
	}
}

// Changing an entry's author needs the right that the caller would gain by it.
func TestChangingAnAuthorNeedsTheRightItGives(t *testing.T) {
	app, pool := newApp(t)
	admin := func(method, path, body string) (int, []byte) { return request(t, app, method, path, adminToken, body) }
	author, colleague := opsUser(t, pool, "author"), opsUser(t, pool, "author")
	for _, tc := range []struct {
		name, capabilities string
		mayBecomeAuthor    bool
	}{
		{"publish-own", `"entries:publish_own"`, false},
		{"delete-own", `"entries:delete_own"`, false},
		{"publish-any-delete-own", `"entries:publish_own","entries:publish_any","entries:delete_own"`, false},
		{"edit-only", `"menus:manage"`, true},
		{"both-any", `"entries:publish_own","entries:publish_any","entries:delete_own","entries:delete_any"`, true},
	} {
		role := saveRole(t, admin, `{"label":"`+tc.name+`","capabilities":["entries:edit_own","entries:edit_any",`+tc.capabilities+`]}`)
		caller := opsUser(t, pool, string(role.Key))
		for _, status := range []string{"draft", "published"} {
			slug := tc.name + "-" + status
			id := opsEntry(t, app, author, slug, nil)
			if status == "published" {
				if code, raw := admin(http.MethodPost, "/api/v1/admin/entries/"+id.String()+"/status", `{"status":"published"}`); code != http.StatusOK {
					t.Fatalf("publish %s = %d %s", slug, code, raw)
				}
			}
			put := func(to uuid.UUID) bool {
				var version int
				if err := pool.QueryRow(t.Context(), `SELECT version FROM entries WHERE id = $1`, id).Scan(&version); err != nil {
					t.Fatal(err)
				}
				code, raw := sendJSON(t, app, http.MethodPut, "/api/v1/admin/entries/"+id.String(), caller.token,
					map[string]any{"type": "post", "slug": slug, "lang": "en", "title": "Hello", "body": []any{}, "author_id": to}, strconv.Quote(strconv.Itoa(version)))
				if code != http.StatusOK && code != http.StatusForbidden {
					t.Fatalf("save %s = %d %s, want 200 or 403", slug, code, raw)
				}
				return code == http.StatusOK
			}
			bulkSet := func(to uuid.UUID) bool {
				code, out, raw := bulk(t, app, caller.token, map[string]any{"ids": []uuid.UUID{id}, "action": "set_author", "author_id": to})
				if code != http.StatusOK || len(out.Results) != 1 || !out.Results[0].OK && out.Results[0].Error != "forbidden" {
					t.Fatalf("set_author for %s = %d %s", slug, code, raw)
				}
				return out.Results[0].OK
			}
			for way, set := range map[string]func(uuid.UUID) bool{"PUT": put, "bulk": bulkSet} {
				if !set(colleague.id) {
					t.Errorf("%s: %s refused another author", slug, way)
				}
				if got := set(caller.id); got != tc.mayBecomeAuthor {
					t.Errorf("%s: %s with the caller as the author allowed = %t, want %t", slug, way, got, tc.mayBecomeAuthor)
				}
				if _, err := pool.Exec(t.Context(), `UPDATE entries SET author_id = $2 WHERE id = $1`, id, author.id); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
}
