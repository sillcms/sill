package httpapi_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/settings"
	"gocms/api/internal/testdb"
)

func setupChecklist(t *testing.T, do func(method, path, token string) (int, []byte), token string) settings.Setup {
	t.Helper()
	status, raw := do(http.MethodGet, "/api/v1/admin/setup", token)
	if status != http.StatusOK {
		t.Fatalf("GET /setup = %d %s", status, raw)
	}
	var body struct {
		Data settings.Setup `json:"data"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatal(err)
	}
	return body.Data
}

func doneKeys(s settings.Setup) []string {
	keys := []string{}
	for _, it := range s.Items {
		if it.Done {
			keys = append(keys, it.Key)
		}
	}
	return keys
}

func userToken(t *testing.T, pool *pgxpool.Pool, role string) (uuid.UUID, string) {
	t.Helper()
	id := testdb.User(t, pool, role)
	token, _, err := auth.NewStore(pool).CreateToken(t.Context(), id, "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	return id, token
}

// onlyEnglish removes the languages other tests left behind, so the site has
// the one default language a fresh database has.
func onlyEnglish(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	var extra []string
	if err := pool.QueryRow(t.Context(), `SELECT COALESCE(array_agg(code), '{}') FROM languages WHERE code <> 'en'`).Scan(&extra); err != nil {
		t.Fatal(err)
	}
	testdb.RemoveLanguages(t, pool, extra...)
}

func TestSetupChecklist(t *testing.T) {
	app, pool := newApp(t, func(d *httpapi.Deps) { d.Settings = settings.NewStore(d.Pool, &testdb.Notifier{}) })
	ctx := t.Context()
	onlyEnglish(t, pool)
	t.Cleanup(func() { testdb.RemoveLanguages(t, pool, "de") })
	do := func(method, path, token string) (int, []byte) { return request(t, app, method, path, token, "") }

	fresh := setupChecklist(t, do, adminToken)
	var keys, links []string
	for _, it := range fresh.Items {
		keys = append(keys, it.Key)
		link := "null"
		if it.Link != nil {
			link = *it.Link
		}
		links = append(links, link)
	}
	if want := []string{"site_address", "languages", "two_step", "invite", "analytics", "first_post"}; !slices.Equal(keys, want) {
		t.Fatalf("keys = %v, want %v", keys, want)
	}
	if want := []string{"/settings", "/settings/languages", "/account/security", "/users?tab=invites", "/integrations", "/entries"}; !slices.Equal(links, want) {
		t.Fatalf("links = %v, want %v", links, want)
	}
	if got := doneKeys(fresh); len(got) != 0 || fresh.Complete || fresh.Dismissed {
		t.Fatalf("fresh checklist done = %v complete = %v dismissed = %v, want nothing done", got, fresh.Complete, fresh.Dismissed)
	}
	if fresh.HasHomepage {
		t.Fatal("fresh checklist reports a homepage")
	}
	if _, err := pool.Exec(ctx, `INSERT INTO entries (id, translation_group, type, slug, lang, title, status, published_at)
		VALUES (gen_random_uuid(), gen_random_uuid(), 'page', 'home', 'en', 'Home', 'published', now())`); err != nil {
		t.Fatal(err)
	}
	if !setupChecklist(t, do, adminToken).HasHomepage {
		t.Fatal("the checklist does not report the published page with slug home")
	}
	if _, err := pool.Exec(ctx, `UPDATE entries SET status = 'draft', published_at = NULL WHERE type = 'page' AND slug = 'home'`); err != nil {
		t.Fatal(err)
	}

	if _, err := pool.Exec(ctx, `INSERT INTO languages (code, url_prefix) VALUES ('de', 'de') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	admin := auth.User{Role: auth.RoleAdministrator}
	if err := pool.QueryRow(ctx, `SELECT id FROM users WHERE role = 'administrator'`).Scan(&admin.ID); err != nil {
		t.Fatal(err)
	}
	e, err := content.NewStore(pool, &testdb.Notifier{}).Create(ctx, content.Input{Type: "post", Slug: "hello", Lang: "en", Title: "Hello"}, &admin)
	if err != nil {
		t.Fatal(err)
	}
	if got := doneKeys(setupChecklist(t, do, adminToken)); !slices.Equal(got, []string{"languages"}) {
		t.Fatalf("after adding de, done = %v, want [languages] (a draft post is not a first post)", got)
	}
	if _, err := pool.Exec(ctx, `UPDATE entries SET status = 'published', published_at = now() WHERE id = $1`, e.ID); err != nil {
		t.Fatal(err)
	}
	editorID, editorToken := userToken(t, pool, "editor")
	if got := doneKeys(setupChecklist(t, do, adminToken)); !slices.Equal(got, []string{"languages", "invite", "first_post"}) {
		t.Fatalf("after publishing and a second user, done = %v", got)
	}

	if _, err := pool.Exec(ctx, `INSERT INTO user_totp (user_id, secret_ciphertext, recovery_code_hashes, enabled)
		SELECT id, 'unused-ciphertext', '[]'::jsonb, true FROM users WHERE id <> $1`, editorID); err != nil {
		t.Fatal(err)
	}
	if got := doneKeys(setupChecklist(t, do, adminToken)); !slices.Contains(got, "two_step") {
		t.Errorf("admin with an authenticator app: done = %v, want two_step", got)
	}
	if got := doneKeys(setupChecklist(t, do, editorToken)); slices.Contains(got, "two_step") {
		t.Errorf("editor without one: done = %v, want no two_step", got)
	}

	if status, raw := do(http.MethodPost, "/api/v1/admin/setup/dismiss", editorToken); status != http.StatusForbidden {
		t.Fatalf("editor dismiss = %d %s, want 403", status, raw)
	}
	if setupChecklist(t, do, editorToken).Dismissed {
		t.Fatal("an editor's refused dismiss hid the checklist")
	}
	if status, raw := do(http.MethodPost, "/api/v1/admin/setup/dismiss", adminToken); status != http.StatusOK {
		t.Fatalf("admin dismiss = %d %s", status, raw)
	}
	if !setupChecklist(t, do, editorToken).Dismissed {
		t.Fatal("dismissed = false for the editor after an administrator dismissed the checklist")
	}
}

// A limited token does not learn from the checklist whether its owner has a second
// step, not from complete either.
func TestSetupChecklistOfALimitedToken(t *testing.T) {
	app, pool := newApp(t, func(d *httpapi.Deps) { d.Settings = settings.NewStore(d.Pool, &testdb.Notifier{}) })
	onlyEnglish(t, pool)
	owner := testdb.User(t, pool, "administrator")
	limited := scopedToken(t, pool, owner, auth.CapEntriesRead, auth.CapSettingsManage)
	do := func(method, path, token string) (int, []byte) { return request(t, app, method, path, token, "") }
	for _, sql := range []string{
		`INSERT INTO site_settings (id, site_url) VALUES (true, 'https://example.test')`,
		`INSERT INTO integrations (provider, status) VALUES ('analytics', 'connected')`,
		`INSERT INTO entries (id, translation_group, type, slug, lang, title, status, published_at) VALUES (gen_random_uuid(), gen_random_uuid(), 'post', 'hello', 'en', 'Hello', 'published', now())`,
	} {
		if _, err := pool.Exec(t.Context(), sql); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{"site_address", "languages", "invite", "analytics", "first_post"}
	status, body := do(http.MethodPost, "/api/v1/admin/setup/dismiss", limited)
	if status != http.StatusOK || strings.Contains(string(body), "two_step") {
		t.Errorf("dismiss = %d %s, want 200 without two_step", status, body)
	}
	for _, secondStep := range []bool{false, true} {
		if secondStep {
			addTestAuthenticator(t, pool, owner, true)
		}
		got := setupChecklist(t, do, limited)
		if !slices.Equal(doneKeys(got), want) || len(got.Items) != len(want) || !got.Complete {
			t.Errorf("with a second step %t = %+v, want %v, all done and complete", secondStep, got, want)
		}
	}
}

func TestSetupLanguagesDoneOnceDismissed(t *testing.T) {
	app, pool := newApp(t, func(d *httpapi.Deps) { d.Settings = settings.NewStore(d.Pool, &testdb.Notifier{}) })
	onlyEnglish(t, pool)
	do := func(method, path, token string) (int, []byte) { return request(t, app, method, path, token, "") }
	if status, raw := do(http.MethodPost, "/api/v1/admin/setup/dismiss", adminToken); status != http.StatusOK {
		t.Fatalf("dismiss = %d %s", status, raw)
	}
	if got := doneKeys(setupChecklist(t, do, adminToken)); !slices.Equal(got, []string{"languages"}) {
		t.Fatalf("done = %v, want [languages] on a one-language site after dismiss", got)
	}
}

func TestSetupLanguagesNeedsActiveSecondLanguage(t *testing.T) {
	app, pool := newApp(t, func(d *httpapi.Deps) { d.Settings = settings.NewStore(d.Pool, &testdb.Notifier{}) })
	onlyEnglish(t, pool)
	t.Cleanup(func() { testdb.RemoveLanguages(t, pool, "de") })
	do := func(method, path, token string) (int, []byte) { return request(t, app, method, path, token, "") }
	if _, err := pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix, active) VALUES ('de', 'de', false)`); err != nil {
		t.Fatal(err)
	}
	if got := doneKeys(setupChecklist(t, do, adminToken)); slices.Contains(got, "languages") {
		t.Fatalf("done = %v, want no languages while the second language is inactive", got)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE languages SET active = true WHERE code = 'de'`); err != nil {
		t.Fatal(err)
	}
	if got := doneKeys(setupChecklist(t, do, adminToken)); !slices.Contains(got, "languages") {
		t.Fatalf("done = %v, want languages once the second language is active", got)
	}
}

func TestSetupAnalyticsDoneAfterConnect(t *testing.T) {
	app, _ := newApp(t, func(d *httpapi.Deps) { d.Settings = settings.NewStore(d.Pool, &testdb.Notifier{}) })
	t.Cleanup(func() {
		request(t, app, http.MethodPut, "/api/v1/admin/integrations/analytics", adminToken, `{"provider":null}`)
	})
	if status, raw := request(t, app, http.MethodPut, "/api/v1/admin/integrations/analytics", adminToken, `{"provider":"plausible","site_id":"example.com"}`); status != http.StatusOK {
		t.Fatalf("connect = %d %s", status, raw)
	}
	_, raw := request(t, app, http.MethodGet, "/api/v1/admin/setup", adminToken, "")
	if !strings.Contains(string(raw), `{"key":"analytics","done":true,"link":"/integrations"}`) {
		t.Fatalf("setup after connecting analytics = %s, want analytics done with link /integrations", raw)
	}
}
