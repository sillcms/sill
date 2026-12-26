package terms_test

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/content"
	"gocms/api/internal/model"
	"gocms/api/internal/redirects"
	"gocms/api/internal/terms"
	"gocms/api/internal/testdb"
)

// tagEntry stores a published entry of type typ with the terms, past the checks
// that refuse a term its type does not cover.
func tagEntry(t *testing.T, pool *pgxpool.Pool, typ string, ids ...uuid.UUID) uuid.UUID {
	t.Helper()
	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO entries (id, type, slug, lang, translation_group, title, status, published_at)
		VALUES ($1, $2, $3, 'en', $1, 'Entry', 'published', now())`, id, typ, uniqueSlug(typ)); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO entry_terms (entry_id, term_id) SELECT $1, unnest($2::uuid[])`, id, ids); err != nil {
		t.Fatal(err)
	}
	return id
}

func slugsOf(list []terms.Term) string {
	slugs := []string{}
	for _, term := range list {
		slugs = append(slugs, term.Slug)
	}
	return strings.Join(slugs, " ")
}

// Every read of the store gives the same answer about an event, which has the
// topic, and a page, whose stored topic does not count.
func TestEveryReadCountsOnlyCoveredTerms(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	open := func(taxonomies ...model.Taxonomy) *terms.Store {
		return terms.NewStore(pool, &testdb.Notifier{}).WithModel(testdb.TaxonomyModel(t, taxonomies...))
	}
	declared := open(testdb.Topic)
	create := func(taxonomy, slug string) terms.Term {
		t.Helper()
		term, err := declared.Create(ctx, terms.Input{Taxonomy: taxonomy, Lang: "en", Slug: slug, Name: slug})
		if err != nil {
			t.Fatal(err)
		}
		return term
	}
	topic, news := create("topic", "climate"), create("category", "news")
	event, page := tagEntry(t, pool, "event", topic.ID, news.ID), tagEntry(t, pool, "page", topic.ID, news.ID)

	// The answers of a store about the topic, with its entries counted.
	reads := func(s *terms.Store) map[string]string {
		t.Helper()
		out := map[string]string{}
		note := func(name string, err error, value any) {
			if err != nil {
				value = err
			}
			out[name] = fmt.Sprint(value)
		}
		_, err := s.Get(ctx, topic.ID)
		note("Get", err, "found")
		_, err = s.GetPublic(ctx, "topic", "en", "climate")
		note("GetPublic", err, "found")
		all, err := s.List(ctx, "", "", 0, 0)
		note("List", err, slugsOf(all))
		admin, total, err := s.ListAdmin(ctx, terms.AdminFilter{})
		counts := []string{fmt.Sprint(total)}
		for _, term := range admin {
			counts = append(counts, fmt.Sprintf("%s=%d", term.Slug, term.EntryCount))
		}
		note("ListAdmin", err, strings.Join(counts, " "))
		counts = nil
		public, _, err := s.ListPublicKeyset(ctx, "", "en", 0, nil)
		for _, term := range public {
			counts = append(counts, fmt.Sprintf("%s=%d", term.Slug, term.Count))
		}
		note("ListPublicKeyset", err, strings.Join(counts, " "))
		known, err := s.HasPublicCursor(ctx, terms.PublicCursor{Taxonomy: "topic", Name: "climate", ID: topic.ID})
		note("HasPublicCursor", err, known)
		n, err := s.PublishedCount(ctx, topic)
		note("PublishedCount", err, n)
		archive, _, err := s.ListEntriesKeyset(ctx, topic.ID, 0, 0, nil)
		note("ListEntriesKeyset", err, len(archive))
		n, err = s.SitemapArchivePages(ctx, true, true)
		note("SitemapArchivePages", err, n)
		of := func(entry uuid.UUID) string {
			assigned, err := s.EntryTerms(ctx, entry)
			if err != nil {
				return err.Error()
			}
			return slugsOf(assigned)
		}
		note("EntryTerms", nil, of(event)+", "+of(page))
		summaries, err := s.SummariesForEntries(ctx, []uuid.UUID{event, page})
		note("SummariesForEntries", err, fmt.Sprint(len(summaries[event]), len(summaries[page])))
		return out
	}

	eventsOnly, noArchive := testdb.Topic, testdb.Topic
	eventsOnly.Types, noArchive.URLPattern = []string{"event"}, ""
	postsOnly := testdb.Topic
	postsOnly.Types = []string{"post"}
	shown := map[string]string{
		"Get": "found", "GetPublic": "found", "List": "news climate", "ListAdmin": "2 news=2 climate=1", "ListPublicKeyset": "news=2 climate=1",
		"HasPublicCursor": "true", "PublishedCount": "1", "ListEntriesKeyset": "1", "SitemapArchivePages": "1",
		"EntryTerms": "news climate, news", "SummariesForEntries": "2 1",
	}
	but := func(changes map[string]string) map[string]string {
		out := map[string]string{}
		for name, value := range shown {
			out[name] = value
		}
		for name, value := range changes {
			out[name] = value
		}
		return out
	}
	uncovered := map[string]string{
		"ListAdmin": "2 news=2 climate=0", "ListPublicKeyset": "news=2 climate=0", "PublishedCount": "0", "ListEntriesKeyset": "0",
		"SitemapArchivePages": "0", "EntryTerms": "news, news", "SummariesForEntries": "1 1",
	}
	for _, tc := range []struct {
		name  string
		store *terms.Store
		want  map[string]string
	}{
		{"declared", declared, shown},
		{"declared for events only", open(eventsOnly), shown},
		{"declared without archives", open(noArchive), but(map[string]string{"SitemapArchivePages": "0"})},
		{"declared for another type", open(postsOnly), but(uncovered)},
		{"not declared", open(), but(map[string]string{
			"Get": "not found", "GetPublic": "not found", "List": "news", "ListAdmin": "1 news=2", "ListPublicKeyset": "news=2",
			"HasPublicCursor": "false", "PublishedCount": "0", "ListEntriesKeyset": "0", "SitemapArchivePages": "0",
			"EntryTerms": "news, news", "SummariesForEntries": "1 1",
		})},
	} {
		got := reads(tc.store)
		for name, want := range tc.want {
			if got[name] != want {
				t.Errorf("%s: %s = %q, want %q", tc.name, name, got[name], want)
			}
		}
	}
}

