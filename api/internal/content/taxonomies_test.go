package content_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/testdb"
)

// The published hash was the one of the types alone before a model could have
// taxonomies, so a server that declares none finds its own model recorded.
func TestServerWithoutTaxonomiesPublishesNothingAtItsStart(t *testing.T) {
	pool := testdb.Open(t)
	types, err := json.Marshal(content.DeclaredModel().Manifest().Types)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(types)
	if _, err := pool.Exec(t.Context(), `INSERT INTO purge_generations (tag, generation) VALUES ('site', 1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO published_content_model (hash, pending) VALUES ($1, false)`, hex.EncodeToString(sum[:])); err != nil {
		t.Fatal(err)
	}
	notify := &testdb.Notifier{}
	start := func(store *content.Store) [][]string {
		t.Helper()
		notify.Reset()
		if err := store.NoteModelChange(t.Context()); err != nil {
			t.Fatal(err)
		}
		if err := store.PublishModelChange(t.Context()); err != nil {
			t.Fatal(err)
		}
		return notify.Calls()
	}
	if calls := start(content.NewStore(pool, notify)); len(calls) != 0 {
		t.Errorf("the start published %v, want nothing", calls)
	}
	if calls := start(content.NewStore(pool, notify).WithModel(testdb.TaxonomyModel(t, testdb.Topic))); len(calls) != 1 {
		t.Errorf("the start with a taxonomy published %v, want the site once", calls)
	}
}

func TestEntryListAndPurgeWithDeclaredTaxonomies(t *testing.T) {
	pool := testdb.Open(t)
	notify := &testdb.Notifier{}
	store := content.NewStore(pool, notify).WithModel(testdb.TaxonomyModel(t, testdb.Topic))
	admin := &auth.User{ID: testdb.User(t, pool, "administrator"), Role: auth.RoleAdministrator}
	entry, err := store.Create(t.Context(), content.Input{Type: "event", Slug: "launch", Lang: "en", Title: "Launch"}, admin)
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]uuid.UUID{}
	for _, taxonomy := range []string{"category", "tag", "topic"} {
		id := uuid.New()
		ids[taxonomy] = id
		if _, err := pool.Exec(t.Context(), `INSERT INTO terms (id, taxonomy, lang, slug, name, translation_group) VALUES ($1, $2, 'en', 'x', 'X', $1)`, id, taxonomy); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(t.Context(), `INSERT INTO entry_terms (entry_id, term_id) VALUES ($1, $2)`, entry.ID, id); err != nil {
			t.Fatal(err)
		}
	}
	for taxonomy, want := range map[string]int{"category": 1, "tag": 1, "topic": 0} {
		id := ids[taxonomy]
		page, err := store.ListPage(t.Context(), content.ListFilter{Tag: &id})
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Data) != want {
			t.Errorf("entries filtered by a %s = %d, want %d", taxonomy, len(page.Data), want)
		}
		if want == 1 && (len(page.Data[0].Tags) != 1 || len(page.Data[0].Categories) != 1 || len(page.TagCounts) != 1 || len(page.CategoryCounts) != 1) {
			t.Errorf("list row = %+v, want one tag and one category and no topic", page.Data[0])
		}
	}

	if _, err := store.SetStatusAs(t.Context(), entry.ID, "published", nil, admin); err != nil {
		t.Fatal(err)
	}
	notify.Reset()
	draft, err := store.Save(t.Context(), entry.ID, content.Input{Type: "page", Slug: "launch", Lang: "en", Title: "Launch"}, admin, content.SaveOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.PublishDraft(t.Context(), entry.ID, draft.Version, admin); err != nil {
		t.Fatal(err)
	}
	if tags := notify.Tags(); !slices.Contains(tags, "term:"+ids["topic"].String()) {
		t.Errorf("an event that became a page purged %v, want the topic whose archive it left", tags)
	}
}
