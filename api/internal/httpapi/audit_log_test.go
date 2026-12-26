package httpapi_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/jackc/pgx/v5/pgxpool"
	"gocms/api/internal/audit"
	"gocms/api/internal/auth"
	"gocms/api/internal/testdb"
)

type auditListPage struct {
	Data       []audit.Row `json:"data"`
	NextCursor string      `json:"next_cursor"`
}

func TestAuditLogRecordsWritesAndRefusesReadsFailuresAndEditor(t *testing.T) {
	app, pool := newApp(t)
	count := func() int {
		t.Helper()
		var n int
		if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM audit_log`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if status, _ := request(t, app, http.MethodGet, "/api/v1/admin/entries", adminToken, ""); status != http.StatusOK {
		t.Fatalf("list entries status = %d", status)
	}
	if n := count(); n != 0 {
		t.Fatalf("read rows = %d, want 0", n)
	}
	before := count()
	if status, _ := request(t, app, http.MethodPost, "/api/v1/admin/entries", adminToken, `{"type":"post","slug":"BAD SLUG","lang":"en","title":"Bad"}`); status == http.StatusCreated {
		t.Fatal("invalid create succeeded")
	}
	if n := count(); n != before {
		t.Fatalf("failed write rows = %d, want %d", n, before)
	}

	title := "=HYPERLINK(1)"
	status, raw := request(t, app, http.MethodPost, "/api/v1/admin/entries", adminToken, `{"type":"post","slug":"audit-entry","lang":"en","title":"`+title+`"}`)
	if status != http.StatusCreated {
		t.Fatalf("create status = %d body %s", status, raw)
	}
	var created struct {
		Data struct {
			ID      uuid.UUID `json:"id"`
			Version int       `json:"version"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &created); err != nil {
		t.Fatal(err)
	}

	// Two working-draft saves inside ten minutes are one row with a count.
	version := created.Data.Version
	for i, title := range []string{"First save", "Second save"} {
		body := fmt.Sprintf(`{"type":"post","slug":"audit-entry","lang":"en","title":%q}`, title)
		req := httptest.NewRequest(http.MethodPut, "/api/v1/admin/entries/"+created.Data.ID.String(), strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+adminToken)
		req.Header.Set("If-Match", fmt.Sprintf(`"%d"`, version))
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("save %d = %d %s", i, resp.StatusCode, raw)
		}
		var saved struct {
			Data struct {
				Version int `json:"version"`
			} `json:"data"`
		}
		if err := json.Unmarshal(raw, &saved); err != nil {
			t.Fatal(err)
		}
		version = saved.Data.Version
	}

	if status, raw := request(t, app, http.MethodPost, "/api/v1/admin/entries/"+created.Data.ID.String()+"/status", adminToken, `{"status":"published"}`); status != http.StatusOK {
		t.Fatalf("publish = %d %s", status, raw)
	}
	if status, raw := request(t, app, http.MethodDelete, "/api/v1/admin/entries/"+created.Data.ID.String(), adminToken, ""); status != http.StatusNoContent {
		t.Fatalf("delete = %d %s", status, raw)
	}

	target := testdb.User(t, pool, "contributor")
	if status, raw := request(t, app, http.MethodPut, "/api/v1/admin/users/"+target.String()+"/role", adminToken, `{"role":"editor"}`); status != http.StatusOK {
		t.Fatalf("role = %d %s", status, raw)
	}
	if status, raw := request(t, app, http.MethodPut, "/api/v1/admin/settings", adminToken, `{"timezone":"UTC"}`); status != http.StatusOK {
		t.Fatalf("settings = %d %s", status, raw)
	}

	rows := auditRows(t, pool)
	wantActions := []string{"settings.save", "users.role", "entries.delete", "entries.publish", "entries.save", "entries.create"}
	if len(rows) != len(wantActions) {
		t.Fatalf("audit rows = %d, want %d: %+v", len(rows), len(wantActions), rows)
	}
	for i, want := range wantActions {
		if rows[i].Action != want {
			t.Errorf("row %d action = %q, want %q (all rows: %+v)", i, rows[i].Action, want, rows)
		}
	}
	createdRow := rows[len(rows)-1]
	if createdRow.ObjectID != created.Data.ID.String() || createdRow.ObjectName != title {
		t.Errorf("created object = %q/%q, want %s/%q", createdRow.ObjectID, createdRow.ObjectName, created.Data.ID, title)
	}
	if createdRow.Actor == nil || createdRow.Actor.Name != "Test" || createdRow.Via != audit.ViaAPIToken || createdRow.TokenName != "test" {
		t.Errorf("created actor/how = %+v %q %q", createdRow.Actor, createdRow.Via, createdRow.TokenName)
	}
	saveRow := rows[4]
	if saveRow.Changes != 2 {
		t.Errorf("draft save changes = %d, want 2", saveRow.Changes)
	}
	deleteRow := rows[2]
	if deleteRow.ObjectName != "Second save" {
		t.Errorf("deleted entry name = %q, want the name read before delete", deleteRow.ObjectName)
	}
	roleRow := rows[1]
	if roleRow.ObjectID != target.String() {
		t.Errorf("role object id = %q, want %s", roleRow.ObjectID, target)
	}

	store := auth.NewStore(pool)
	owner := testdb.User(t, pool, "administrator")
	auditOnly, _, err := store.IssueToken(t.Context(), owner, auth.Credential{}, auth.NewToken{Name: "audit only", Scopes: []string{"audit:read"}})
	if err != nil {
		t.Fatal(err)
	}
	before = count()
	if status, _ := request(t, app, http.MethodPost, "/api/v1/admin/entries", auditOnly, `{"type":"post","slug":"refused-write","lang":"en","title":"Refused"}`); status != http.StatusForbidden {
		t.Fatalf("scoped-out write = %d, want 403", status)
	}
	if n := count(); n != before {
		t.Fatalf("refused write rows = %d, want %d", n, before)
	}

	editorToken, _, err := store.CreateToken(t.Context(), testdb.User(t, pool, "editor"), "editor", nil)
	if err != nil {
		t.Fatal(err)
	}
	if status, _ := request(t, app, http.MethodGet, "/api/v1/admin/audit-log", editorToken, ""); status != http.StatusForbidden {
		t.Fatalf("editor audit list = %d, want 403", status)
	}
}

