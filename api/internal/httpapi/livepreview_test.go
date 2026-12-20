package httpapi_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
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

func TestLivePreviewShowsUnsavedTextOnlyToItsSession(t *testing.T) {
	app, pool := newApp(t)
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
	if status, raw = request(t, app, http.MethodPost, "/api/public/v1/preview", "", `{"token":"`+lp.Token+`"}`); status != http.StatusUnauthorized {
		t.Fatalf("after sign-out: %d %s, want 401", status, raw)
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
