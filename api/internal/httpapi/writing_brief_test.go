package httpapi_test

import (
	"net/http"
	"strings"
	"testing"

	"gocms/api/internal/auth"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/languages"
	"gocms/api/internal/settings"
	"gocms/api/internal/testdb"
	"gocms/api/openapi"
)

type briefBody struct {
	WritingBrief string `json:"writing_brief"`
}

func TestWritingBriefIsForPeopleWhoEditEntries(t *testing.T) {
	const brief = "Say quokka, never marsupial."
	app, pool := newApp(t, func(d *httpapi.Deps) {
		d.Settings = settings.NewStore(d.Pool, &testdb.Notifier{})
		d.Languages = languages.NewStore(d.Pool, &testdb.Notifier{})
	})
	put := func(token, body string) (int, []byte) {
		return request(t, app, http.MethodPut, "/api/v1/admin/settings", token, body)
	}
	if status, raw := put(adminToken, `{"writing_brief":"`+brief+`"}`); status != http.StatusOK {
		t.Fatalf("put settings = %d %s", status, raw)
	}
	for _, role := range []string{"contributor", "author", "editor", "administrator"} {
		_, token := shellUser(t, pool, role)
		if got := shellGet[briefBody](t, app, "/api/v1/admin/site", token, http.StatusOK); got.WritingBrief != brief {
			t.Errorf("%s reads the brief %q, want %q", role, got.WritingBrief, brief)
		}
	}
	editor, editorToken := shellUser(t, pool, "editor")
	if status, raw := put(editorToken, `{"writing_brief":"Mine"}`); status != http.StatusForbidden {
		t.Errorf("an editor's change of the brief = %d %s, want 403", status, raw)
	}
	readOnly := scopedToken(t, pool, editor, auth.CapEntriesRead)
	if _, raw := request(t, app, http.MethodGet, "/api/v1/admin/site", readOnly, ""); strings.Contains(string(raw), "writing_brief") {
		t.Errorf("a token that may only read entries gets the brief: %s", raw)
	}

	answered := map[string]bool{}
	for _, route := range app.GetRoutes(true) {
		if route.Method != http.MethodGet || !strings.HasPrefix(route.Path, "/api/public/v1/") || strings.Contains(route.Path, ":") {
			continue
		}
		status, raw := request(t, app, http.MethodGet, route.Path, "", "")
		answered[route.Path] = status == http.StatusOK
		if strings.Contains(string(raw), "quokka") || strings.Contains(string(raw), "writing_brief") {
			t.Errorf("%s has the writing brief: %s", route.Path, raw)
		}
	}
	if !answered["/api/public/v1/settings"] {
		t.Errorf("the public settings route did not answer, so it proves nothing: %v", answered)
	}
	if strings.Contains(string(openapi.Public), "writing_brief") {
		t.Error("the public OpenAPI schema names writing_brief")
	}
}