func TestTranslationCountsLeaveOutHiddenTerms(t *testing.T) {
	pool := testdb.Open(t)
	store := terms.NewStore(pool, &testdb.Notifier{}).WithModel(testdb.TaxonomyModel(t, testdb.Topic))
	topic, err := store.Create(t.Context(), terms.Input{Taxonomy: "topic", Lang: "en", Slug: "climate", Name: "Climate"})
	if err != nil {
		t.Fatal(err)
	}
	tagEntry(t, pool, "event", topic.ID)
	tagEntry(t, pool, "page", topic.ID)
	german := terms.Term{ID: uuid.New(), Taxonomy: "topic", Lang: "de", TranslationGroup: topic.TranslationGroup}
	list, err := store.Translations(t.Context(), german)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Count != 1 {
		t.Errorf("translations = %+v, want one that counts the event only", list)
	}
}

func TestReplacingTermsKeepsHiddenOnes(t *testing.T) {
	pool := testdb.Open(t)
	store := terms.NewStore(pool, &testdb.Notifier{}).WithModel(testdb.TaxonomyModel(t, testdb.Topic))
	create := func(taxonomy string) uuid.UUID {
		t.Helper()
		term, err := store.Create(t.Context(), terms.Input{Taxonomy: taxonomy, Lang: "en", Slug: "x", Name: "X"})
		if err != nil {
			t.Fatal(err)
		}
		return term.ID
	}
	topic, category, tag := create("topic"), create("category"), create("tag")
	page := tagEntry(t, pool, "page", topic, category)
	// What an import calls, so it keeps them as well.
	if err := pgx.BeginFunc(t.Context(), pool, func(tx pgx.Tx) error {
		return store.SetEntryTermsTx(t.Context(), tx, page, []uuid.UUID{tag})
	}); err != nil {
		t.Fatal(err)
	}
	stored, err := storedTerms(t, pool, page)
	if err != nil {
		t.Fatal(err)
	}
	if len(stored) != 2 || !slices.Contains(stored, topic) || !slices.Contains(stored, tag) {
		t.Errorf("stored terms = %v, want the hidden topic %v and the tag %v", stored, topic, tag)
	}
	if err := store.SetEntryTermsFrom(t.Context(), page, nil, terms.TermsVersion([]uuid.UUID{tag})); err != nil {
		t.Errorf("a save with the version of the shown terms: %v", err)
	}
}