func auditRows(t *testing.T, pool *pgxpool.Pool) []audit.Row {
	t.Helper()
	rows, err := pool.Query(t.Context(), `SELECT a.id, u.id, u.name, a.token_name, a.via, a.action, a.object_kind, a.object_id, a.object_name, a.changes
		FROM audit_log a LEFT JOIN users u ON u.id = a.user_id ORDER BY a.created_at DESC, a.id ASC`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := []audit.Row{}
	for rows.Next() {
		var row audit.Row
		var actorID *uuid.UUID
		var actorName *string
		if err := rows.Scan(&row.ID, &actorID, &actorName, &row.TokenName, &row.Via, &row.Action, &row.ObjectKind, &row.ObjectID, &row.ObjectName, &row.Changes); err != nil {
			t.Fatal(err)
		}
		if actorID != nil {
			row.Actor = &audit.Person{ID: *actorID, Name: *actorName}
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestAuditLogFiltersCursorCSVAndScopedToken(t *testing.T) {
	app, pool := newApp(t)
	writer := testdb.User(t, pool, "administrator")
	for i, action := range []string{"entries.create", "entries.publish", "settings.save"} {
		in := audit.Input{UserID: writer, Via: audit.ViaAdmin, Action: action, ObjectKind: "entry", ObjectID: uuid.NewString(), ObjectName: fmt.Sprintf("=HYPERLINK(%d)", i)}
		if action == "settings.save" {
			in.ObjectKind, in.ObjectID, in.ObjectName = "setting", "", ""
		}
		if err := audit.NewStore(pool).Record(t.Context(), in); err != nil {
			t.Fatal(err)
		}
	}
	read := func(query string) auditListPage {
		t.Helper()
		status, raw := request(t, app, http.MethodGet, "/api/v1/admin/audit-log"+query, adminToken, "")
		if status != http.StatusOK {
			t.Fatalf("audit list %s = %d %s", query, status, raw)
		}
		var page auditListPage
		if err := json.Unmarshal(raw, &page); err != nil {
			t.Fatal(err)
		}
		return page
	}
	if page := read("?action=entries.publish&kind=entry"); len(page.Data) != 1 || page.Data[0].Action != "entries.publish" {
		t.Fatalf("action/kind filter rows = %+v", page.Data)
	}
	first := read("?limit=2")
	if len(first.Data) != 2 || first.NextCursor == "" {
		t.Fatalf("first page = %+v", first)
	}
	second := read("?limit=2&cursor=" + url.QueryEscape(first.NextCursor))
	if len(second.Data) != 1 || second.Data[0].ID == first.Data[0].ID || second.Data[0].ID == first.Data[1].ID {
		t.Fatalf("second page repeats or misses rows: first %+v second %+v", first, second)
	}
	item := first.Data[1].ObjectID
	if item == "" {
		t.Fatalf("first page's second row has no object id: %+v", first.Data)
	}
	if page := read("?item=" + item); len(page.Data) != 1 || page.Data[0].ObjectID != item {
		t.Fatalf("item filter rows = %+v, want item %s", page.Data, item)
	}
	if page := read("?user=" + writer.String()); len(page.Data) != 3 {
		t.Fatalf("person filter rows = %+v, want 3", page.Data)
	}
	if page := read("?user=" + uuid.NewString()); len(page.Data) != 0 {
		t.Fatalf("person filter for another person rows = %+v, want none", page.Data)
	}
	from := first.Data[1].CreatedAt.Format("2006-01-02T15:04:05.999999999Z07:00")
	if page := read("?from=" + url.QueryEscape(from)); len(page.Data) == 0 {
		t.Fatal("from filter returned no rows")
	}
	to := first.Data[1].CreatedAt.Format("2006-01-02T15:04:05.999999999Z07:00")
	if page := read("?to=" + url.QueryEscape(to)); len(page.Data) != 1 || page.Data[0].Action != "entries.create" {
		t.Fatalf("to filter rows = %+v, want only entries.create", page.Data)
	}

	status, raw := request(t, app, http.MethodGet, "/api/v1/admin/audit-log/export", adminToken, "")
	if status != http.StatusOK {
		t.Fatalf("csv = %d %s", status, raw)
	}
	text := string(raw)
	if !strings.Contains(text, "time,actor,impersonator,impersonated,via,token_id,token_name,action,object_kind,object_id,object_name,changes") {
		t.Fatalf("csv header missing: %q", text)
	}
	if !strings.Contains(text, ",'=HYPERLINK(1),") {
		t.Fatalf("csv runs a title as a formula: %q", text)
	}

	owner := testdb.User(t, pool, "administrator")
	store := auth.NewStore(pool)
	scoped, _, err := store.IssueToken(t.Context(), owner, auth.Credential{}, auth.NewToken{Name: "audit only", Scopes: []string{"audit:read"}})
	if err != nil {
		t.Fatalf("admin scoped audit token: %v", err)
	}
	if status, raw := request(t, app, http.MethodGet, "/api/v1/admin/audit-log", scoped, ""); status != http.StatusOK {
		t.Fatalf("scoped audit token = %d %s, want 200", status, raw)
	}
	if _, _, err := store.IssueToken(t.Context(), testdb.User(t, pool, "editor"), auth.Credential{}, auth.NewToken{Name: "audit only", Scopes: []string{"audit:read"}}); err == nil {
		t.Fatal("editor token accepted audit:read")
	}
}

func TestAuditLogMenuTermRedirectAndSavedViewWrites(t *testing.T) {
	app, pool := newApp(t)
	unique := strings.ReplaceAll(uuid.NewString(), "-", "")[:10]

	status, raw := request(t, app, http.MethodPut, "/api/v1/admin/menus/audit"+unique+"/en", adminToken, `{"name":"Audit menu","items":[]}`)
	if status != http.StatusOK {
		t.Fatalf("menu save = %d %s", status, raw)
	}
	var menu struct {
		Data struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &menu); err != nil {
		t.Fatal(err)
	}
	if status, raw := request(t, app, http.MethodDelete, "/api/v1/admin/menus/"+menu.Data.ID, adminToken, ""); status != http.StatusNoContent {
		t.Fatalf("menu delete = %d %s", status, raw)
	}

	termBody := `{"taxonomy":"tag","lang":"en","slug":"audit-term-` + unique + `","name":"Audit term"}`
	status, raw = request(t, app, http.MethodPost, "/api/v1/admin/terms", adminToken, termBody)
	if status != http.StatusCreated {
		t.Fatalf("term create = %d %s", status, raw)
	}
	var term struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &term); err != nil {
		t.Fatal(err)
	}
	if status, raw := request(t, app, http.MethodPut, "/api/v1/admin/terms/"+term.Data.ID, adminToken, termBody); status != http.StatusOK {
		t.Fatalf("term save = %d %s", status, raw)
	}
	if status, raw := request(t, app, http.MethodDelete, "/api/v1/admin/terms/"+term.Data.ID, adminToken, ""); status != http.StatusNoContent {
		t.Fatalf("term delete = %d %s", status, raw)
	}

	source := "/audit-old-" + unique + "/"
	redirectBody := `{"source_path":"` + source + `","target":"/audit-new/","status":301}`
	status, raw = request(t, app, http.MethodPost, "/api/v1/admin/redirects", adminToken, redirectBody)
	if status != http.StatusCreated {
		t.Fatalf("redirect create = %d %s", status, raw)
	}
	var redirect struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &redirect); err != nil {
		t.Fatal(err)
	}
	if status, raw := request(t, app, http.MethodPut, "/api/v1/admin/redirects/"+redirect.Data.ID, adminToken, redirectBody); status != http.StatusOK {
		t.Fatalf("redirect save = %d %s", status, raw)
	}
	if status, raw := request(t, app, http.MethodDelete, "/api/v1/admin/redirects/"+redirect.Data.ID, adminToken, ""); status != http.StatusNoContent {
		t.Fatalf("redirect delete = %d %s", status, raw)
	}

	view := createView(t, app, adminToken, `{"name":"Audit view","config":{"status":"draft"}}`)
	if status, raw := request(t, app, http.MethodPut, viewsPath+"/"+view.ID, adminToken, `{"name":"Audit view renamed"}`); status != http.StatusOK {
		t.Fatalf("view rename = %d %s", status, raw)
	}
	if status, raw := request(t, app, http.MethodPut, viewsPath+"/"+view.ID, adminToken, `{"name":"Audit view renamed","config":{"status":"published"}}`); status != http.StatusOK {
		t.Fatalf("view overwrite = %d %s", status, raw)
	}
	if status, raw := request(t, app, http.MethodPut, viewsPath+"/default", adminToken, `{"view_id":"`+view.ID+`"}`); status != http.StatusNoContent {
		t.Fatalf("view default = %d %s", status, raw)
	}
	if status, raw := request(t, app, http.MethodDelete, viewsPath+"/"+view.ID, adminToken, ""); status != http.StatusNoContent {
		t.Fatalf("view delete = %d %s", status, raw)
	}

	rows := auditRows(t, pool)
	byAction := map[string]audit.Row{}
	for _, row := range rows {
		byAction[row.Action] = row
	}
	for action, want := range map[string]struct {
		kind, id, name string
	}{
		"menus.save":       {"menu", menu.Data.ID, "Audit menu"},
		"menus.delete":     {"menu", menu.Data.ID, "Audit menu"},
		"terms.create":     {"term", term.Data.ID, "Audit term"},
		"terms.save":       {"term", term.Data.ID, "Audit term"},
		"terms.delete":     {"term", term.Data.ID, "Audit term"},
		"redirects.create": {"redirect", redirect.Data.ID, source},
		"redirects.save":   {"redirect", redirect.Data.ID, source},
		"redirects.delete": {"redirect", redirect.Data.ID, source},
		"views.create":     {"view", view.ID, "Audit view"},
		"views.rename":     {"view", view.ID, "Audit view renamed"},
		"views.overwrite":  {"view", view.ID, "Audit view renamed"},
		"views.default":    {"view", view.ID, "Audit view renamed"},
		"views.delete":     {"view", view.ID, "Audit view renamed"},
	} {
		row, ok := byAction[action]
		if !ok {
			t.Errorf("missing audit action %s; rows %+v", action, rows)
			continue
		}
		if row.ObjectKind != want.kind || row.ObjectID != want.id || row.ObjectName != want.name {
			t.Errorf("%s object = %s/%s/%q, want %s/%s/%q", action, row.ObjectKind, row.ObjectID, row.ObjectName, want.kind, want.id, want.name)
		}
	}
}

func TestAuditLogMediaWrites(t *testing.T) {
	app, pool, _ := mediaApp(t)
	token := roleToken(t, pool, "editor")
	status, raw := upload(t, app, token, "audit-image.png", pngBytes(t))
	if status != http.StatusCreated {
		t.Fatalf("upload = %d %s", status, raw)
	}
	var created struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &created); err != nil {
		t.Fatal(err)
	}
	if status, raw := request(t, app, http.MethodPatch, "/api/v1/admin/media/"+created.Data.ID, token, `{"alt":"Audit alt"}`); status != http.StatusOK {
		t.Fatalf("media save = %d %s", status, raw)
	}
	if status, raw := request(t, app, http.MethodDelete, "/api/v1/admin/media/"+created.Data.ID, token, ""); status != http.StatusNoContent {
		t.Fatalf("media delete = %d %s", status, raw)
	}
	rows := auditRows(t, pool)
	byAction := map[string]audit.Row{}
	for _, row := range rows {
		byAction[row.Action] = row
	}
	for _, action := range []string{"media.create", "media.save", "media.delete"} {
		row, ok := byAction[action]
		if !ok {
			t.Errorf("missing %s in %+v", action, rows)
			continue
		}
		if row.ObjectID != created.Data.ID || row.ObjectName != "audit-image.png" {
			t.Errorf("%s object = %s/%q, want %s/audit-image.png", action, row.ObjectID, row.ObjectName, created.Data.ID)
		}
	}
}

func TestAuditLogPeopleRolesWebhooksReleasesAndGlobals(t *testing.T) {
	app, pool := newApp(t)
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:10]

	// A person.
	status, raw := request(t, app, http.MethodPost, "/api/v1/admin/users", adminToken,
		`{"email":"audit-`+suffix+`@example.test","name":"Audit Person","role":"contributor"}`)
	if status != http.StatusCreated {
		t.Fatalf("user create = %d %s", status, raw)
	}
	var user struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &user); err != nil {
		t.Fatal(err)
	}
	if status, raw := request(t, app, http.MethodPatch, "/api/v1/admin/users/"+user.Data.ID, adminToken, `{"role":"editor"}`); status != http.StatusOK {
		t.Fatalf("user save = %d %s", status, raw)
	}
	if status, raw := request(t, app, http.MethodDelete, "/api/v1/admin/users/"+user.Data.ID, adminToken, ""); status != http.StatusNoContent {
		t.Fatalf("user delete = %d %s", status, raw)
	}

	// A custom role.
	status, raw = request(t, app, http.MethodPost, "/api/v1/admin/roles", adminToken,
		`{"label":"Audit Role `+suffix+`","description":"","capabilities":["entries:read"]}`)
	if status != http.StatusCreated {
		t.Fatalf("role create = %d %s", status, raw)
	}
	var role struct {
		Data struct {
			Key string `json:"key"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &role); err != nil {
		t.Fatal(err)
	}
	if status, raw := request(t, app, http.MethodPut, "/api/v1/admin/roles/"+role.Data.Key, adminToken,
		`{"label":"Audit Role Changed `+suffix+`","description":"","capabilities":["entries:read"]}`); status != http.StatusOK {
		t.Fatalf("role save = %d %s", status, raw)
	}
	if status, raw := request(t, app, http.MethodDelete, "/api/v1/admin/roles/"+role.Data.Key, adminToken, ""); status != http.StatusNoContent {
		t.Fatalf("role delete = %d %s", status, raw)
	}

	// A webhook endpoint.
	status, raw = request(t, app, http.MethodPost, "/api/v1/admin/webhooks", adminToken,
		`{"name":"Audit Hook","url":"https://hooks.example.test/`+suffix+`","events":["entry.published"]}`)
	if status != http.StatusCreated {
		t.Fatalf("webhook create = %d %s", status, raw)
	}
	var hook struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &hook); err != nil {
		t.Fatal(err)
	}
	if status, raw := request(t, app, http.MethodPut, "/api/v1/admin/webhooks/"+hook.Data.ID, adminToken,
		`{"name":"Audit Hook Changed","url":"https://hooks.example.test/`+suffix+`","events":["entry.published"],"languages":[]}`); status != http.StatusOK {
		t.Fatalf("webhook save = %d %s", status, raw)
	}
	if status, raw := request(t, app, http.MethodDelete, "/api/v1/admin/webhooks/"+hook.Data.ID, adminToken, ""); status != http.StatusNoContent {
		t.Fatalf("webhook delete = %d %s", status, raw)
	}

	// A release.
	status, raw = request(t, app, http.MethodPost, "/api/v1/admin/releases", adminToken, `{"name":"Audit Release"}`)
	if status != http.StatusCreated {
		t.Fatalf("release create = %d %s", status, raw)
	}
	var release struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &release); err != nil {
		t.Fatal(err)
	}
	if status, raw := request(t, app, http.MethodPatch, "/api/v1/admin/releases/"+release.Data.ID, adminToken, `{"name":"Audit Release Changed"}`); status != http.StatusOK {
		t.Fatalf("release save = %d %s", status, raw)
	}
	if status, raw := request(t, app, http.MethodDelete, "/api/v1/admin/releases/"+release.Data.ID, adminToken, ""); status != http.StatusNoContent {
		t.Fatalf("release delete = %d %s", status, raw)
	}

	// A personal API token.
	status, raw = request(t, app, http.MethodPost, "/api/v1/admin/tokens", adminToken, `{"name":"Audit Token"}`)
	if status != http.StatusCreated {
		t.Fatalf("token create = %d %s", status, raw)
	}
	var token struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &token); err != nil {
		t.Fatal(err)
	}
	if status, raw := request(t, app, http.MethodPatch, "/api/v1/admin/tokens/"+token.Data.ID, adminToken, `{"name":"Audit Token Changed"}`); status != http.StatusOK {
		t.Fatalf("token rename = %d %s", status, raw)
	}
	status, raw = request(t, app, http.MethodPost, "/api/v1/admin/tokens/"+token.Data.ID+"/rotate", adminToken, "")
	if status != http.StatusCreated {
		t.Fatalf("token rotate = %d %s", status, raw)
	}
	var rotated struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &rotated); err != nil {
		t.Fatal(err)
	}
	if status, raw := request(t, app, http.MethodDelete, "/api/v1/admin/tokens/"+rotated.Data.ID, adminToken, ""); status != http.StatusNoContent {
		t.Fatalf("token delete = %d %s", status, raw)
	}

	// A global field.
	globalKey := "audit_" + suffix
	globalBody := func(label string) string {
		return `{"key":"` + globalKey + `","label":"` + label + `","type":"text","values":{"en":"555 0100"}}`
	}
	status, raw = request(t, app, http.MethodPost, "/api/v1/admin/globals", adminToken, globalBody("Audit Global"))
	if status != http.StatusCreated {
		t.Fatalf("global create = %d %s", status, raw)
	}
	var global struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &global); err != nil {
		t.Fatal(err)
	}
	if status, raw := request(t, app, http.MethodPut, "/api/v1/admin/globals/"+global.Data.ID, adminToken, globalBody("Audit Global Changed")); status != http.StatusOK {
		t.Fatalf("global save = %d %s", status, raw)
	}
	if status, raw := request(t, app, http.MethodDelete, "/api/v1/admin/globals/"+global.Data.ID, adminToken, ""); status != http.StatusNoContent {
		t.Fatalf("global delete = %d %s", status, raw)
	}

	rows := auditRows(t, pool)
	byAction := map[string]audit.Row{}
	for _, row := range rows {
		byAction[row.Action] = row
	}
	checks := []struct {
		action, id, name string
	}{
		{"users.create", user.Data.ID, "Audit Person"},
		{"users.save", user.Data.ID, "Audit Person"},
		{"users.delete", user.Data.ID, "Audit Person"},
		{"roles.create", role.Data.Key, "Audit Role " + suffix},
		{"roles.save", role.Data.Key, "Audit Role Changed " + suffix},
		{"roles.delete", role.Data.Key, "Audit Role Changed " + suffix},
		{"webhooks.create", hook.Data.ID, "Audit Hook"},
		{"webhooks.save", hook.Data.ID, "Audit Hook Changed"},
		{"webhooks.delete", hook.Data.ID, "Audit Hook Changed"},
		{"releases.create", release.Data.ID, "Audit Release"},
		{"releases.save", release.Data.ID, "Audit Release Changed"},
		{"releases.delete", release.Data.ID, "Audit Release Changed"},
		{"globals.create", global.Data.ID, "Audit Global"},
		{"globals.save", global.Data.ID, "Audit Global Changed"},
		{"globals.delete", global.Data.ID, "Audit Global Changed"},
		{"tokens.create", token.Data.ID, "Audit Token"},
		{"tokens.rename", token.Data.ID, "Audit Token Changed"},
		{"tokens.rotate", rotated.Data.ID, "Audit Token Changed"},
		{"tokens.delete", rotated.Data.ID, "Audit Token Changed"},
	}
	for _, check := range checks {
		row, ok := byAction[check.action]
		if !ok {
			t.Errorf("missing %s in %+v", check.action, rows)
			continue
		}
		if row.ObjectID != check.id || row.ObjectName != check.name {
			t.Errorf("%s object = %s/%q, want %s/%q", check.action, row.ObjectID, row.ObjectName, check.id, check.name)
		}
	}
}

func TestAuditLogNamesThePersonBehindImpersonation(t *testing.T) {
	app, pool := newApp(t)
	personWithPassword(t, pool, "admin@example.test")
	personWithPassword(t, pool, "editor@example.test")
	if _, err := pool.Exec(t.Context(), `UPDATE users SET role = 'administrator', name = 'Audit Administrator' WHERE email = 'admin@example.test'`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE users SET name = 'Audit Editor' WHERE email = 'editor@example.test'`); err != nil {
		t.Fatal(err)
	}
	store := auth.NewStore(pool)
	admin, err := store.UserByEmail(t.Context(), "admin@example.test")
	if err != nil {
		t.Fatal(err)
	}
	editor, err := store.UserByEmail(t.Context(), "editor@example.test")
	if err != nil {
		t.Fatal(err)
	}
	cookie := sessionCookie(t, login(t, app, "admin@example.test", sessionPassword)).Value
	if r := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/users/"+editor.ID.String()+"/impersonate", cookie, true, `{"reason":"audit"}`); r.StatusCode != http.StatusCreated {
		t.Fatalf("start impersonation = %d", r.StatusCode)
	}
	if r := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/entries", cookie, true, `{"type":"post","slug":"audit-impersonated","lang":"en","title":"Impersonated write"}`); r.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(r.Body)
		t.Fatalf("impersonated create = %d %s", r.StatusCode, body)
	}

	var userID, impersonatorID uuid.UUID
	if err := pool.QueryRow(t.Context(), `SELECT user_id, impersonator_id FROM audit_log WHERE action = 'entries.create'`).Scan(&userID, &impersonatorID); err != nil {
		t.Fatal(err)
	}
	if userID != editor.ID || impersonatorID != admin.ID {
		t.Fatalf("impersonation row = user %s impersonator %s, want %s/%s", userID, impersonatorID, editor.ID, admin.ID)
	}
	status, raw := request(t, app, http.MethodGet, "/api/v1/admin/audit-log?action=entries.create", adminToken, "")
	if status != http.StatusOK {
		t.Fatalf("impersonation audit list = %d %s", status, raw)
	}
	var page auditListPage
	if err := json.Unmarshal(raw, &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Data) != 1 || page.Data[0].Actor == nil || page.Data[0].Impersonator == nil ||
		page.Data[0].Actor.Name != "Audit Editor" || page.Data[0].Impersonator.Name != "Audit Administrator" {
		t.Fatalf("impersonation names = %+v, want Audit Editor behind Audit Administrator", page.Data)
	}
}

