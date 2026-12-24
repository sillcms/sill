package httpapi_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/seocheck"
	"gocms/api/internal/settings"
	"gocms/api/internal/testdb"
)

type seoCheckBody struct {
	Data    []seocheck.Entry `json:"data"`
	Total   int              `json:"total"`
	Checked int              `json:"checked"`
	Summary map[string]int   `json:"summary"`
}

func seoEntry(t *testing.T, pool *pgxpool.Pool, typ, slug, status, seo, body string) uuid.UUID {
	t.Helper()
	return seoEntryIn(t, pool, "en", typ, slug, nil, status, seo, body)
}

func seoEntryIn(t *testing.T, pool *pgxpool.Pool, lang, typ, slug string, author *uuid.UUID, status, seo, body string) uuid.UUID {
	t.Helper()
	id := uuid.New()
	var publishAt any
	if status == "scheduled" {
		publishAt = "2999-01-01T00:00:00Z"
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO entries (id, type, slug, lang, translation_group, status, title, body, seo, published_at, publish_at, author_id)
		VALUES ($1, $2, $3, $8, $1, $4, $3, $5, $6, now(), $7, $9)`, id, typ, slug, status, body, seo, publishAt, lang, author); err != nil {
		t.Fatal(err)
	}
	return id
}

func getSeoCheck(t *testing.T, do func(string) (int, []byte), query string) seoCheckBody {
	t.Helper()
	status, raw := do("/api/v1/admin/seo-check" + query)
	if status != http.StatusOK {
		t.Fatalf("GET seo-check%s = %d %s", query, status, raw)
	}
	var out seoCheckBody
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func flagsOf(body seoCheckBody, id uuid.UUID) ([]seocheck.Flag, bool) {
	for _, e := range body.Data {
		if e.ID == id {
			return e.Flags, true
		}
	}
	return nil, false
}

func hasFlag(flags []seocheck.Flag, code string) bool {
	return slices.ContainsFunc(flags, func(f seocheck.Flag) bool { return f.Code == code })
}

func TestSeoCheckLeavesOutEntriesWithoutAPage(t *testing.T) {
	app, pool := newApp(t)
	post := seoEntry(t, pool, "post", "post", "published", `{}`, `[]`)
	seoEntry(t, pool, "retired-type", "ada", "published", `{}`, `[]`)
	got := getSeoCheck(t, func(path string) (int, []byte) { return request(t, app, http.MethodGet, path, adminToken, "") }, "")
	if len(got.Data) != 1 || got.Data[0].ID != post {
		t.Errorf("checked entries = %+v, want only the post: the other entry has no page to check", got.Data)
	}
}

func TestSeoCheckFlagsPublishedEntries(t *testing.T) {
	app, pool := newApp(t)
	do := func(path string) (int, []byte) { return request(t, app, http.MethodGet, path, adminToken, "") }

	post := seoEntry(t, pool, "post", "no-description", "published", `{}`, `[]`)
	got := getSeoCheck(t, do, "")
	flags, ok := flagsOf(got, post)
	if !ok || !hasFlag(flags, seocheck.SEODescriptionMissing) {
		t.Fatalf("post without a description: flags %+v (listed %v), want %s", flags, ok, seocheck.SEODescriptionMissing)
	}
	if got.Summary[seocheck.SEODescriptionMissing] != 1 {
		t.Errorf("summary %s = %d, want 1", seocheck.SEODescriptionMissing, got.Summary[seocheck.SEODescriptionMissing])
	}

	if _, err := pool.Exec(t.Context(), `UPDATE entries SET seo = '{"description":"Now described"}' WHERE id = $1`, post); err != nil {
		t.Fatal(err)
	}
	flags, _ = flagsOf(getSeoCheck(t, do, ""), post)
	if hasFlag(flags, seocheck.SEODescriptionMissing) {
		t.Errorf("described post still flagged: %+v", flags)
	}

	hidden := seoEntry(t, pool, "page", "hidden", "published", `{"robots":"noindex"}`, `[]`)
	unlinked := seoEntry(t, pool, "page", "hidden-unlinked", "published", `{"robots":"noindex"}`, `[]`)
	menuID := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO menus (id, location, lang, name) VALUES ($1, 'main', 'en', 'Main')`, menuID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO menu_items (id, menu_id, position, label, entry_id) VALUES ($1, $2, 0, 'Hidden', $3)`, uuid.New(), menuID, hidden); err != nil {
		t.Fatal(err)
	}

	mediaID := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO media (id, storage_key, filename, mime, size, alt, sha256) VALUES ($1, 'k1.png', 'a.png', 'image/png', 1, '', 'x')`, mediaID); err != nil {
		t.Fatal(err)
	}
	withAltID := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO media (id, storage_key, filename, mime, size, alt, sha256) VALUES ($1, 'k2.png', 'b.png', 'image/png', 1, 'Library alt', 'y')`, withAltID); err != nil {
		t.Fatal(err)
	}
	images := seoEntry(t, pool, "post", "images", "published", `{}`,
		`[{"_type":"image","src":"/media/k1.png","alt":"","width":1,"height":1},{"_type":"image","src":"/media/k2.png","alt":"","width":1,"height":1}]`)

	got = getSeoCheck(t, do, "")
	flags, _ = flagsOf(got, hidden)
	if !hasFlag(flags, seocheck.NoindexLinkedFromMenu) || !hasFlag(flags, seocheck.NotInSitemap) {
		t.Errorf("noindex page in a menu: flags %+v, want %s and %s", flags, seocheck.NoindexLinkedFromMenu, seocheck.NotInSitemap)
	}
	if flags, _ := flagsOf(got, unlinked); hasFlag(flags, seocheck.NoindexLinkedFromMenu) {
		t.Errorf("noindex page in no menu flagged %s", seocheck.NoindexLinkedFromMenu)
	}
	flags, _ = flagsOf(got, images)
	i := slices.IndexFunc(flags, func(f seocheck.Flag) bool { return f.Code == seocheck.ImageAltMissing })
	if i < 0 || !slices.Equal(flags[i].MediaIDs, []uuid.UUID{mediaID}) {
		t.Errorf("image without alt: flags %+v, want %s naming only %s", flags, seocheck.ImageAltMissing, mediaID)
	}

	filtered := getSeoCheck(t, do, "?flag="+seocheck.NoindexLinkedFromMenu+"&type=page&lang=en")
	if filtered.Total != 1 || len(filtered.Data) != 1 || filtered.Data[0].ID != hidden {
		t.Errorf("flag filter = %+v, want only the linked noindex page", filtered)
	}
	paged := getSeoCheck(t, do, "?limit=1&offset=1")
	if len(paged.Data) != 1 || paged.Total != got.Total || len(got.Data) < 2 || paged.Data[0].ID != got.Data[1].ID {
		t.Errorf("limit=1 offset=1: %+v, want the second entry of the unpaged list (total %d) alone", paged, got.Total)
	}
	if status, _ := do("/api/v1/admin/seo-check?flag=bogus"); status != http.StatusUnprocessableEntity {
		t.Errorf("unknown flag status = %d, want 422", status)
	}
}

func TestSeoCheckListsOnlyPublishedEntries(t *testing.T) {
	app, pool := newApp(t)
	published := seoEntry(t, pool, "post", "live", "published", `{}`, `[]`)
	var hidden []uuid.UUID
	for _, status := range []string{"draft", "scheduled", "private", "trash"} {
		hidden = append(hidden, seoEntry(t, pool, "post", "status-"+status, status, `{}`, `[]`))
	}
	for _, role := range []string{"administrator", "editor"} {
		token := tokenForRole(t, pool, role)
		got := getSeoCheck(t, func(path string) (int, []byte) { return request(t, app, http.MethodGet, path, token, "") }, "")
		if _, ok := flagsOf(got, published); !ok {
			t.Errorf("%s: published entry missing", role)
		}
		for _, id := range hidden {
			if _, ok := flagsOf(got, id); ok {
				t.Errorf("%s: unpublished entry %s listed", role, id)
			}
		}
		if got.Checked != 1 {
			t.Errorf("%s: checked = %d, want 1", role, got.Checked)
		}
	}
}

func TestSeoCheckRefusesTokenWithoutEntriesRead(t *testing.T) {
	app, pool := newApp(t)
	store := auth.NewStore(pool)
	editor := testdb.User(t, pool, "editor")
	token := issue(t, store, editor, auth.NewToken{Name: "media", Scopes: []string{string(auth.CapMediaUpload)}})
	if status, body := request(t, app, http.MethodGet, "/api/v1/admin/seo-check", token, ""); status != http.StatusForbidden {
		t.Fatalf("GET seo-check without entries:read = %d %s, want 403", status, body)
	}
	reader := issue(t, store, editor, auth.NewToken{Name: "entries", Scopes: []string{string(auth.CapEntriesRead)}})
	if status, body := request(t, app, http.MethodGet, "/api/v1/admin/seo-check", reader, ""); status != http.StatusOK {
		t.Fatalf("GET seo-check with entries:read = %d %s, want 200", status, body)
	}
}

func tokenForRole(t *testing.T, pool *pgxpool.Pool, role string) string {
	t.Helper()
	token, _, err := auth.NewStore(pool).CreateToken(t.Context(), testdb.User(t, pool, role), "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func TestSeoCheckFiltersByLanguageAndTypeTogether(t *testing.T) {
	app, pool := newApp(t)
	do := func(path string) (int, []byte) { return request(t, app, http.MethodGet, path, adminToken, "") }
	if _, err := pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix) VALUES ('fr', 'fr') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	// Every entry carries the same flag, so only lang and type can narrow.
	var want uuid.UUID
	for _, lang := range []string{"en", "fr"} {
		for _, typ := range []string{"post", "page"} {
			id := seoEntryIn(t, pool, lang, typ, lang+"-"+typ, nil, "published", `{}`, `[]`)
			if lang == "fr" && typ == "page" {
				want = id
			}
		}
	}
	got := getSeoCheck(t, do, "?flag="+seocheck.SEODescriptionMissing+"&lang=fr&type=page")
	if got.Total != 1 || len(got.Data) != 1 || got.Data[0].ID != want {
		t.Errorf("lang=fr&type=page = %+v, want only the French page", got)
	}
	if got.Checked != 1 || got.Summary[seocheck.SEODescriptionMissing] != 1 {
		t.Errorf("checked %d, summary %d; want 1 and 1 for the filtered language and type", got.Checked, got.Summary[seocheck.SEODescriptionMissing])
	}
}

func TestSeoCheckLeavesOutInactiveLanguages(t *testing.T) {
	app, pool := newApp(t)
	if _, err := pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix, active) VALUES ('zu', 'zu', false) ON CONFLICT (code) DO UPDATE SET active = false`); err != nil {
		t.Fatal(err)
	}
	live := seoEntry(t, pool, "post", "live", "published", `{}`, `[]`)
	inactive := seoEntryIn(t, pool, "zu", "post", "zulu", nil, "published", `{}`, `[]`)
	got := getSeoCheck(t, func(path string) (int, []byte) { return request(t, app, http.MethodGet, path, adminToken, "") }, "")
	if _, ok := flagsOf(got, live); !ok {
		t.Error("entry in an active language missing")
	}
	if _, ok := flagsOf(got, inactive); ok {
		t.Error("entry in an inactive language listed")
	}
	if got.Checked != 1 || got.Summary[seocheck.SEODescriptionMissing] != 1 {
		t.Errorf("checked %d, summary %d; want 1 and 1 without the inactive language", got.Checked, got.Summary[seocheck.SEODescriptionMissing])
	}
}