func TestStoredParentsOfAFlatTaxonomyAreIgnored(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	nested := terms.NewStore(pool, &testdb.Notifier{}).WithModel(testdb.TaxonomyModel(t, testdb.Topic))
	parent, err := nested.Create(ctx, terms.Input{Taxonomy: "topic", Lang: "en", Slug: "science", Name: "Science"})
	if err != nil {
		t.Fatal(err)
	}
	in := terms.Input{Taxonomy: "topic", Lang: "en", Slug: "climate", Name: "Climate", ParentID: &parent.ID}
	child, err := nested.Create(ctx, in)
	if err != nil {
		t.Fatal(err)
	}

	topic := testdb.Topic
	topic.Nested = false
	flat := terms.NewStore(pool, &testdb.Notifier{}).WithModel(testdb.TaxonomyModel(t, topic))
	got, err := flat.Get(ctx, child.ID)
	if err != nil {
		t.Fatal(err)
	}
	admin, _, err := flat.ListAdmin(ctx, terms.AdminFilter{Q: "climate"})
	if err != nil {
		t.Fatal(err)
	}
	public, _, err := flat.ListPublicKeyset(ctx, "topic", "en", 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	for name, id := range map[string]*uuid.UUID{"Get": got.ParentID, "ListAdmin": admin[0].ParentID, "ListPublicKeyset": public[0].ParentID} {
		if id != nil {
			t.Errorf("%s returned the stored parent %v, want none", name, id)
		}
	}
	if back, err := nested.Get(ctx, child.ID); err != nil || back.ParentID == nil {
		t.Errorf("once nested again the parent = %v, %v, want it back", back.ParentID, err)
	}
	in.ParentID = nil
	if _, _, err := flat.Update(ctx, child.ID, in, true); err != nil {
		t.Fatal(err)
	}
	if saved, err := nested.Get(ctx, child.ID); err != nil || saved.ParentID != nil {
		t.Errorf("after a save while flat the parent = %v, %v, want none", saved.ParentID, err)
	}
}

func TestSitemapNoindexDefaultsAreForCategoriesAndTags(t *testing.T) {
	pool := testdb.Open(t)
	store := terms.NewStore(pool, &testdb.Notifier{}).WithModel(testdb.TaxonomyModel(t, testdb.Topic))
	ids := []uuid.UUID{}
	for _, taxonomy := range []string{"category", "tag", "topic"} {
		term, err := store.Create(t.Context(), terms.Input{Taxonomy: taxonomy, Lang: "en", Slug: "x", Name: "X"})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, term.ID)
	}
	tagEntry(t, pool, "post", ids...)
	for _, tc := range []struct {
		category, tag bool
		want          int64
	}{{false, false, 3}, {true, false, 2}, {false, true, 2}, {true, true, 1}} {
		if n, err := store.SitemapArchivePages(t.Context(), tc.category, tc.tag); err != nil || n != tc.want {
			t.Errorf("archives with noindex for categories %v and tags %v = %d, %v, want %d", tc.category, tc.tag, n, err, tc.want)
		}
	}
}

