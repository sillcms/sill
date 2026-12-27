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
	"gocms/api/internal/httpapi"
	"gocms/api/internal/testdb"
)

// TestImpersonationFlow walks the acceptance checks of
// https://github.com/sillcms/sill/issues/691 through the API.
func TestImpersonationFlow(t *testing.T) {
	app, pool := newApp(t, func(d *httpapi.Deps) { d.PasskeysEnabled = true })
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
	historyBefore, err := store.ListLoginHistory(ctx, editor.ID, auth.LoginHistoryFilter{}, 100, 0)
	if err != nil {
		t.Fatal(err)
	}
	start := "/api/v1/admin/users/" + editor.ID.String() + "/impersonate"

	// Check 6: an editor may not start one, and neither may an administrator's token.
	if r := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/users/"+admin.ID.String()+"/impersonate", editorCookie, true, `{"reason":"x"}`); r.StatusCode != http.StatusForbidden {
		t.Fatalf("editor start = %d, want 403", r.StatusCode)
	}
	if status, _ := request(t, app, http.MethodPost, start, adminToken, `{"reason":"x"}`); status != http.StatusForbidden {
		t.Fatalf("token start = %d, want 403", status)
	}
	if status, _ := request(t, app, http.MethodGet, "/api/v1/admin/impersonations", adminToken, ""); status != http.StatusForbidden {
		t.Fatalf("token list = %d, want 403", status)
	}

	// Check 1: a reason is required.
	if r := cookieRequest(t, app, http.MethodPost, start, adminCookie, true, `{"reason":"  "}`); r.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("start without reason = %d, want 422", r.StatusCode)
	}
	if r := cookieRequest(t, app, http.MethodPost, start, adminCookie, true, `{"reason":"reproduce #691"}`); r.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(r.Body)
		t.Fatalf("start = %d %s, want 201", r.StatusCode, body)
	}
	me := cookieRequest(t, app, http.MethodGet, "/api/v1/admin/session", adminCookie, false, "")
	var session struct {
		Data struct {
			ID            uuid.UUID           `json:"id"`
			Capabilities  []auth.Capability   `json:"capabilities"`
			Impersonation *auth.Impersonation `json:"impersonation"`
		} `json:"data"`
	}
	if err := json.NewDecoder(me.Body).Decode(&session); err != nil {
		t.Fatal(err)
	}
	if session.Data.ID != editor.ID || session.Data.Impersonation == nil || session.Data.Impersonation.Reason != "reproduce #691" {
		t.Fatalf("session while viewing as = %+v, want the editor with the impersonation", session.Data)
	}

	// Check 2: the editor's permissions apply.
	if r := cookieRequest(t, app, http.MethodGet, "/api/v1/admin/settings", adminCookie, false, ""); r.StatusCode != http.StatusForbidden {
		t.Fatalf("settings while viewing as = %d, want 403", r.StatusCode)
	}

	// Check 5 and the other account routes: refused.
	refused := []struct{ method, path, body string }{
		{http.MethodPut, "/api/v1/admin/session/password", `{"current_password":"` + sessionPassword + `","new_password":"another long passphrase"}`},
		{http.MethodPut, "/API/v1/admin/Session/Password/", `{}`},
		{http.MethodPost, "/api/v1/admin/session/email-change", `{"email":"x@example.test"}`},
		{http.MethodPost, "/api/v1/admin/tokens", `{"name":"t"}`},
		{http.MethodDelete, "/api/v1/admin/sessions", ""},
		{http.MethodDelete, "/api/v1/admin/sessions/" + uuid.NewString(), ""},
		{http.MethodPost, start, `{"reason":"nested"}`},
		{http.MethodPost, "/api/v1/admin/security/passkeys/register/begin", `{}`},
		{http.MethodPut, "/api/v1/admin/me/preferences", `{}`},
		{http.MethodPatch, "/api/v1/admin/me/preferences", `{}`},
		{http.MethodPut, "/api/v1/admin/me/notification-preferences", `{}`},
		{http.MethodPut, "/api/v1/admin/me/notification-preferences", `{"events":{"drafts.digest":true}}`},
		{http.MethodPatch, "/api/v1/admin/notifications", `{}`},
		{http.MethodPost, "/api/v1/admin/entry-views", `{"name":"Mine","filters":{}}`},
		{http.MethodPut, "/api/v1/admin/entry-views/default", `{}`},
		{http.MethodPut, "/api/v1/admin/entry-views/columns", `{}`},
		{http.MethodPut, "/api/v1/admin/entry-views/" + uuid.NewString(), `{}`},
		{http.MethodDelete, "/API/v1/admin/Entry-Views/" + uuid.NewString() + "/", ""},
		// Spelling variants of a path follow the same rule.
		{http.MethodPut, "/api/v1/admin/me/preferences/", `{}`},
		{http.MethodPut, "/api/v1/admin/me/preferences///", `{}`},
		{http.MethodPut, "/api/v1/admin//me//preferences", `{}`},
		{http.MethodPut, "/API/V1/ADMIN/ME/PREFERENCES", `{}`},
		{http.MethodPut, "/api/v1/admin/%6D%65/%70references", `{}`},
	}
	for _, tc := range refused {
		if r := cookieRequest(t, app, tc.method, tc.path, adminCookie, true, tc.body); r.StatusCode != http.StatusForbidden {
			t.Errorf("%s %s while viewing as = %d, want 403", tc.method, tc.path, r.StatusCode)
		}
	}

	// The entries list is told so, and offers no control to save a view.
	var views struct {
		Data struct {
			CanSave  bool `json:"can_save"`
			CanShare bool `json:"can_share"`
		} `json:"data"`
	}
	for _, tc := range []struct {
		who     string
		cookie  string
		canSave bool
	}{{"the editor", editorCookie, true}, {"an administrator viewing as the editor", adminCookie, false}} {
		r := cookieRequest(t, app, http.MethodGet, "/api/v1/admin/entry-views", tc.cookie, false, "")
		if err := json.NewDecoder(r.Body).Decode(&views); err != nil {
			t.Fatal(err)
		}
		if views.Data.CanSave != tc.canSave || views.Data.CanShare {
			t.Errorf("saved views for %s: can_save %v, can_share %v, want %v and false", tc.who, views.Data.CanSave, views.Data.CanShare, tc.canSave)
		}
	}

	// A write records the administrator next to the editor.
	entries := content.NewStore(pool, &testdb.Notifier{})
	e, err := entries.Create(ctx, content.Input{Type: "page", Slug: "viewed-" + uuid.NewString()[:8], Lang: "en", Title: "Before"}, &editor)
	if err != nil {
		t.Fatal(err)
	}
	body := `{"type":"page","slug":"` + e.Slug + `","lang":"en","title":"After"}`
	save := httptest.NewRequest(http.MethodPut, "/api/v1/admin/entries/"+e.ID.String(), strings.NewReader(body))
	save.Header.Set("Content-Type", "application/json")
	save.Header.Set(auth.CSRFHeader, "1")
	save.Header.Set("If-Match", fmt.Sprintf(`"%d"`, e.Version))
	save.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: adminCookie})
	saved, err := app.Test(save)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = saved.Body.Close() })
	if saved.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(saved.Body)
		t.Fatalf("save while viewing as = %d %s", saved.StatusCode, raw)
	}
	revisions, err := entries.ListRevisions(ctx, e.ID)
	if err != nil || len(revisions) != 1 {
		t.Fatalf("revisions = %v, %v", revisions, err)
	}
	if r := revisions[0]; r.AuthorID == nil || *r.AuthorID != editor.ID || r.Impersonator == nil || *r.Impersonator.ID != admin.ID {
		t.Fatalf("revision = %+v, want the editor as author and the administrator as impersonator", r)
	}
	audited, err := entries.WithAudit(ctx, e)
	if err != nil {
		t.Fatal(err)
	}
	if audited.UpdatedBy == nil || audited.UpdatedBy.Impersonator == nil || *audited.UpdatedBy.Impersonator.ID != admin.ID {
		t.Fatalf("updated_by = %+v, want the administrator as impersonator", audited.UpdatedBy)
	}
	if r := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/entries/"+e.ID.String()+"/status", adminCookie, true, `{"status":"published"}`); r.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(r.Body)
		t.Fatalf("publish while viewing as = %d %s", r.StatusCode, raw)
	}
	for _, tc := range []struct {
		path string
		want int
	}{
		{"/api/v1/admin/entries/" + e.ID.String() + "/status/", http.StatusOK},
		{"/api/v1/admin/entries/" + e.ID.String() + "/status///", http.StatusOK},
		{"/API/V1/ADMIN/ENTRIES/" + e.ID.String() + "/STATUS", http.StatusOK},
		{"/api/v1/admin/%65ntries/" + e.ID.String() + "/%73tatus", http.StatusOK},
		// A doubled slash names no route.
		{"/api/v1/admin/entries//" + e.ID.String() + "/status", http.StatusNotFound},
		{"/api/v1/admin//entries/" + e.ID.String() + "/status", http.StatusForbidden},
	} {
		if r := cookieRequest(t, app, http.MethodPost, tc.path, adminCookie, true, `{"status":"published"}`); r.StatusCode != tc.want {
			t.Errorf("POST %s while viewing as = %d, want %d", tc.path, r.StatusCode, tc.want)
		}
	}
	var stamped int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM pending_publish_changes WHERE actor_id = $1 AND impersonator_id = $2`,
		editor.ID, admin.ID).Scan(&stamped); err != nil || stamped == 0 {
		t.Fatalf("deploy changes stamped with the administrator = %d, %v, want at least one", stamped, err)
	}

	// Check 3: Exit returns to the administrator without a sign-in.
	if r := cookieRequest(t, app, http.MethodDelete, "/api/v1/admin/impersonation", adminCookie, true, ""); r.StatusCode != http.StatusOK {
		t.Fatalf("exit = %d, want 200", r.StatusCode)
	}
	me = cookieRequest(t, app, http.MethodGet, "/api/v1/admin/session", adminCookie, false, "")
	raw, _ := io.ReadAll(me.Body)
	if !strings.Contains(string(raw), `"id":"`+admin.ID.String()+`"`) || !strings.Contains(string(raw), `"impersonation":null`) {
		t.Fatalf("session after exit = %s, want the administrator", raw)
	}
	if r := cookieRequest(t, app, http.MethodDelete, "/api/v1/admin/impersonation", editorCookie, true, ""); r.StatusCode != http.StatusNotFound {
		t.Fatalf("exit without impersonation = %d, want 404", r.StatusCode)
	}

	// Check 4: the list shows start and end with reason, both names and times.
	list := cookieRequest(t, app, http.MethodGet, "/api/v1/admin/impersonations", adminCookie, false, "")
	var listed struct {
		Data []auth.Impersonation `json:"data"`
	}
	if err := json.NewDecoder(list.Body).Decode(&listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Data) != 1 {
		t.Fatalf("impersonations = %+v, want one", listed.Data)
	}
	if got := listed.Data[0]; got.AdministratorName != "Person" || got.TargetName != "Person" || got.Reason != "reproduce #691" ||
		got.EndedAt == nil || got.EndCause != auth.ImpersonationEndExit || got.StartedAt.IsZero() {
		t.Fatalf("impersonation = %+v", got)
	}
	if r := cookieRequest(t, app, http.MethodGet, "/api/v1/admin/impersonations", editorCookie, false, ""); r.StatusCode != http.StatusForbidden {
		t.Fatalf("editor list = %d, want 403", r.StatusCode)
	}

	// Check 7: no sign-in was recorded for the editor.
	historyAfter, err := store.ListLoginHistory(ctx, editor.ID, auth.LoginHistoryFilter{}, 100, 0)
	if err != nil || len(historyAfter) != len(historyBefore) {
		t.Fatalf("editor login history grew from %d to %d (%v)", len(historyBefore), len(historyAfter), err)
	}
}

// TestAccountWritesRefusedWhileImpersonating walks every registered write
// route under the account prefixes, so a future route there is refused too
// (https://github.com/sillcms/sill/issues/744). DELETE /session stays allowed:
// signing out ends the impersonation.
func TestAccountWritesRefusedWhileImpersonating(t *testing.T) {
	// Two-factor and passkey account routes sit outside the authenticated
	// group, so their own session resolution carries the refusal; enabling
	// them here keeps them inside the sweep.
	app, pool := newApp(t, func(d *httpapi.Deps) { d.PasskeysEnabled = true; d.TwoFactorEnabled = true })
	personWithPassword(t, pool, "admin@example.test")
	personWithPassword(t, pool, "editor@example.test")
	if _, err := pool.Exec(t.Context(), `UPDATE users SET role = 'administrator' WHERE email = 'admin@example.test'`); err != nil {
		t.Fatal(err)
	}
	store := auth.NewStore(pool)
	editor, err := store.UserByEmail(t.Context(), "editor@example.test")
	if err != nil {
		t.Fatal(err)
	}
	adminCookie := sessionCookie(t, login(t, app, "admin@example.test", sessionPassword)).Value
	start := "/api/v1/admin/users/" + editor.ID.String() + "/impersonate"
	if r := cookieRequest(t, app, http.MethodPost, start, adminCookie, true, `{"reason":"route sweep"}`); r.StatusCode != http.StatusCreated {
		t.Fatalf("start = %d, want 201", r.StatusCode)
	}

	// Deny by default: a future write is refused before routing even while
	// no route exists at its path yet, whether or not it sits under a path
	// already known as part of the account surface.
	for _, path := range []string{"/api/v1/admin/me/future-write", "/api/v1/admin/future-account-write"} {
		if r := cookieRequest(t, app, http.MethodPatch, path, adminCookie, true, `{}`); r.StatusCode != http.StatusForbidden {
			t.Fatalf("future write %s while viewing as = %d, want 403", path, r.StatusCode)
		}
	}

	prefixes := []string{"/api/v1/admin/session", "/api/v1/admin/sessions", "/api/v1/admin/security", "/api/v1/admin/tokens", "/api/v1/admin/oauth/grants"}
	sensitive := func(path string) bool {
		for _, prefix := range prefixes {
			if path == prefix || strings.HasPrefix(path, prefix+"/") {
				return true
			}
		}
		return false
	}
	allowed := map[string]bool{
		// Signing out ends the impersonation, so it stays possible.
		"DELETE /api/v1/admin/session": true,
		// The sign-in ceremonies write no account: anyone can offer a password
		// or a passkey assertion, signed in or not, and the outcome is a new
		// session for whoever the credentials belong to.
		"POST /api/v1/admin/session":                true,
		"POST /api/v1/admin/session/passkey/begin":  true,
		"POST /api/v1/admin/session/passkey/finish": true,
		// POST /api/v1/admin/session/two-factor is the second step of a pending
		// sign-in: it resolves only the pending session in the cookie and completes
		// that user's sign-in, never the verified impersonating session.
		"POST /api/v1/admin/session/two-factor": true,
	}
	checked := 0
	for _, route := range app.GetRoutes() {
		switch route.Method {
		case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		default:
			continue
		}
		if !sensitive(route.Path) || allowed[route.Method+" "+route.Path] {
			continue
		}
		segs := strings.Split(route.Path, "/")
		for i, seg := range segs {
			if strings.HasPrefix(seg, ":") {
				segs[i] = uuid.NewString()
			}
		}
		path := strings.Join(segs, "/")
		r := cookieRequest(t, app, route.Method, path, adminCookie, true, `{}`)
		raw, _ := io.ReadAll(r.Body)
		if r.StatusCode != http.StatusForbidden || !strings.Contains(string(raw), "not allowed while viewing as another user") {
			t.Errorf("%s %s while viewing as = %d %s, want the viewing-as refusal", route.Method, route.Path, r.StatusCode, raw)
		}
		checked++
	}
	if checked < 15 {
		t.Fatalf("checked %d account write routes, want at least 15; the sweep is not seeing the routes", checked)
	}
}
