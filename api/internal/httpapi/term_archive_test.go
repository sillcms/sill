package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/terms"
	"gocms/api/internal/testdb"
)

func TestPublicTermArchiveReturnsTermAndTranslations(t *testing.T) {
	app, pool := testApp(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `INSERT INTO languages (code, url_prefix) VALUES ('de', 'de') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatalf("ensure de language: %v", err)
	}
	termStore := terms.NewStore(pool, &testdb.Notifier{})
	english, err := termStore.Create(ctx, terms.Input{Taxonomy: "category", Lang: "en", Slug: termSlug("archive"), Name: "Archive"})
	if err != nil {
		t.Fatalf("create english term: %v", err)
	}
	group := english.TranslationGroup
	german, err := termStore.Create(ctx, terms.Input{Taxonomy: "category", Lang: "de", Slug: termSlug("archiv"), Name: "Archiv", TranslationGroup: &group,
		SEO: json.RawMessage(`{"robots":"NoIndex, follow"}`)})
	if err != nil {
		t.Fatalf("create german term: %v", err)
	}
	other, err := termStore.Create(ctx, terms.Input{Taxonomy: "category", Lang: "de", Slug: termSlug("anders"), Name: "Anders"})
	if err != nil {
		t.Fatalf("create unrelated term: %v", err)
	}
	t.Cleanup(func() {
		for _, id := range []uuid.UUID{english.ID, german.ID, other.ID} {
			_, _ = pool.Exec(context.Background(), `DELETE FROM terms WHERE id = $1`, id)
		}
	})

	editor, err := auth.NewStore(pool).CreateUser(ctx, uuid.NewString()+"@example.test", "Editor", auth.RoleEditor)
	if err != nil {
		t.Fatalf("create editor: %v", err)
	}
	entries := content.NewStore(pool, &testdb.Notifier{})
	entry, err := entries.Create(ctx, content.Input{Type: "post", Slug: termSlug("archived"), Lang: "en", Title: "Archived"}, &editor)
	if err != nil {
		t.Fatalf("create entry: %v", err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM entries WHERE id = $1`, entry.ID) })
	if err := termStore.SetEntryTerms(ctx, entry.ID, []uuid.UUID{english.ID}); err != nil {
		t.Fatalf("assign term: %v", err)
	}
	if _, err := entries.SetStatus(ctx, entry.ID, "published"); err != nil {
		t.Fatalf("publish entry: %v", err)
	}

	public := ""
	status, raw := apiRequest(t, app, http.MethodGet, "/api/public/v1/terms/category/en/"+english.Slug+"/entries", public, nil)
	if status != fiber.StatusOK {
		t.Fatalf("archive status = %d body %s, want 200", status, raw)
	}
	var archive struct {
		Data         []content.Entry     `json:"data"`
		Term         terms.CountedTerm   `json:"term"`
		Translations []terms.Translation `json:"translations"`
	}
	if err := json.Unmarshal(raw, &archive); err != nil {
		t.Fatalf("decode archive: %v", err)
	}
	if archive.Term.ID != english.ID || archive.Term.Name != "Archive" {
		t.Fatalf("archive term = %+v, want %s", archive.Term, english.ID)
	}
	if len(archive.Data) != 1 || archive.Data[0].ID != entry.ID {
		t.Fatalf("archive entries = %+v, want %s", archive.Data, entry.ID)
	}
	want := terms.Translation{ID: german.ID, Lang: "de", Slug: german.Slug, Robots: "NoIndex, follow"}
	if len(archive.Translations) != 1 || archive.Translations[0] != want {
		t.Fatalf("archive translations = %+v, want [%+v]", archive.Translations, want)
	}
	if archive.Term.Count != 1 {
		t.Fatalf("archive term count = %d, want 1", archive.Term.Count)
	}

	// Rows saved before robots was validated can still hold a non-string value.
	if _, err := pool.Exec(ctx, `UPDATE terms SET seo = '{"robots":true}' WHERE id = $1`, german.ID); err != nil {
		t.Fatalf("store legacy seo: %v", err)
	}
	status, raw = apiRequest(t, app, http.MethodGet, "/api/public/v1/terms/category/en/"+english.Slug+"/entries", public, nil)
	if status != fiber.StatusOK {
		t.Fatalf("archive with legacy translation status = %d body %s, want 200", status, raw)
	}
	archive.Translations = nil
	if err := json.Unmarshal(raw, &archive); err != nil {
		t.Fatalf("decode archive with legacy translation: %v", err)
	}
	want.Robots = ""
	if len(archive.Translations) != 1 || archive.Translations[0] != want {
		t.Fatalf("legacy archive translations = %+v, want [%+v]", archive.Translations, want)
	}

	status, raw = apiRequest(t, app, http.MethodGet, "/api/public/v1/terms/category/de/"+german.Slug+"/entries", public, nil)
	if status != fiber.StatusOK {
		t.Fatalf("german archive status = %d body %s, want 200", status, raw)
	}
	archive.Translations = nil
	if err := json.Unmarshal(raw, &archive); err != nil {
		t.Fatalf("decode german archive: %v", err)
	}
	want = terms.Translation{ID: english.ID, Lang: "en", Slug: english.Slug, Count: 1}
	if len(archive.Translations) != 1 || archive.Translations[0] != want {
		t.Fatalf("german archive translations = %+v, want [%+v]", archive.Translations, want)
	}
	if archive.Term.ID != german.ID || archive.Term.Count != 0 {
		t.Fatalf("german archive term = %+v, want %s with count 0", archive.Term, german.ID)
	}

	status, raw = apiRequest(t, app, http.MethodGet, "/api/public/v1/terms/category/en/"+termSlug("missing")+"/entries", public, nil)
	if status != fiber.StatusNotFound {
		t.Fatalf("unknown term archive status = %d body %s, want 404", status, raw)
	}
}