func TestAuditLogKeepsNoRequestBodyValueButTheItemName(t *testing.T) {
	app, pool := newApp(t)
	secret := "audit-secret-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	body := `{"type":"post","slug":"` + secret + `","lang":"en","title":"Audit body privacy","body":[{"_type":"block","_key":"a","style":"normal","children":[{"_type":"span","text":"` + secret + `","marks":[]}],"markDefs":[]}]}`
	if status, raw := request(t, app, http.MethodPost, "/api/v1/admin/entries", adminToken, body); status != http.StatusCreated {
		t.Fatalf("create = %d %s", status, raw)
	}
	var count int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM audit_log
		WHERE token_name ILIKE '%'||$1||'%' OR action ILIKE '%'||$1||'%' OR object_kind ILIKE '%'||$1||'%'
		OR object_id ILIKE '%'||$1||'%' OR object_name ILIKE '%'||$1||'%'`, secret).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("audit rows holding the request-only value = %d, want 0", count)
	}
	var name string
	if err := pool.QueryRow(t.Context(), `SELECT object_name FROM audit_log WHERE action = 'entries.create'`).Scan(&name); err != nil {
		t.Fatal(err)
	}
	if name != "Audit body privacy" {
		t.Fatalf("object name = %q, want only the item's name", name)
	}
}

func TestAuditLogBulkActionIsOneRowWithTheChangedCount(t *testing.T) {
	app, pool := newApp(t)
	ids := make([]string, 2)
	for i := range ids {
		slug := fmt.Sprintf("audit-bulk-%d-%s", i, strings.ReplaceAll(uuid.NewString(), "-", "")[:8])
		status, raw := request(t, app, http.MethodPost, "/api/v1/admin/entries", adminToken,
			`{"type":"post","slug":"`+slug+`","lang":"en","title":"Bulk `+slug+`"}`)
		if status != http.StatusCreated {
			t.Fatalf("create %d = %d %s", i, status, raw)
		}
		var created struct {
			Data struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		if err := json.Unmarshal(raw, &created); err != nil {
			t.Fatal(err)
		}
		ids[i] = created.Data.ID
	}
	body := `{"action":"status","status":"published","ids":["` + ids[0] + `","` + ids[1] + `"]}`
	if status, raw := request(t, app, http.MethodPost, "/api/v1/admin/entries/bulk", adminToken, body); status != http.StatusOK {
		t.Fatalf("bulk = %d %s", status, raw)
	}
	var rows int
	var changes int
	if err := pool.QueryRow(t.Context(), `SELECT count(*), coalesce(max(changes), 0) FROM audit_log WHERE action = 'entries.bulk_publish'`).Scan(&rows, &changes); err != nil {
		t.Fatal(err)
	}
	if rows != 1 || changes != 2 {
		t.Fatalf("bulk audit rows/changes = %d/%d, want one row with 2", rows, changes)
	}
}
