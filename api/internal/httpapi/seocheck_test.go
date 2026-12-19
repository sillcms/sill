package httpapi_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/seocheck"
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
	id := uuid.New()
	var publishAt any
	if status == "scheduled" {
		publishAt = "2999-01-01T00:00:00Z"
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO entries (id, type, slug, lang, translation_group, status, title, body, seo, published_at, publish_at)
		VALUES ($1, $2, $3, 'en', $1, $4, $3, $5, $6, now(), $7)`, id, typ, slug, status, body, seo, publishAt); err != nil {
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
	if len(paged.Data) != 1 || paged.Total != got.Total {
		t.Errorf("limit=1 offset=1: %d entries, total %d; want 1 entry, total %d", len(paged.Data), paged.Total, got.Total)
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
	for _, role := range []string{"administrator", "contributor"} {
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