func TestMergeCountsOnlyCoveredEntries(t *testing.T) {
	pool := testdb.Open(t)
	store := terms.NewStore(pool, &testdb.Notifier{}).WithModel(testdb.TaxonomyModel(t, testdb.Topic))
	create := func(slug string) uuid.UUID {
		t.Helper()
		term, err := store.Create(t.Context(), terms.Input{Taxonomy: "topic", Lang: "en", Slug: slug, Name: slug})
		if err != nil {
			t.Fatal(err)
		}
		return term.ID
	}
	from, into := create("climate"), create("weather")
	tagEntry(t, pool, "event", from)
	page := tagEntry(t, pool, "page", from)
	result, err := store.Merge(t.Context(), from, into, true)
	if err != nil {
		t.Fatal(err)
	}
	if result.EntriesMoved != 1 {
		t.Errorf("entries moved = %d, want the event only", result.EntriesMoved)
	}
	current, err := storedTerms(t, pool, page)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(current, []uuid.UUID{into}) {
		t.Errorf("the page's stored terms = %v, want the kept topic %v", current, into)
	}
}

func TestHiddenTermsFillNoArchivePages(t *testing.T) {
	pool := testdb.Open(t)
	store := terms.NewStore(pool, &testdb.Notifier{}).WithModel(testdb.TaxonomyModel(t, testdb.Topic))
	topic, err := store.Create(t.Context(), terms.Input{Taxonomy: "topic", Lang: "en", Slug: "climate", Name: "Climate"})
	if err != nil {
		t.Fatal(err)
	}
	tagEntry(t, pool, "event", topic.ID)
	for range redirects.ArchivePageSize {
		tagEntry(t, pool, "page", topic.ID)
	}
	if _, err := store.Delete(t.Context(), topic.ID, true); err != nil {
		t.Fatal(err)
	}
	rows, err := pool.Query(t.Context(), `SELECT source_path FROM redirects ORDER BY source_path`)
	if err != nil {
		t.Fatal(err)
	}
	got, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"/topics/climate/", "/topics/climate/page/1/"}; !slices.Equal(got, want) {
		t.Errorf("redirects of the deleted topic = %v, want %v: the pages do not count for it", got, want)
	}
}

// The term leaves its taxonomy with a redirect from its first address, so its own
// old redirects would hide the archive it gets back.
func TestMoveFromATaxonomyWithoutArchivesDropsTheTermsOwnRedirects(t *testing.T) {
	pool := testdb.Open(t)
	store := terms.NewStore(pool, &testdb.Notifier{}).WithModel(testdb.TaxonomyModel(t, testdb.Series))
	term, err := store.Create(t.Context(), terms.Input{Taxonomy: "category", Lang: "en", Slug: "x", Name: "X"})
	if err != nil {
		t.Fatal(err)
	}
	for range redirects.ArchivePageSize + 1 {
		tagEntry(t, pool, "post", term.ID)
	}
	move := func(taxonomy, slug string) {
		t.Helper()
		if _, _, err := store.Update(t.Context(), term.ID, terms.Input{Taxonomy: taxonomy, Lang: "en", Slug: slug, Name: "X"}, false); err != nil {
			t.Fatalf("move to %s %s: %v", taxonomy, slug, err)
		}
	}
	sources := func() []string {
		t.Helper()
		rows, err := pool.Query(t.Context(), `SELECT source_path FROM redirects ORDER BY source_path`)
		if err != nil {
			t.Fatal(err)
		}
		got, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}
		return got
	}

	move("category", "y")
	if got, want := sources(), []string{"/category/x/", "/category/x/page/1/", "/category/x/page/2/"}; !slices.Equal(got, want) {
		t.Fatalf("redirects of the renamed term = %v, want %v", got, want)
	}
	if _, err := pool.Exec(t.Context(), `DELETE FROM entry_terms WHERE term_id = $1`, term.ID); err != nil {
		t.Fatal(err)
	}
	move("series", "y")
	move("category", "x")
	if got := sources(); len(got) > 0 {
		t.Errorf("redirects left at the term's address = %v, want none", got)
	}
}

