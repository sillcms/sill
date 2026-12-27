package httpapi_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/audit"
	"gocms/api/internal/auth"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/testdb"
)

func auditActions(t *testing.T, pool *pgxpool.Pool) []string {
	t.Helper()
	var actions []string
	for _, row := range auditRows(t, pool) {
		actions = append(actions, row.Action)
	}
	slices.Reverse(actions)
	return actions
}

func TestAuditLogRecordsAPersonWhoDeletesTheirAccount(t *testing.T) {
	app, pool := newApp(t)
	personWithPassword(t, pool, "leaver@example.test")
	leaver, err := auth.NewStore(pool).UserByEmail(t.Context(), "leaver@example.test")
	if err != nil {
		t.Fatal(err)
	}
	cookie := sessionCookie(t, login(t, app, "leaver@example.test", sessionPassword)).Value
	if r := cookieRequest(t, app, http.MethodDelete, "/api/v1/admin/session/account", cookie, true, `{"current_password":"`+sessionPassword+`"}`); r.StatusCode != http.StatusNoContent {
		t.Fatalf("delete account = %d, want 204", r.StatusCode)
	}
	rows := auditRows(t, pool)
	if len(rows) != 1 || rows[0].Action != "users.account_delete" || rows[0].ObjectID != leaver.ID.String() || rows[0].ObjectName != "Person" || rows[0].Actor != nil {
		t.Fatalf("rows = %+v, want one users.account_delete of %s without an actor", rows, leaver.ID)
	}
}

func TestAuditLogHidesPeopleFromAReaderWhoMayNotSeeThem(t *testing.T) {
	app, pool := newApp(t)
	target := testdb.User(t, pool, "contributor")
	if _, err := pool.Exec(t.Context(), `UPDATE users SET name = 'Dana Hidden' WHERE id = $1`, target); err != nil {
		t.Fatal(err)
	}
	if status, raw := request(t, app, http.MethodPut, "/api/v1/admin/users/"+target.String()+"/role", adminToken, `{"role":"editor"}`); status != http.StatusOK {
		t.Fatalf("role = %d %s", status, raw)
	}
	auditOnly, _, err := auth.NewStore(pool).IssueToken(t.Context(), testdb.User(t, pool, "administrator"), auth.Credential{},
		auth.NewToken{Name: "audit only", Scopes: []string{"audit:read"}})
	if err != nil {
		t.Fatal(err)
	}
	if status, raw := request(t, app, http.MethodPost, "/api/v1/admin/entries", adminToken, `{"type":"post","slug":"unpublished","lang":"en","title":"Dana Hidden draft"}`); status != http.StatusCreated {
		t.Fatalf("create = %d %s", status, raw)
	}
	for _, reader := range []struct {
		name, token string
		sees        bool
	}{{"audit only", auditOnly, false}, {"administrator", adminToken, true}} {
		for _, path := range []string{"/api/v1/admin/audit-log", "/api/v1/admin/audit-log/export"} {
			status, raw := request(t, app, http.MethodGet, path, reader.token, "")
			if status != http.StatusOK || !strings.Contains(string(raw), target.String()) {
				t.Fatalf("%s: %s = %d %s, want the row", reader.name, path, status, raw)
			}
			if got := strings.Contains(string(raw), "Dana Hidden"); got != reader.sees {
				t.Errorf("%s: %s names the person or their draft = %v, want %v: %s", reader.name, path, got, reader.sees, raw)
			}
		}
		// The filter must not tell a name that the rows keep back.
		_, raw := request(t, app, http.MethodGet, "/api/v1/admin/audit-log?item="+url.QueryEscape("dana hid"), reader.token, "")
		var page auditListPage
		if err := json.Unmarshal(raw, &page); err != nil {
			t.Fatal(err)
		}
		if got := len(page.Data) == 2; got != reader.sees || !got && len(page.Data) != 0 {
			t.Errorf("%s: rows for the name = %+v, want found %v", reader.name, page.Data, reader.sees)
		}
	}
}

