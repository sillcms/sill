package httpapi_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/livepreview"
	"gocms/api/internal/media"
	"gocms/api/internal/settings"
	"gocms/api/internal/storage"
	"gocms/api/internal/testdb"
	"gocms/api/internal/themes"
)

const (
	themesPath       = "/api/v1/admin/themes"
	themePreviewPath = themesPath + "/preview"
	settingsPath     = "/api/v1/admin/settings"
)

func TestThemesAreForThoseWhoManageSettings(t *testing.T) {
	app, pool := newApp(t, func(d *httpapi.Deps) { d.LivePreviews = livepreview.NewStore() })
	store := auth.NewStore(pool)
	admin := testdb.User(t, pool, "administrator")

	status, raw := request(t, app, http.MethodGet, themesPath, tokenForUser(t, store, admin, []string{string(auth.CapSettingsManage)}), "")
	if status != http.StatusOK {
		t.Fatalf("themes: %d %s", status, raw)
	}
	got := dataOf[[]themes.Theme](t, raw)
	if len(got) != len(themes.All()) || got[1].Key != "business" || got[1].Name != "Business" || len(got[1].Options) != 3 {
		t.Fatalf("themes = %+v, want the ones in the code", got)
	}

	// Choosing a theme is a settings save, so it is refused where that is.
	save := `{"theme":{"key":"business","options":{}}}`
	refused := map[string]string{
		"an editor":                     roleToken(t, pool, "editor"),
		"a token without the scope":     tokenForUser(t, store, admin, []string{string(auth.CapEntriesRead)}),
		"an editor with a scoped token": tokenForUser(t, store, testdb.User(t, pool, "editor"), []string{string(auth.CapEntriesRead)}),
	}
	calls := [][3]string{{http.MethodGet, themesPath, ""}, {http.MethodPut, themePreviewPath, `{"key":"business"}`}, {http.MethodPut, settingsPath, save}}
	for name, token := range refused {
		for _, call := range calls {
			if status, raw := request(t, app, call[0], call[1], token, call[2]); status != http.StatusForbidden {
				t.Errorf("%s: %s %s = %d %s, want 403", name, call[0], call[1], status, raw)
			}
		}
	}
	// The preview refuses every token, so only a session shows that it checks the role.
	_, _, editor := passwordUser(t, app, pool, auth.RoleEditor)
	for _, call := range calls {
		if status, raw := cookieCall(t, app, call[0], call[1], editor, call[2]); status != http.StatusForbidden {
			t.Errorf("an editor's session: %s %s = %d %s, want 403", call[0], call[1], status, raw)
		}
	}
	if status, raw := request(t, app, http.MethodPut, settingsPath, tokenForUser(t, store, admin, []string{string(auth.CapSettingsManage)}), save); status != http.StatusOK {
		t.Errorf("save with a settings token: %d %s, want 200 as for every site setting", status, raw)
	}
}

func TestThemeSaveNamesTheOptionItRefuses(t *testing.T) {
	app, pool := newApp(t)
	_, _, session := passwordUser(t, app, pool, auth.RoleAdministrator)
	status, raw := cookieCall(t, app, http.MethodPut, settingsPath, session, `{"theme":{"key":"starter","options":{"starter":{"accent":"#ffdd00"}}}}`)
	if status != http.StatusUnprocessableEntity || !strings.Contains(string(raw), `"theme.options.starter.accent"`) || !strings.Contains(string(raw), "Choose a darker colour") {
		t.Fatalf("unreadable accent: %d %s, want 422 on the option with what to do", status, raw)
	}
}

func openPreview(t *testing.T, call func(body string) (int, []byte), token string) (int, string) {
	t.Helper()
	status, raw := call(`{"token":"` + token + `"}`)
	return status, string(raw)
}

