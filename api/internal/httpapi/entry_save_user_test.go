package httpapi_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/testdb"
)

// A save names the user who typed it, and the server takes it only while that
// user is the one signed in.
func TestEntrySaveIsRefusedForAnotherUser(t *testing.T) {
	app, pool := newApp(t)
	ctx := t.Context()
	personWithPassword(t, pool, "admin@example.test")
	personWithPassword(t, pool, "editor@example.test")
	if _, err := pool.Exec(ctx, `UPDATE users SET role = 'administrator' WHERE email = 'admin@example.test'`); err != nil {
		t.Fatal(err)
	}
	store := auth.NewStore(pool)
	admin, err := store.UserByEmail(ctx, "admin@example.test")
	if err != nil {
		t.Fatal(err)
	}
	editor, err := store.UserByEmail(ctx, "editor@example.test")
	if err != nil {
		t.Fatal(err)
	}
	adminCookie := sessionCookie(t, login(t, app, "admin@example.test", sessionPassword)).Value
	editorCookie := sessionCookie(t, login(t, app, "editor@example.test", sessionPassword)).Value
	entries := content.NewStore(pool, &testdb.Notifier{})
	e, err := entries.Create(ctx, content.Input{Type: "page", Slug: "typed-" + uuid.NewString()[:8], Lang: "en", Title: "Before"}, &editor)
	if err != nil {
		t.Fatal(err)
	}
	version := e.Version

	save := func(cookie, query, typedBy, title string) (int, string) {
		t.Helper()
		body := `{"type":"page","slug":"` + e.Slug + `","lang":"en","title":"` + title + `"}`
		req := httptest.NewRequest(http.MethodPut, "/api/v1/admin/entries/"+e.ID.String()+query, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(auth.CSRFHeader, "1")
		req.Header.Set("If-Match", fmt.Sprintf(`"%d"`, version))
		if typedBy != "" {
			req.Header.Set("X-CMS-User", typedBy)
		}
		req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: cookie})
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode == http.StatusOK {
			var saved struct {
				Data content.Entry `json:"data"`
			}
			if err := json.Unmarshal(raw, &saved); err != nil {
				t.Fatal(err)
			}
			version = saved.Data.Version
		}
		return resp.StatusCode, string(raw)
	}
	refused := func(name, cookie, query, typedBy string) {
		t.Helper()
		status, body := save(cookie, query, typedBy, "Typed by someone else")
		if status != http.StatusConflict || !strings.Contains(body, `"code":"user_changed"`) {
			t.Fatalf("%s = %d %s, want 409 user_changed", name, status, body)
		}
		stored, err := entries.Get(ctx, e.ID)
		if err != nil {
			t.Fatal(err)
		}
		if stored.Version != version || stored.Title == "Typed by someone else" {
			t.Fatalf("%s changed the entry: %+v", name, stored)
		}
	}
	accepted := func(name, cookie, typedBy string) {
		t.Helper()
		if status, body := save(cookie, "", typedBy, name); status != http.StatusOK {
			t.Fatalf("%s = %d %s, want 200", name, status, body)
		}
	}

	refused("an autosave typed by the editor, sent as the administrator", adminCookie, "?autosave=1", editor.ID.String())
	refused("a save typed by the editor, sent as the administrator", adminCookie, "", editor.ID.String())
	refused("a value that names nobody", editorCookie, "", "someone")
	accepted("typed and sent by the editor", editorCookie, editor.ID.String())
	accepted("no user named", editorCookie, "")

	// A new entry with required fields is typed before it exists.
	create := func(typedBy string) (int, string) {
		t.Helper()
		body := `{"type":"page","slug":"new-` + uuid.NewString()[:8] + `","lang":"en","title":"Typed"}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/entries", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(auth.CSRFHeader, "1")
		req.Header.Set("X-CMS-User", typedBy)
		req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: adminCookie})
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, string(raw)
	}
	if status, body := create(editor.ID.String()); status != http.StatusConflict || !strings.Contains(body, `"code":"user_changed"`) {
		t.Fatalf("an entry typed by the editor, created as the administrator = %d %s, want 409 user_changed", status, body)
	}
	if status, body := create(admin.ID.String()); status != http.StatusCreated {
		t.Fatalf("an entry typed and created by the administrator = %d %s, want 201", status, body)
	}

	// The quick edit writes an entry's terms in a second request.
	saveTerms := func(typedBy string) int {
		t.Helper()
		req := httptest.NewRequest(http.MethodPut, "/api/v1/admin/entries/"+e.ID.String()+"/terms", strings.NewReader(`{"term_ids":[]}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(auth.CSRFHeader, "1")
		req.Header.Set("X-CMS-User", typedBy)
		req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: adminCookie})
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		return resp.StatusCode
	}
	if status := saveTerms(editor.ID.String()); status != http.StatusConflict {
		t.Fatalf("terms typed by the editor, sent as the administrator = %d, want 409", status)
	}
	if status := saveTerms(admin.ID.String()); status != http.StatusOK {
		t.Fatalf("terms typed and sent by the administrator = %d, want 200", status)
	}

	// Text typed while viewing as the editor is the administrator's, not the editor's.
	r := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/users/"+editor.ID.String()+"/impersonate", adminCookie, true, `{"reason":"look"}`)
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("start = %d, want 201", r.StatusCode)
	}
	viewing := editor.ID.String() + "/" + admin.ID.String()
	refused("typed while viewing as the editor, sent as the editor", editorCookie, "", viewing)
	refused("typed by the editor, sent while viewing as them", adminCookie, "", editor.ID.String())
	accepted("typed and sent while viewing as the editor", adminCookie, viewing)
	if r := cookieRequest(t, app, http.MethodDelete, "/api/v1/admin/impersonation", adminCookie, true, ""); r.StatusCode != http.StatusOK {
		t.Fatalf("exit = %d, want 200", r.StatusCode)
	}
	refused("typed while viewing as the editor, sent after leaving", adminCookie, "", viewing)
	accepted("typed and sent by the administrator", adminCookie, admin.ID.String())
}