func TestAuditLogRecordsARepeatedCreateOnce(t *testing.T) {
	app, pool := newApp(t)
	for i := range 2 {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/entries", strings.NewReader(`{"type":"post","slug":"once","lang":"en","title":"Once"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+adminToken)
		req.Header.Set("Idempotency-Key", "audit-once")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("create %d = %d, want 201", i, resp.StatusCode)
		}
	}
	if got := auditActions(t, pool); !slices.Equal(got, []string{"entries.create"}) {
		t.Fatalf("actions = %v, want one entries.create", got)
	}
}

func TestAuditLogNamesTheReviewThreadItself(t *testing.T) {
	app, pool := newApp(t)
	id := func(method, path, body string, want int) string {
		t.Helper()
		status, raw := request(t, app, method, path, adminToken, body)
		if status != want {
			t.Fatalf("%s %s = %d %s, want %d", method, path, status, raw, want)
		}
		var out struct {
			Data struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		return out.Data.ID
	}
	entry := "/api/v1/admin/entries/" + id(http.MethodPost, "/api/v1/admin/entries", `{"type":"post","slug":"threads","lang":"en","title":"Threads"}`, http.StatusCreated)
	thread := id(http.MethodPost, entry+"/review/threads", `{"anchor":{"block_id":"a","quote":"Threads","start":0,"end":7},"body":"Look here"}`, http.StatusCreated)
	id(http.MethodPost, entry+"/review/threads/"+thread+"/resolve", "", http.StatusOK)
	var got []string
	for _, row := range auditRows(t, pool) {
		if row.ObjectKind == "review_thread" && row.ObjectID == thread {
			got = append(got, row.Action)
		}
	}
	if want := []string{"entries.review_thread_resolve", "entries.review_thread_create"}; !slices.Equal(got, want) {
		t.Fatalf("actions of the thread = %v, want %v", got, want)
	}
}

func TestAuditLogLeavesOutClearingTheDefaultView(t *testing.T) {
	app, pool := newApp(t)
	if status, raw := request(t, app, http.MethodPut, viewsPath+"/default", adminToken, `{"view_id":null}`); status != http.StatusNoContent {
		t.Fatalf("clear default = %d %s", status, raw)
	}
	if got := auditActions(t, pool); len(got) != 0 {
		t.Fatalf("actions = %v, want none", got)
	}
}

// The two-step and passkey routes are registered outside the admin group.
func TestAuditLogRecordsTwoStepChanges(t *testing.T) {
	app, pool := newApp(t, func(d *httpapi.Deps) {
		d.TwoFactorEnabled = true
		if err := d.Auth.ConfigureTwoFactor("test-only two-factor key", "Test CMS"); err != nil {
			t.Fatalf("configure two-factor: %v", err)
		}
	})
	personWithPassword(t, pool, "twostep@example.test")
	person, err := auth.NewStore(pool).UserByEmail(t.Context(), "twostep@example.test")
	if err != nil {
		t.Fatal(err)
	}
	cookie := sessionCookie(t, login(t, app, "twostep@example.test", sessionPassword)).Value
	resp := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/security/two-factor", cookie, true, `{"password":"`+sessionPassword+`"}`)
	var enrollment struct {
		Data struct {
			URI string `json:"uri"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&enrollment); err != nil {
		t.Fatal(err)
	}
	// Until the code is confirmed nothing is on.
	if got := auditActions(t, pool); len(got) != 0 {
		t.Fatalf("actions after the first step = %v, want none", got)
	}
	code := testTOTPCode(t, enrollmentSecretFromURI(t, enrollment.Data.URI))
	if r := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/security/two-factor/verify", cookie, true, `{"code":"`+code+`"}`); r.StatusCode != http.StatusNoContent {
		t.Fatalf("complete enrollment = %d, want 204", r.StatusCode)
	}
	rows := auditRows(t, pool)
	if len(rows) != 1 || rows[0].Action != "users.two_factor_enable" || rows[0].Actor == nil || rows[0].Actor.ID != person.ID || rows[0].ObjectID != person.ID.String() || rows[0].Via != audit.ViaAdmin {
		t.Fatalf("rows = %+v, want one users.two_factor_enable by and of %s", rows, person.ID)
	}
}

func TestAuditLogNamesAnInviteByItsID(t *testing.T) {
	app, pool := newApp(t)
	status, raw := request(t, app, http.MethodPost, "/api/v1/admin/invites", adminToken, `{"email":"new@example.test","role":"editor","send_email":false}`)
	if status != http.StatusCreated {
		t.Fatalf("invite = %d %s", status, raw)
	}
	rows := auditRows(t, pool)
	if len(rows) != 1 || rows[0].Action != "invites.create" || rows[0].ObjectName != "" {
		t.Fatalf("rows = %+v, want one invites.create without the email address", rows)
	}
	if _, err := uuid.Parse(rows[0].ObjectID); err != nil {
		t.Fatalf("invite id = %q: %v", rows[0].ObjectID, err)
	}
}

func TestAuditLogSaysWhichSettingChangedAndWhatABulkActionDid(t *testing.T) {
	app, pool := newApp(t)
	status, raw := request(t, app, http.MethodPost, "/api/v1/admin/entries", adminToken, `{"type":"post","slug":"bulk","lang":"en","title":"Bulk"}`)
	var created struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &created); err != nil || status != http.StatusCreated {
		t.Fatalf("create = %d %s: %v", status, raw, err)
	}
	if status, raw := request(t, app, http.MethodPost, "/api/v1/admin/entries/bulk", adminToken, `{"action":"status","status":"trash","ids":["`+created.Data.ID+`"]}`); status != http.StatusOK {
		t.Fatalf("bulk = %d %s", status, raw)
	}
	if status, raw := request(t, app, http.MethodPut, "/api/v1/admin/settings", adminToken, `{"timezone":"UTC"}`); status != http.StatusOK {
		t.Fatalf("settings = %d %s", status, raw)
	}
	if status, raw := request(t, app, http.MethodPut, "/api/v1/admin/security/password-policy", adminToken, `{"min_length":16}`); status != http.StatusOK {
		t.Fatalf("password policy = %d %s", status, raw)
	}
	var got []string
	for _, row := range auditRows(t, pool) {
		if row.Action != "entries.create" {
			got = append(got, row.Action+" "+row.ObjectID)
		}
	}
	if want := []string{"settings.save password-policy", "settings.save site", "entries.bulk_trash "}; !slices.Equal(got, want) {
		t.Fatalf("rows = %q, want %q", got, want)
	}
}

func TestAuditLogStoresAnIDInItsNormalForm(t *testing.T) {
	app, pool := newApp(t)
	id := testdb.User(t, pool, "editor").String()
	if status, raw := request(t, app, http.MethodDelete, "/api/v1/admin/users/"+strings.ReplaceAll(id, "-", "")+"/tokens", adminToken, ""); status != http.StatusNoContent && status != http.StatusOK {
		t.Fatalf("revoke = %d %s", status, raw)
	}
	rows := auditRows(t, pool)
	if len(rows) != 1 || rows[0].ObjectID != id {
		t.Fatalf("rows = %+v, want one about %s", rows, id)
	}
}

func createEntry(t *testing.T, app *fiber.App, slug string) string {
	t.Helper()
	status, raw := request(t, app, http.MethodPost, "/api/v1/admin/entries", adminToken, `{"type":"post","slug":"`+slug+`","lang":"en","title":"First"}`)
	var created struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &created); err != nil || status != http.StatusCreated {
		t.Fatalf("create = %d %s: %v", status, raw, err)
	}
	return created.Data.ID
}

func TestSavesBeforeAndAfterAPublicationAreTwoRows(t *testing.T) {
	app, pool := newApp(t)
	id, other := createEntry(t, app, "saved-twice"), createEntry(t, app, "another")
	must := func(method, path, body string) {
		t.Helper()
		var version int
		if err := pool.QueryRow(t.Context(), `SELECT version FROM entries WHERE id = $1`, id).Scan(&version); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(method, "/api/v1/admin/entries"+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+adminToken)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("If-Match", fmt.Sprintf(`"%d"`, version))
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s %s = %d", method, path, resp.StatusCode)
		}
	}
	save := func(title string) {
		t.Helper()
		must(http.MethodPut, "/"+id, `{"type":"post","slug":"saved-twice","lang":"en","title":"`+title+`"}`)
	}
	save("Unpublished")
	// A bulk change of another entry leaves this draft's row open.
	must(http.MethodPost, "/bulk", `{"action":"status","status":"draft","ids":["`+other+`"]}`)
	save("Unpublished 2")
	must(http.MethodPost, "/"+id+"/status", `{"status":"published"}`)
	save("Change 1")
	save("Change 1 again")
	must(http.MethodPost, "/"+id+"/draft/publish", `{}`)
	save("Change 2")
	must(http.MethodPost, "/bulk", `{"action":"status","status":"draft","ids":["`+id+`"]}`)
	save("Taken off")
	must(http.MethodPost, "/"+id+"/status", `{"status":"published"}`)
	must(http.MethodPost, "/"+id+"/status", `{"status":"draft"}`)
	save("Taken off again")
	var got []string
	for _, row := range auditRows(t, pool) {
		if row.Action == "entries.save" {
			got = append(got, fmt.Sprintf("%s x%d", row.ObjectName, row.Changes))
		}
	}
	if want := []string{"Taken off again x1", "Taken off x1", "Change 2 x1", "Change 1 again x2", "Unpublished 2 x2"}; !slices.Equal(got, want) {
		t.Fatalf("saves = %q, want %q", got, want)
	}
}

func TestAuditLogNamesTheEntryThatWasDeleted(t *testing.T) {
	app, pool := newApp(t)
	id := createEntry(t, app, "renamed")
	err := testdb.ChangeDuring(t, pool, func() error {
		if status, raw := request(t, app, http.MethodDelete, "/api/v1/admin/entries/"+id, adminToken, ""); status != http.StatusNoContent {
			return fmt.Errorf("delete = %d %s", status, raw)
		}
		return nil
	}, `UPDATE entries SET title = 'Renamed meanwhile' WHERE id = $1`, id)
	if err != nil {
		t.Fatal(err)
	}
	if rows := auditRows(t, pool); rows[0].Action != "entries.delete" || rows[0].ObjectName != "Renamed meanwhile" {
		t.Fatalf("row = %+v, want the name of the entry that was deleted", rows[0])
	}
}

func TestRevokingAnAppKeepsItsID(t *testing.T) {
	app, pool := newApp(t)
	personWithPassword(t, pool, "oauth-hex@example.test")
	cookie := sessionCookie(t, login(t, app, "oauth-hex@example.test", sessionPassword))
	clientID := strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := pool.Exec(t.Context(), `INSERT INTO oauth_clients (client_id, name, redirect_uris) VALUES ($1, 'Hex', '{https://agent.example/callback}')`, clientID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO oauth_refresh_tokens (token_hash, client_id, user_id, scopes, family_id, expires_at)
		SELECT '\x00', $1, id, '{entries:read}', gen_random_uuid(), now() + interval '1 day' FROM users WHERE email = 'oauth-hex@example.test'`, clientID); err != nil {
		t.Fatal(err)
	}
	resp, body := browserRequest(t, app, http.MethodDelete, "/api/v1/admin/oauth/grants/"+clientID, "", cookie)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("revoke = %d %s", resp.StatusCode, body)
	}
	if rows := auditRows(t, pool); len(rows) != 1 || rows[0].ObjectID != clientID {
		t.Fatalf("rows = %+v, want one about %s", rows, clientID)
	}
}

func TestAuditLogLeavesOutAPersonsOwnPreferences(t *testing.T) {
	app, pool := newApp(t)
	for _, method := range []string{http.MethodPut, http.MethodPatch} {
		if status, raw := request(t, app, method, "/api/v1/admin/me/preferences", adminToken, `{"editor_focus_mode":true}`); status != http.StatusOK {
			t.Fatalf("%s = %d %s", method, status, raw)
		}
	}
	if rows := auditRows(t, pool); len(rows) != 0 {
		t.Fatalf("rows = %+v, want none", rows)
	}
}
