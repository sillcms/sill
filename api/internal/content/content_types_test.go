package content_test

import (
	"errors"
	"slices"
	"testing"

	"gocms/api/internal/content"
	"gocms/api/internal/model"
	"gocms/api/internal/testdb"
)

// siteModel declares posts, pages, events at /events/{slug} with these fields,
// and speakers, which have no pages.
func siteModel(t *testing.T, eventFields ...model.Field) *model.Model {
	t.Helper()
	declare := func(key, pattern string, fields ...model.Field) model.Type {
		return model.Type{Key: key, Label: key, Singular: key, Plural: key + "s", Icon: "box", URLPattern: pattern, ListColumns: []string{"title"}, Fields: fields}
	}
	m, err := model.New(declare("post", "/blog/{slug}"), declare("page", "/{slug}"), declare("event", "/events/{slug}", eventFields...), declare("speaker", ""))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func (f fieldsFixture) insertPublished(t *testing.T, typ, slug string) {
	t.Helper()
	if _, err := f.pool.Exec(t.Context(), `INSERT INTO entries (id, type, slug, lang, translation_group, title, status, published_at)
		VALUES (gen_random_uuid(), $1, $2, 'en', gen_random_uuid(), $2, 'published', now())`, typ, slug); err != nil {
		t.Fatal(err)
	}
}

func TestPublicListsHoldDeclaredTypesOnly(t *testing.T) {
	f := newFieldsFixture(t)
	f.Store = f.WithModel(siteModel(t))
	for _, typ := range []string{"post", "event", "speaker", "retired-type"} {
		f.insertPublished(t, typ, typ+"-entry")
	}
	entries, _, err := f.ListPublishedKeyset(t.Context(), "en", "", 10, 0, nil, content.Fallback{})
	if err != nil {
		t.Fatal(err)
	}
	var types []string
	for _, e := range entries {
		types = append(types, e.Type)
	}
	slices.Sort(types)
	if want := []string{"event", "post", "speaker"}; !slices.Equal(types, want) {
		t.Errorf("listed types = %v, want %v: a type that is no longer declared is not public", types, want)
	}
	counts, err := f.PublishedCounts(t.Context(), "", content.Fallback{})
	if err != nil {
		t.Fatal(err)
	}
	if counts["en"] != 3 {
		t.Errorf("published count = %d, want 3", counts["en"])
	}
}

func TestSitemapEntryPagesFollowTheModel(t *testing.T) {
	f := newFieldsFixture(t)
	var languages int64
	if err := f.pool.QueryRow(t.Context(), `SELECT count(*) FROM languages WHERE active`).Scan(&languages); err != nil {
		t.Fatal(err)
	}
	f.Store = f.WithModel(siteModel(t))
	for _, typ := range []string{"post", "page", "event", "speaker", "retired-type"} {
		f.insertPublished(t, typ, typ+"-entry")
	}
	for _, c := range []struct {
		name                     string
		postNoindex, pageNoindex bool
		entries                  int64
	}{
		{"all indexed", false, false, 3},
		{"posts noindex", true, false, 2},
		{"pages noindex", false, true, 2},
	} {
		got, err := f.SitemapEntryPages(t.Context(), c.postNoindex, c.pageNoindex)
		if err != nil {
			t.Fatal(err)
		}
		// Posts and events each have a list page in every language.
		if want := c.entries + 2*languages; got != want {
			t.Errorf("%s: %d sitemap pages, want %d", c.name, got, want)
		}
	}

	// An event takes the place of the page "home", which has no address then.
	f.insertPublished(t, "page", "home")
	if _, err := f.pool.Exec(t.Context(), `INSERT INTO site_language_settings (lang, home_entry_id)
		SELECT lang, id FROM entries WHERE type = 'event' AND slug = 'event-entry'
		ON CONFLICT (lang) DO UPDATE SET home_entry_id = EXCLUDED.home_entry_id`); err != nil {
		t.Fatal(err)
	}
	got, err := f.SitemapEntryPages(t.Context(), false, false)
	if err != nil {
		t.Fatal(err)
	}
	if want := 3 + 2*languages; got != want {
		t.Errorf("with another homepage: %d sitemap pages, want %d", got, want)
	}
}

func TestImportRefusesAContentListAddress(t *testing.T) {
	f := newFieldsFixture(t)
	f.Store = f.WithModel(siteModel(t))
	in := validInput("events", "en")
	in.Type = "page"
	_, err := f.ImportEntries(t.Context(), []content.ImportEntry{{Input: in, Status: "published"}})
	var invalid content.ValidationError
	if !errors.As(err, &invalid) || invalid.Field != "slug" {
		t.Errorf("import a page at /events/ = %v, want a slug error: the event list is there", err)
	}
}

func TestPublishModelChangePublishesTheSiteOnce(t *testing.T) {
	f := newFieldsFixture(t)
	start := func(m *model.Model) [][]string {
		t.Helper()
		f.notify.Reset()
		s := f.WithModel(m)
		if err := s.NoteModelChange(t.Context()); err != nil {
			t.Fatal(err)
		}
		if err := s.PublishModelChange(t.Context()); err != nil {
			t.Fatal(err)
		}
		return f.notify.Calls()
	}
	public := siteModel(t, model.Text("cost_center"))
	hidden := siteModel(t, model.Text("cost_center").AdminOnly())

	if calls := start(public); len(calls) != 0 {
		t.Errorf("a new site published %v, want nothing: no page is cached yet", calls)
	}
	f.publish(t, f.create(t, validInput("hello", "en")))
	if calls := start(public); len(calls) != 0 {
		t.Errorf("a restart published %v, want nothing", calls)
	}
	if calls := start(hidden); len(calls) != 1 || !slices.Contains(calls[0], "site") {
		t.Errorf("a field made admin-only published %v, want the whole site", calls)
	}
	if calls := start(hidden); len(calls) != 0 {
		t.Errorf("the restart after it published %v, want nothing", calls)
	}
	if calls := start(public); len(calls) != 1 {
		t.Errorf("the change back published %v, want the whole site again", calls)
	}
}

func TestPublishModelChangeOnAnUpgradedSite(t *testing.T) {
	pool := testdb.Open(t)
	notify := &testdb.Notifier{}
	if _, err := pool.Exec(t.Context(), `INSERT INTO purge_generations (tag, generation) VALUES ('site', 1)`); err != nil {
		t.Fatal(err)
	}
	s := content.NewStore(pool, notify).WithModel(siteModel(t))
	if err := s.NoteModelChange(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := s.PublishModelChange(t.Context()); err != nil {
		t.Fatal(err)
	}
	if calls := notify.Calls(); len(calls) != 1 {
		t.Errorf("a site published before models were recorded published %v, want the whole site once", calls)
	}
}