func TestThemePreviewShowsUnsavedOptions(t *testing.T) {
	livePreviews := livepreview.NewStore()
	app, pool := newApp(t, func(d *httpapi.Deps) { d.LivePreviews = livePreviews })
	userID, _, session := passwordUser(t, app, pool, auth.RoleAdministrator)
	open := func(token string) (int, string) {
		return openPreview(t, func(body string) (int, []byte) {
			return request(t, app, http.MethodPost, "/api/public/v1/preview", "", body)
		}, token)
	}

	resp := cookieRequest(t, app, http.MethodPut, themePreviewPath, session, true, `{"key":"business","options":{"opening_hours":"By appointment"}}`)
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != "private, no-store" {
		t.Fatalf("preview: %d, Cache-Control %q", resp.StatusCode, resp.Header.Get("Cache-Control"))
	}
	status, raw := cookieCall(t, app, http.MethodPut, themePreviewPath, session, `{"key":"business","options":{"accent":"#0057B8"}}`)
	if status != http.StatusOK {
		t.Fatalf("preview: %d %s", status, raw)
	}
	sent := dataOf[livePreview](t, raw)
	if !livepreview.IsToken(sent.Token) || !strings.HasSuffix(sent.URL, "/preview/"+sent.Token+"/site/") {
		t.Fatalf("token %q url %q", sent.Token, sent.URL)
	}
	if status, body := open(sent.Token); status != http.StatusOK || !sameJSON(t, []byte(body), `{"theme":{"key":"business","options":{"accent":"#0057b8"}}}`) {
		t.Fatalf("open: %d %s, want the unsaved theme", status, body)
	}

	// The site keeps the theme it has.
	pub, err := settings.NewStore(pool, &testdb.Notifier{}).Public(t.Context())
	if err != nil || pub.Theme != nil {
		t.Fatalf("public theme = %+v, %v; want none", pub.Theme, err)
	}

	for name, body := range map[string]string{
		"unreadable colour": `{"key":"business","options":{"accent":"#ffffff"}}`,
		"unknown theme":     `{"key":"gone"}`,
		"unknown image":     `{"key":"business","options":{"logo":"` + uuid.NewString() + `"}}`,
	} {
		if status, raw := cookieCall(t, app, http.MethodPut, themePreviewPath, session, body); status != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d %s, want 422", name, status, raw)
		}
	}

	// The link stops working when its administrator may no longer change the
	// theme, and again when the session ends.
	if _, err := pool.Exec(t.Context(), `UPDATE users SET role = 'editor' WHERE id = $1`, userID); err != nil {
		t.Fatal(err)
	}
	if status, body := open(sent.Token); status != http.StatusForbidden || strings.Contains(body, "business") {
		t.Fatalf("open after losing the role: %d %s, want 403", status, body)
	}
	if status, raw := cookieCall(t, app, http.MethodDelete, "/api/v1/admin/session", session, ""); status != http.StatusNoContent {
		t.Fatalf("sign out: %d %s", status, raw)
	}
	if status, body := open(sent.Token); status != http.StatusNotFound {
		t.Fatalf("open after sign-out: %d %s, want 404", status, body)
	}
}

func TestThemePreviewNeedsASession(t *testing.T) {
	app, pool := newApp(t)
	if status, raw := request(t, app, http.MethodPut, themePreviewPath, roleToken(t, pool, "administrator"), `{"key":"business"}`); status != http.StatusForbidden || !strings.Contains(string(raw), "browser session") {
		t.Fatalf("preview with a token: %d %s, want 403 asking for a session", status, raw)
	}
	if status, _ := request(t, app, http.MethodPut, themePreviewPath, "", `{"key":"business"}`); status != http.StatusUnauthorized {
		t.Fatalf("preview signed out: %d, want 401", status)
	}
}

func TestMediaUsageNamesTheThemeOfALogo(t *testing.T) {
	driver, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	app, pool := newApp(t, func(d *httpapi.Deps) {
		d.Media = media.NewStore(d.Pool, driver, &testdb.Notifier{}, testdb.Jobs(t, d.Pool))
		d.MediaMaxBytes = 64 << 10
	})
	token := roleToken(t, pool, "administrator")
	status, raw := upload(t, app, token, "logo.png", pngBytes(t))
	if status != http.StatusCreated {
		t.Fatalf("upload: %d %s", status, raw)
	}
	id := dataOf[struct{ ID uuid.UUID }](t, raw).ID.String()
	if status, raw := request(t, app, http.MethodPut, settingsPath, token, `{"theme":{"key":"business","options":{"business":{"logo":"`+id+`"}}}}`); status != http.StatusOK {
		t.Fatalf("save: %d %s", status, raw)
	}
	if status, raw := request(t, app, http.MethodGet, "/api/v1/admin/media/"+id+"/usage", token, ""); status != http.StatusOK || !sameJSON(t, raw, `{"data":[],"hidden":0,"themes":[{"theme":"Business","option":"Logo"}],"settings":[]}`) {
		t.Fatalf("usage: %d %s, want the logo of Business", status, raw)
	}
}
