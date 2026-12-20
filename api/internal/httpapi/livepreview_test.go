package httpapi_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/livepreview"
	"gocms/api/internal/testdb"
)

type livePreview struct {
	Token string `json:"token"`
	URL   string `json:"url"`
}

func livePreviewPath(id uuid.UUID) string {
	return "/api/v1/admin/entries/" + id.String() + "/live-preview"
}

func TestLivePreviewIsABearerLinkForTheLifeOfItsSession(t *testing.T) {
	livePreviews := livepreview.NewStore()
	app, pool := newApp(t, func(d *httpapi.Deps) { d.LivePreviews = livePreviews })
	_, _, session := passwordUser(t, app, pool, auth.RoleEditor)
	slug := "live-" + uuid.NewString()[:8]
	code, out := cookieCall(t, app, http.MethodPost, "/api/v1/admin/entries", session,
		`{"type":"post","slug":"`+slug+`","lang":"en","title":"Saved title"}`)
	if code != http.StatusCreated {
		t.Fatalf("create: %d %s", code, out)
	}
	e := dataOf[content.Entry](t, out)

	code, out = cookieCall(t, app, http.MethodPut, livePreviewPath(e.ID), session,
		`{"type":"post","slug":"`+slug+`","lang":"en","title":"Unsaved heading"}`)
	if code != http.StatusOK {
		t.Fatalf("send draft: %d %s", code, out)
	}
	lp := dataOf[livePreview](t, out)
	if !livepreview.IsToken(lp.Token) || !strings.HasSuffix(lp.URL, "/preview/"+lp.Token+"/") {
		t.Fatalf("token %q url %q", lp.Token, lp.URL)
	}

	status, raw := request(t, app, http.MethodPost, "/api/public/v1/preview", "", `{"token":"`+lp.Token+`"}`)
	if status != http.StatusOK {
		t.Fatalf("open: %d %s", status, raw)
	}
	var opened struct {
		Data struct {
			ID    uuid.UUID `json:"id"`
			Title string    `json:"title"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &opened); err != nil {
		t.Fatal(err)
	}
	if opened.Data.ID != e.ID || opened.Data.Title != "Unsaved heading" {
		t.Fatalf("preview shows %s %q, want the unsaved title", opened.Data.ID, opened.Data.Title)
	}

	// The link is a bearer link: while the sending session stays active, anyone
	// holding the token sees the draft, whatever they are signed in as. Ending
	// that session is what closes it.
	otherAuthorID, _, otherAuthor := passwordUser(t, app, pool, auth.RoleAuthor)
	_, _, secondEditorSession := passwordUser(t, app, pool, auth.RoleEditor)
	apiToken, _, err := auth.NewStore(pool).CreateToken(t.Context(), otherAuthorID, "viewer", nil)
	if err != nil {
		t.Fatal(err)
	}
	viewers := map[string]func() (int, []byte){
		"originating session": func() (int, []byte) {
			return cookieCall(t, app, http.MethodPost, "/api/public/v1/preview", session, `{"token":"`+lp.Token+`"}`)
		},
		"another author": func() (int, []byte) {
			return cookieCall(t, app, http.MethodPost, "/api/public/v1/preview", otherAuthor, `{"token":"`+lp.Token+`"}`)
		},
		"another editor": func() (int, []byte) {
			return cookieCall(t, app, http.MethodPost, "/api/public/v1/preview", secondEditorSession, `{"token":"`+lp.Token+`"}`)
		},
		"API token": func() (int, []byte) {
			return request(t, app, http.MethodPost, "/api/public/v1/preview", apiToken, `{"token":"`+lp.Token+`"}`)
		},
		"signed out": func() (int, []byte) {
			return request(t, app, http.MethodPost, "/api/public/v1/preview", "", `{"token":"`+lp.Token+`"}`)
		},
	}
	for name, view := range viewers {
		if code, out := view(); code != http.StatusOK || !strings.Contains(string(out), "Unsaved heading") {
			t.Fatalf("%s: %d %s, want the draft while the session is active", name, code, out)
		}
	}
	// A second session of the same user sending the same entry gets its own
	// token, and signing it out leaves the first session's preview open.
	_, sameUserEmail := sessionUserEmail(t, pool, session)
	second := sessionCookie(t, login(t, app, sameUserEmail, sessionPassword)).Value
	code, out = cookieCall(t, app, http.MethodPut, livePreviewPath(e.ID), second,
		`{"type":"post","slug":"`+slug+`","lang":"en","title":"Other tab"}`)
	if code != http.StatusOK || dataOf[livePreview](t, out).Token == lp.Token {
		t.Fatalf("second session send: %d %s, want its own token", code, out)
	}
	if code, out = cookieCall(t, app, http.MethodDelete, "/api/v1/admin/session", second, ""); code != http.StatusNoContent {
		t.Fatalf("sign out second session: %d %s", code, out)
	}
	if status, raw := request(t, app, http.MethodPost, "/api/public/v1/preview", "", `{"token":"`+lp.Token+`"}`); status != http.StatusOK {
		t.Fatalf("first session after the other signed out: %d %s", status, raw)
	}

	var stored string
	if err := pool.QueryRow(t.Context(), `SELECT title FROM entries WHERE id = $1`, e.ID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != "Saved title" {
		t.Fatalf("stored title = %q, want the live preview to save nothing", stored)
	}

	// A second send keeps the address, so the frame reloads in place.
	code, out = cookieCall(t, app, http.MethodPut, livePreviewPath(e.ID), session,
		`{"type":"post","slug":"`+slug+`","lang":"en","title":"Second heading"}`)
	if code != http.StatusOK || dataOf[livePreview](t, out).Token != lp.Token {
		t.Fatalf("second send: %d %s, want the same token", code, out)
	}

	if code, out = cookieCall(t, app, http.MethodDelete, "/api/v1/admin/session", session, ""); code != http.StatusOK && code != http.StatusNoContent {
		t.Fatalf("sign out: %d %s", code, out)
	}
	// Sign-out drops the draft at once, without waiting for anyone to open it.
	if n, _ := livePreviews.Stats(); n != 0 {
		t.Fatalf("%d drafts held after sign-out, want none", n)
	}
	if status, raw = request(t, app, http.MethodPost, "/api/public/v1/preview", "", `{"token":"`+lp.Token+`"}`); status != http.StatusNotFound {
		t.Fatalf("after sign-out: %d %s, want 404 (the draft is gone)", status, raw)
	}
	if strings.Contains(string(raw), "Second heading") {
		t.Fatal("signed-out preview carries the draft")
	}
	if status, _ = request(t, app, http.MethodPost, "/api/public/v1/preview", "", `{"token":"`+livepreview.TokenPrefix+`unknown"}`); status != http.StatusNotFound {
		t.Fatalf("unknown token: %d, want 404", status)
	}
}

func TestLivePreviewRefusals(t *testing.T) {
	app, pool := newApp(t)
	_, _, editorSession := passwordUser(t, app, pool, auth.RoleEditor)
	_, _, authorSession := passwordUser(t, app, pool, auth.RoleAuthor)
	slug := "live-refuse-" + uuid.NewString()[:8]
	body := `{"type":"post","slug":"` + slug + `","lang":"en","title":"Editor post"}`
	code, out := cookieCall(t, app, http.MethodPost, "/api/v1/admin/entries", editorSession, body)
	if code != http.StatusCreated {
		t.Fatalf("create: %d %s", code, out)
	}
	path := livePreviewPath(dataOf[content.Entry](t, out).ID)

	if code, out = cookieCall(t, app, http.MethodPut, path, authorSession, body); code != http.StatusForbidden {
		t.Fatalf("author on another's entry: %d %s, want 403", code, out)
	}
	if code, out = cookieCall(t, app, http.MethodPut, path, editorSession, `{"type":"post","slug":"`+slug+`","lang":"en","title":""}`); code != http.StatusUnprocessableEntity && code != http.StatusBadRequest {
		t.Fatalf("empty title: %d %s, want a validation error", code, out)
	}

	editorToken, _, err := auth.NewStore(pool).CreateToken(t.Context(), testdb.User(t, pool, "editor"), "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	if status, raw := request(t, app, http.MethodPut, path, editorToken, body); status != http.StatusForbidden {
		t.Fatalf("token without a session: %d %s, want 403", status, raw)
	}
	scoped, _, err := auth.NewStore(pool).IssueToken(t.Context(), testdb.User(t, pool, "administrator"), auth.Credential{},
		auth.NewToken{Name: "edit only", Scopes: []string{string(auth.CapEntriesEditAny)}})
	if err != nil {
		t.Fatal(err)
	}
	if status, raw := request(t, app, http.MethodPut, path, scoped, body); status != http.StatusForbidden || !strings.Contains(string(raw), string(auth.CapEntriesRead)) {
		t.Fatalf("token without entries:read: %d %s, want 403 naming entries:read", status, raw)
	}
	if status, raw := request(t, app, http.MethodPut, path, "", body); status != http.StatusUnauthorized {
		t.Fatalf("signed out: %d %s, want 401", status, raw)
	}
}

func sessionUserEmail(t *testing.T, pool *pgxpool.Pool, cookie string) (uuid.UUID, string) {
	t.Helper()
	hash := auth.HashToken(cookie)
	var id uuid.UUID
	var email string
	if err := pool.QueryRow(t.Context(), `SELECT u.id, u.email FROM admin_sessions s JOIN users u ON u.id = s.user_id WHERE s.token_hash = $1`, hash[:]).Scan(&id, &email); err != nil {
		t.Fatal(err)
	}
	return id, email
}

func sendDraft(t *testing.T, app *fiber.App, path, cookie string, revision int, title, slug string) (int, []byte) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPut, path, strings.NewReader(`{"type":"post","slug":"`+slug+`","lang":"en","title":"`+title+`"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(auth.CSRFHeader, "1")
	req.Header.Set(httpapi.LivePreviewRevisionHeader, strconv.Itoa(revision))
	req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: cookie})
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, out
}

func previewTitle(t *testing.T, app *fiber.App, token string) string {
	t.Helper()
	status, raw := request(t, app, http.MethodPost, "/api/public/v1/preview", "", `{"token":"`+token+`"}`)
	if status != http.StatusOK {
		t.Fatalf("open: %d %s", status, raw)
	}
	var opened struct {
		Data struct {
			Title string `json:"title"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &opened); err != nil {
		t.Fatal(err)
	}
	return opened.Data.Title
}

func TestLivePreviewIgnoresAnOlderRevisionArrivingLate(t *testing.T) {
	app, pool := newApp(t)
	_, _, session := passwordUser(t, app, pool, auth.RoleEditor)
	slug := "live-order-" + uuid.NewString()[:8]
	code, out := cookieCall(t, app, http.MethodPost, "/api/v1/admin/entries", session,
		`{"type":"post","slug":"`+slug+`","lang":"en","title":"Saved"}`)
	if code != http.StatusCreated {
		t.Fatalf("create: %d %s", code, out)
	}
	path := livePreviewPath(dataOf[content.Entry](t, out).ID)
	code, out = sendDraft(t, app, path, session, 6, "Newer", slug)
	if code != http.StatusOK {
		t.Fatalf("send 6: %d %s", code, out)
	}
	token := dataOf[livePreview](t, out).Token
	// Revision 5 was sent first but finishes last.
	code, out = sendDraft(t, app, path, session, 5, "Older", slug)
	if code != http.StatusOK || dataOf[livePreview](t, out).Token != token {
		t.Fatalf("late send: %d %s", code, out)
	}
	if got := previewTitle(t, app, token); got != "Newer" {
		t.Fatalf("preview shows %q, want Newer", got)
	}
}

func TestLivePreviewRefusesAnOversizedDraft(t *testing.T) {
	app, pool := newApp(t)
	_, _, session := passwordUser(t, app, pool, auth.RoleEditor)
	slug := "live-big-" + uuid.NewString()[:8]
	code, out := cookieCall(t, app, http.MethodPost, "/api/v1/admin/entries", session,
		`{"type":"post","slug":"`+slug+`","lang":"en","title":"Saved"}`)
	if code != http.StatusCreated {
		t.Fatalf("create: %d %s", code, out)
	}
	path := livePreviewPath(dataOf[content.Entry](t, out).ID)
	big := strings.Repeat("x", livepreview.MaxDraftBytes)
	if code, out = cookieCall(t, app, http.MethodPut, path, session,
		`{"type":"post","slug":"`+slug+`","lang":"en","title":"Big","body":"`+big+`"}`); code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized draft: %d %.200s, want 413", code, out)
	}
}

func TestLivePreviewDropsOtherSessionsWhenRevoked(t *testing.T) {
	livePreviews := livepreview.NewStore()
	app, pool := newApp(t, func(d *httpapi.Deps) { d.LivePreviews = livePreviews })
	_, _, session := passwordUser(t, app, pool, auth.RoleEditor)
	_, email := sessionUserEmail(t, pool, session)
	other := sessionCookie(t, login(t, app, email, sessionPassword)).Value
	slug := "live-rev-" + uuid.NewString()[:8]
	code, out := cookieCall(t, app, http.MethodPost, "/api/v1/admin/entries", session,
		`{"type":"post","slug":"`+slug+`","lang":"en","title":"Saved"}`)
	if code != http.StatusCreated {
		t.Fatalf("create: %d %s", code, out)
	}
	path := livePreviewPath(dataOf[content.Entry](t, out).ID)
	code, out = sendDraft(t, app, path, other, 1, "Other", slug)
	if code != http.StatusOK {
		t.Fatalf("send: %d %s", code, out)
	}
	if code, out = cookieCall(t, app, http.MethodDelete, "/api/v1/admin/sessions", session, ""); code != http.StatusNoContent {
		t.Fatalf("revoke others: %d %s", code, out)
	}
	if n, _ := livePreviews.Stats(); n != 0 {
		t.Fatalf("%d drafts held after the session was revoked, want none", n)
	}
}

func TestLivePreviewAnswers403OnceThePermissionIsGone(t *testing.T) {
	app, pool := newApp(t)
	_, _, adminSession := passwordUser(t, app, pool, auth.RoleAdministrator)
	editorID, _, editorSession := passwordUser(t, app, pool, auth.RoleEditor)
	slug := "live-perm-" + uuid.NewString()[:8]
	code, out := cookieCall(t, app, http.MethodPost, "/api/v1/admin/entries", adminSession,
		`{"type":"post","slug":"`+slug+`","lang":"en","title":"Admin post"}`)
	if code != http.StatusCreated {
		t.Fatalf("create: %d %s", code, out)
	}
	path := livePreviewPath(dataOf[content.Entry](t, out).ID)
	code, out = sendDraft(t, app, path, editorSession, 1, "Draft", slug)
	if code != http.StatusOK {
		t.Fatalf("send: %d %s", code, out)
	}
	token := dataOf[livePreview](t, out).Token
	if _, err := pool.Exec(t.Context(), `UPDATE users SET role = 'contributor' WHERE id = $1`, editorID); err != nil {
		t.Fatal(err)
	}
	if status, raw := request(t, app, http.MethodPost, "/api/public/v1/preview", "", `{"token":"`+token+`"}`); status != http.StatusForbidden || strings.Contains(string(raw), "Draft") {
		t.Fatalf("after losing the right: %d %s, want 403 with no draft", status, raw)
	}
}