func TestSeoCheckShowsOwnEntriesToCallersWhoCannotEditAny(t *testing.T) {
	app, pool := newApp(t)
	contributor := testdb.User(t, pool, "contributor")
	token, _, err := auth.NewStore(pool).CreateToken(t.Context(), contributor, "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	other := testdb.User(t, pool, "author")
	own := seoEntryIn(t, pool, "en", "post", "own", &contributor, "published", `{}`, `[]`)
	theirs := seoEntryIn(t, pool, "en", "post", "theirs", &other, "published", `{}`, `[]`)

	got := getSeoCheck(t, func(path string) (int, []byte) { return request(t, app, http.MethodGet, path, token, "") }, "")
	if _, ok := flagsOf(got, own); !ok {
		t.Error("contributor does not see their own entry")
	}
	if _, ok := flagsOf(got, theirs); ok {
		t.Error("contributor sees another author's entry")
	}
	if got.Checked != 1 || got.Total != 1 || got.Summary[seocheck.SEODescriptionMissing] != 1 {
		t.Errorf("contributor: checked %d, total %d, summary %d; want 1, 1 and 1", got.Checked, got.Total, got.Summary[seocheck.SEODescriptionMissing])
	}

	admin := getSeoCheck(t, func(path string) (int, []byte) { return request(t, app, http.MethodGet, path, adminToken, "") }, "")
	if admin.Checked != 2 || admin.Summary[seocheck.SEODescriptionMissing] != 2 {
		t.Errorf("administrator: checked %d, summary %d; want 2 and 2", admin.Checked, admin.Summary[seocheck.SEODescriptionMissing])
	}
}

// llms.txt lists the newest 50 posts of a language whoever wrote them, so a
// contributor's post behind 50 newer posts by others is left out, even though
// it is the only post in their own report.
func TestSeoCheckRanksLLMsTxtPostsOverEveryAuthor(t *testing.T) {
	app, pool := newApp(t)
	contributor := testdb.User(t, pool, "contributor")
	token, _, err := auth.NewStore(pool).CreateToken(t.Context(), contributor, "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	other := testdb.User(t, pool, "author")
	own := seoEntryIn(t, pool, "en", "post", "own", &contributor, "published", `{}`, `[]`)
	if _, err := pool.Exec(t.Context(), `UPDATE entries SET published_at = now() - interval '1 day' WHERE id = $1`, own); err != nil {
		t.Fatal(err)
	}
	for i := range 50 {
		seoEntryIn(t, pool, "en", "post", fmt.Sprintf("newer-%d", i), &other, "published", `{}`, `[]`)
	}

	got := getSeoCheck(t, func(path string) (int, []byte) { return request(t, app, http.MethodGet, path, token, "") }, "")
	flags, ok := flagsOf(got, own)
	if !ok || got.Checked != 1 || got.Total != 1 || len(got.Data) != 1 {
		t.Fatalf("contributor report = %+v, want only their own post", got)
	}
	if !hasFlag(flags, seocheck.NotInLLMsTxt) || got.Summary[seocheck.NotInLLMsTxt] != 1 {
		t.Errorf("own post flags %v, summary %d; want not_in_llms_txt counted once", flags, got.Summary[seocheck.NotInLLMsTxt])
	}
}

func TestSeoCheckFlagsAIUsageWiderThanTheSite(t *testing.T) {
	app, pool := newApp(t, func(d *httpapi.Deps) {
		d.Settings.AIPolicyDefault = settings.AIPolicyDefault{Search: true, AIInput: true}
	})
	do := func(path string) (int, []byte) { return request(t, app, http.MethodGet, path, adminToken, "") }
	entries := map[string]uuid.UUID{}
	for name, seo := range map[string]string{
		"train-yes":  `{"ai_usage":{"ai_train":true}}`,
		"train-no":   `{"ai_usage":{"ai_train":false}}`,
		"absent":     `{}`,
		"input-yes":  `{"ai_usage":{"ai_input":true}}`,
		"search-yes": `{"ai_usage":{"search":true}}`,
	} {
		entries[name] = seoEntry(t, pool, "post", name, "published", seo, `[]`)
	}
	for _, step := range []struct {
		name, stored string
		want         []string
	}{
		{"environment reserves training", `{}`, []string{"train-yes"}},
		{"stored policy allows training", `{"ai_policy":{"ai_train":true}}`, nil},
		{"stored policy reserves input", `{"ai_policy":{"ai_train":true,"ai_input":false}}`, []string{"input-yes"}},
		{"unreadable policy", `{"ai_policy":"yes"}`, []string{"train-yes", "input-yes", "search-yes"}},
	} {
		if _, err := pool.Exec(t.Context(), `INSERT INTO site_settings (id, agent_settings) VALUES (true, $1::jsonb)
			ON CONFLICT (id) DO UPDATE SET agent_settings = EXCLUDED.agent_settings`, step.stored); err != nil {
			t.Fatal(err)
		}
		got := getSeoCheck(t, do, "?flag="+seocheck.AIUsageWiderThanSite)
		if got.Total != len(step.want) || got.Summary[seocheck.AIUsageWiderThanSite] != len(step.want) {
			t.Errorf("%s: total %d, summary %d, want %d", step.name, got.Total, got.Summary[seocheck.AIUsageWiderThanSite], len(step.want))
		}
		for name, id := range entries {
			if _, listed := flagsOf(got, id); listed != slices.Contains(step.want, name) {
				t.Errorf("%s: %s listed = %v", step.name, name, listed)
			}
		}
	}
}

// The renderer reads og_image only in lower case and a save refuses this
// address, so an entry stored before that check has no share image.
func TestSeoCheckIgnoresAStoredShareImageThatASaveRefuses(t *testing.T) {
	app, pool := newApp(t)
	old := seoEntry(t, pool, "post", "old", "published", `{"OG_Image":"data:image/png;base64,AAAA"}`, `[]`)
	got := getSeoCheck(t, func(path string) (int, []byte) { return request(t, app, http.MethodGet, path, adminToken, "") }, "")
	if flags, _ := flagsOf(got, old); !hasFlag(flags, seocheck.ShareImageMissing) {
		t.Fatalf("flags = %v, want %s", flags, seocheck.ShareImageMissing)
	}
}