// The check covers every write under the admin API, whichever route it takes.
func TestEveryAdminWriteIsRefusedForAnotherUser(t *testing.T) {
	app, pool := passkeyApp(t)
	ctx := t.Context()
	personWithPassword(t, pool, "admin@example.test")
	personWithPassword(t, pool, "editor@example.test")
	if _, err := pool.Exec(ctx, `UPDATE users SET role = 'administrator' WHERE email = 'admin@example.test'`); err != nil {
		t.Fatal(err)
	}
	store := auth.NewStore(pool)
	admin, err := store.UserByEmail(ctx, "admin@example.test")
	if err != nil {
		t.Fatal(err)
	}
	editor, err := store.UserByEmail(ctx, "editor@example.test")
	if err != nil {
		t.Fatal(err)
	}
	cookie := sessionCookie(t, login(t, app, "admin@example.test", sessionPassword)).Value
	send := func(method, path, body, typedBy string) (int, string) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(auth.CSRFHeader, "1")
		if typedBy != "" {
			req.Header.Set("X-CMS-User", typedBy)
		}
		req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: cookie})
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, string(readResponseBody(t, resp))
	}
	const base = "/api/v1/admin"
	nobody := "/" + uuid.NewString()
	for _, tc := range []struct {
		method, path, body string
		status             int
	}{
		{http.MethodPost, "/terms", `{"taxonomy":"tag","lang":"en","name":"Typed","slug":"typed"}`, http.StatusCreated},
		{http.MethodPatch, "/me/preferences", `{}`, http.StatusOK},
		{http.MethodDelete, "/entries" + nobody, ``, http.StatusNotFound},
		{http.MethodPatch, "/users" + nobody, `{"role":"editor"}`, http.StatusNotFound},
		{http.MethodPost, "/security/two-factor", `{"password":"wrong"}`, http.StatusUnauthorized},
		{http.MethodPatch, "/security/passkeys" + nobody, `{"name":"Key"}`, http.StatusNotFound},
	} {
		if status, body := send(tc.method, base+tc.path, tc.body, editor.ID.String()); status != http.StatusConflict || !strings.Contains(body, `"code":"user_changed"`) {
			t.Errorf("%s %s typed by the editor, sent as the administrator = %d %s, want 409 user_changed", tc.method, tc.path, status, body)
		}
		if status, body := send(tc.method, base+tc.path, tc.body, admin.ID.String()); status != tc.status {
			t.Errorf("%s %s typed and sent by the administrator = %d %s, want %d", tc.method, tc.path, status, body, tc.status)
		}
		if status, body := send(tc.method, base+tc.path, tc.body, ""); strings.Contains(body, "user_changed") {
			t.Errorf("%s %s without the header = %d %s, want it not checked", tc.method, tc.path, status, body)
		}
	}
	if status, body := send(http.MethodDelete, base+"/session", "", editor.ID.String()); status != http.StatusNoContent {
		t.Errorf("sign out from the editor's page = %d %s, want 204", status, body)
	}
}