// The term's own redirect at a later page of its archive keeps a loop open that
// a pattern over that page and a redirect back to it would close.
func TestMoveUnderAPatternOverALaterPageIsRefused(t *testing.T) {
	pool := testdb.Open(t)
	store := terms.NewStore(pool, &testdb.Notifier{}).WithModel(testdb.TaxonomyModel(t, testdb.Series))
	managed := redirects.NewStore(pool, &testdb.Notifier{})
	term, err := store.Create(t.Context(), terms.Input{Taxonomy: "category", Lang: "en", Slug: "x", Name: "X"})
	if err != nil {
		t.Fatal(err)
	}
	for range redirects.ArchivePageSize + 1 {
		tagEntry(t, pool, "post", term.ID)
	}
	move := func(taxonomy, slug string) error {
		_, _, err := store.Update(t.Context(), term.ID, terms.Input{Taxonomy: taxonomy, Lang: "en", Slug: slug, Name: "X"}, false)
		return err
	}
	if err := move("category", "y"); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `DELETE FROM entry_terms WHERE term_id = $1`, term.ID); err != nil {
		t.Fatal(err)
	}
	if err := move("series", "y"); err != nil {
		t.Fatal(err)
	}
	for _, in := range []redirects.Input{
		{SourcePath: "/category/x/page/:n/", Target: "/z/", Status: 301},
		{SourcePath: "/z/", Target: "/category/x/page/2/", Status: 301},
	} {
		if _, err := managed.Create(t.Context(), in, nil); err != nil {
			t.Fatalf("create redirect %s: %v", in.SourcePath, err)
		}
	}
	err = move("category", "x")
	if invalid, ok := errors.AsType[redirects.ValidationError](err); !ok || invalid.Field != "slug" {
		t.Errorf("move back to x = %v, want a ValidationError on slug", err)
	}
	rules, err := managed.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if hops, loop := redirects.NewTable(rules).Follow("/z/"); loop {
		t.Errorf("the move closed a redirect loop: %+v", hops)
	}
}

func TestMoveToAManagedRedirectIsRefusedFromEveryTaxonomy(t *testing.T) {
	pool := testdb.Open(t)
	store := terms.NewStore(pool, &testdb.Notifier{}).WithModel(testdb.TaxonomyModel(t, testdb.Series))
	managed := redirects.NewStore(pool, &testdb.Notifier{})
	for _, from := range []string{"category", "series"} {
		t.Run(from, func(t *testing.T) {
			exact, pattern := from+"-exact", from+"-pattern"
			for _, source := range []string{"/tag/" + exact + "/", "/tag/" + pattern + "/*"} {
				if _, err := managed.Create(t.Context(), redirects.Input{SourcePath: source, Target: "/elsewhere/", Status: 301}, nil); err != nil {
					t.Fatal(err)
				}
			}
			move := func(slug string, manageRedirects bool) error {
				term, err := store.Create(t.Context(), terms.Input{Taxonomy: from, Lang: "en", Slug: uniqueSlug("from"), Name: "From"})
				if err != nil {
					t.Fatal(err)
				}
				_, _, err = store.Update(t.Context(), term.ID, terms.Input{Taxonomy: "tag", Lang: "en", Slug: slug, Name: "From"}, manageRedirects)
				return err
			}
			for _, tc := range []struct {
				slug            string
				manageRedirects bool
			}{{exact, false}, {pattern, false}, {pattern, true}} {
				err := move(tc.slug, tc.manageRedirects)
				if invalid, ok := errors.AsType[redirects.ValidationError](err); !ok || invalid.Field != "slug" {
					t.Errorf("move to %s with redirects:manage %v = %v, want a ValidationError on slug", tc.slug, tc.manageRedirects, err)
				}
			}
			if err := move(exact, true); err != nil {
				t.Fatalf("move to %s with redirects:manage: %v", exact, err)
			}
			if _, _, ok := redirectRow(t, pool, "/tag/"+exact+"/"); ok {
				t.Error("the managed redirect still hides the moved term")
			}
		})
	}
}

func storedTerms(t *testing.T, pool *pgxpool.Pool, entry uuid.UUID) (ids []uuid.UUID, err error) {
	t.Helper()
	err = pgx.BeginFunc(t.Context(), pool, func(tx pgx.Tx) error {
		ids, err = content.EditedTermIDsTx(t.Context(), tx, entry, false)
		return err
	})
	return ids, err
}
