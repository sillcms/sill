package terms_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"

	"gocms/api/internal/model"
	"gocms/api/internal/terms"
	"gocms/api/internal/testdb"
)

func archiveVisibilityModel(t *testing.T) *model.Model {
	t.Helper()
	declare := func(key, pattern string) model.Type {
		return model.Type{Key: key, Label: key, Singular: key, Plural: key + "s", Icon: "box", URLPattern: pattern, ListColumns: []string{"title"}}
	}
	m, err := model.New(declare("post", "/blog/{slug}"), declare("talk", ""))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestPublicTermArchivePagesOnlyEntriesWithPages(t *testing.T) {
	pool := testdb.Open(t)
	store := terms.NewStore(pool, &testdb.Notifier{}).WithModel(archiveVisibilityModel(t))
	term, err := store.Create(t.Context(), validInput(uniqueSlug("archive"), "en"))
	if err != nil {
		t.Fatalf("create term: %v", err)
	}
	insert := func(typ, slug string, publishedAt time.Time) {
		t.Helper()
		id := uuid.New()
		if _, err := pool.Exec(t.Context(), `INSERT INTO entries (id, type, slug, lang, translation_group, title, status, published_at)
			VALUES ($1, $2, $3, 'en', $4, $5, 'published', $6)`, id, typ, slug, uuid.New(), "Entry "+slug, publishedAt); err != nil {
			t.Fatalf("insert %s: %v", slug, err)
		}
		if _, err := pool.Exec(t.Context(), `INSERT INTO entry_terms (entry_id, term_id) VALUES ($1, $2)`, id, term.ID); err != nil {
			t.Fatalf("assign %s: %v", slug, err)
		}
	}
	start := time.Date(2026, time.January, 1, 12, 0, 0, 0, time.UTC)
	insert("post", "visible-post", start)
	for i := range 10 {
		insert("talk", fmt.Sprintf("pageless-talk-%02d", i), start.Add(time.Duration(i+1)*time.Hour))
	}

	entries, more, err := store.ListEntriesKeyset(t.Context(), term.ID, 10, 0, nil)
	if err != nil {
		t.Fatalf("ListEntriesKeyset: %v", err)
	}
	if len(entries) != 1 || entries[0].Type != "post" || more {
		t.Fatalf("first archive page has %d entries, more %v; want only the post and no next page", len(entries), more)
	}
	count, err := store.PublishedCount(t.Context(), term)
	if err != nil {
		t.Fatalf("PublishedCount: %v", err)
	}
	if count != 1 {
		t.Fatalf("archive count = %d, want 1", count)
	}
	listed, _, err := store.ListPublicKeyset(t.Context(), "category", "en", 100, nil)
	if err != nil {
		t.Fatalf("ListPublicKeyset: %v", err)
	}
	if len(listed) != 1 || listed[0].Count != 1 {
		t.Fatalf("term list count = %+v, want the one entry with a page", listed)
	}
}
