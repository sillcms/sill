package httpapi_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/content"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/languages"
	"gocms/api/internal/testdb"
)

func TestLanguageAdminRoutes(t *testing.T) {
	app, pool := newApp(t, func(d *httpapi.Deps) { d.Languages = languages.NewStore(d.Pool, &testdb.Notifier{}) })
	testdb.RemoveLanguages(t, pool, "sv")
	t.Cleanup(func() { testdb.RemoveLanguages(t, pool, "sv") })
	editor := roleToken(t, pool, "editor")

	if status, _ := request(t, app, http.MethodGet, "/api/v1/admin/languages", editor, ""); status != http.StatusForbidden {
		t.Fatalf("editor list status = %d, want 403", status)
	}
	if status, _ := request(t, app, http.MethodPost, "/api/v1/admin/languages", editor, `{"code":"sv","name":"Svenska"}`); status != http.StatusForbidden {
		t.Fatalf("editor create status = %d, want 403", status)
	}

	status, body := request(t, app, http.MethodPost, "/api/v1/admin/languages", adminToken, `{"code":"sv","name":"Svenska"}`)
	if status != http.StatusCreated {
		t.Fatalf("create status = %d body %s, want 201", status, body)
	}
	if got := dataOf[languages.Language](t, body); got.URLPrefix != "sv" || !got.Active || got.IsDefault {
		t.Fatalf("created %+v", got)
	}
	status, body = request(t, app, http.MethodPatch, "/api/v1/admin/languages/sv", adminToken, `{"active":false}`)
	if status != http.StatusOK || dataOf[languages.Language](t, body).Active {
		t.Fatalf("deactivate status = %d body %s", status, body)
	}
	if status, body := request(t, app, http.MethodPatch, "/api/v1/admin/languages/en", adminToken, `{"active":false}`); status != http.StatusUnprocessableEntity {
		t.Fatalf("deactivate default status = %d body %s, want 422", status, body)
	}
	if status, body := request(t, app, http.MethodPost, "/api/v1/admin/languages", adminToken, `{"code":"sv-fi","name":"Finlandssvenska","url_prefix":"sv"}`); status != http.StatusUnprocessableEntity {
		t.Fatalf("shared prefix status = %d body %s, want 422", status, body)
	}

	status, body = request(t, app, http.MethodGet, "/api/v1/admin/languages", adminToken, "")
	if status != http.StatusOK {
		t.Fatalf("list status = %d body %s", status, body)
	}
	list := dataOf[[]languages.Language](t, body)
	if list[0].Code != "en" || list[0].Name != "English" {
		t.Fatalf("list starts with %+v, want the default language en", list[0])
	}
	if i := slices.IndexFunc(list, func(l languages.Language) bool { return l.Code == "sv" }); i < 0 || list[i].Active {
		t.Fatalf("list = %+v, want inactive sv", list)
	}
}

func TestTranslationSummaryCountsStatusesPerLanguage(t *testing.T) {
	app, pool := newApp(t)
	testdb.RemoveLanguages(t, pool, "sv")
	t.Cleanup(func() { testdb.RemoveLanguages(t, pool, "sv") })
	if _, err := pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix, active) VALUES ('sv', 'sv', false)`); err != nil {
		t.Fatal(err)
	}
	a, b, trashed := uuid.New(), uuid.New(), uuid.New()
	for _, e := range []struct {
		group         uuid.UUID
		lang, status  string
		translation   string
		sourceChanged bool
	}{
		{a, "en", "published", "in_progress", false},
		{b, "en", "draft", "in_progress", false},
		{trashed, "en", "trash", "in_progress", false},
		{a, "sv", "published", "done", false},
		{b, "sv", "draft", "needs_review", true},
		{trashed, "sv", "trash", "done", false},
	} {
		if _, err := pool.Exec(t.Context(), `INSERT INTO entries (id, type, slug, lang, translation_group, title, status, translation_status, source_changed)
			VALUES ($1, 'post', $2, $3, $4, 'Entry', $5, $6, $7)`,
			uuid.New(), "summary-"+uuid.NewString()[:8], e.lang, e.group, e.status, e.translation, e.sourceChanged); err != nil {
			t.Fatal(err)
		}
	}

	if status, _ := request(t, app, http.MethodGet, "/api/v1/admin/translations/summary", roleToken(t, pool, "author"), ""); status != http.StatusForbidden {
		t.Fatalf("author summary status = %d, want 403", status)
	}
	status, body := request(t, app, http.MethodGet, "/api/v1/admin/translations/summary", roleToken(t, pool, "editor"), "")
	if status != http.StatusOK {
		t.Fatalf("summary status = %d body %s", status, body)
	}
	got := progressByLang(t, body)
	want := map[string]content.LanguageProgress{
		"en": {Lang: "en", Total: 2, InProgress: 2},
		"sv": {Lang: "sv", Total: 2, Done: 1, NeedsReview: 1, SourceChanged: 1},
	}
	if got["en"] != want["en"] || got["sv"] != want["sv"] {
		t.Fatalf("summary = %+v, want %+v", got, want)
	}

	if _, err := pool.Exec(t.Context(), `DELETE FROM entries WHERE lang = 'sv' AND translation_group = $1`, b); err != nil {
		t.Fatal(err)
	}
	_, body = request(t, app, http.MethodGet, "/api/v1/admin/translations/summary", adminToken, "")
	if sv := progressByLang(t, body)["sv"]; sv.NotStarted != 1 || sv.NeedsReview != 0 {
		t.Fatalf("sv after removing a translation = %+v, want 1 not started", sv)
	}
}

func dataOf[T any](t *testing.T, body []byte) T {
	t.Helper()
	var envelope struct{ Data T }
	if err := json.Unmarshal(body, &envelope); err != nil {
		t.Fatalf("decode %s: %v", body, err)
	}
	return envelope.Data
}

func progressByLang(t *testing.T, body []byte) map[string]content.LanguageProgress {
	t.Helper()
	out := map[string]content.LanguageProgress{}
	for _, p := range dataOf[[]content.LanguageProgress](t, body) {
		out[p.Lang] = p
	}
	return out
}
