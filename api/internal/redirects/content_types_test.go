package redirects

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/model"
	"gocms/api/internal/testdb"
)

// eventModel declares posts, pages, events at /events/{slug} and speakers,
// which have no pages.
func eventModel(t *testing.T) *model.Model {
	t.Helper()
	declare := func(key, pattern string) model.Type {
		return model.Type{Key: key, Label: key, Singular: key, Plural: key + "s", Icon: "box", URLPattern: pattern, ListColumns: []string{"title"}}
	}
	m, err := model.New(declare("post", "/blog/{slug}"), declare("page", "/{slug}"), declare("event", "/events/{slug}"), declare("speaker", ""))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

var twoLanguages = []Language{{Code: "en", IsDefault: true}, {Code: "de", URLPrefix: "de"}}

func TestEntryPathFollowsTheModel(t *testing.T) {
	m := eventModel(t)
	for _, c := range []struct{ typ, lang, entry, list string }{
		{"post", "en", "/blog/ada/", "/blog/"},
		{"page", "de", "/de/ada/", ""},
		{"event", "en", "/events/ada/", "/events/"},
		{"event", "de", "/de/events/ada/", "/de/events/"},
		{"speaker", "en", "", ""},
		{"undeclared", "en", "", ""},
	} {
		if got := EntryPathForModel(EntryRef{Type: c.typ, Slug: "ada", Lang: c.lang}, twoLanguages, m); got != c.entry {
			t.Errorf("%s in %s is at %q, want %q", c.typ, c.lang, got, c.entry)
		}
		if got := EntryListPathForModel(c.typ, c.lang, twoLanguages, m); got != c.list {
			t.Errorf("the %s list in %s is at %q, want %q", c.typ, c.lang, got, c.list)
		}
	}
	for slug, want := range map[string]bool{"events": true, "blog": true, "speakers": false} {
		if got := EntryPathReservedForModel(EntryRef{Type: "page", Slug: slug, Lang: "en"}, twoLanguages, m); got != want {
			t.Errorf("page slug %q reserved = %v, want %v", slug, got, want)
		}
	}
	for prefix, want := range map[string]bool{"events": true, "blog": true, "event": false, "speakers": false} {
		if got := contentTypePrefix(prefix, m); got != want {
			t.Errorf("language prefix %q belongs to a type = %v, want %v", prefix, got, want)
		}
	}
}

func redirectAt(t *testing.T, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, path string) string {
	t.Helper()
	var target string
	if err := q.QueryRow(t.Context(), `SELECT coalesce((SELECT target FROM redirects WHERE source_path = $1), '')`, path).Scan(&target); err != nil {
		t.Fatal(err)
	}
	return target
}

func TestEntryMoveWithoutAnAddressRecordsNoRedirect(t *testing.T) {
	pool := testdb.Open(t)
	m := eventModel(t)
	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO entries (id, type, slug, lang, translation_group, title)
		VALUES ($1, 'event', 'ada', 'en', $1, 'Ada')`, id); err != nil {
		t.Fatal(err)
	}
	event, speaker := EntryRef{Type: "event", Slug: "ada", Lang: "en"}, EntryRef{Type: "speaker", Slug: "ada", Lang: "en"}
	renamed := EntryRef{Type: "speaker", Slug: "lovelace", Lang: "en"}
	for _, move := range [][2]EntryRef{{event, speaker}, {speaker, event}, {speaker, renamed}} {
		if err := pgx.BeginFunc(t.Context(), pool, func(tx pgx.Tx) error {
			return RecordEntryMoveForModelTx(t.Context(), tx, id, move[0], move[1], true, m)
		}); err != nil {
			t.Errorf("move %v: %v", move, err)
		}
	}
	var rows int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM redirects`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 0 {
		t.Errorf("%d redirects recorded for moves to or from a type without pages, want 0", rows)
	}
}

func TestLanguagePrefixChangeMovesEveryType(t *testing.T) {
	pool := testdb.Open(t)
	m := eventModel(t)
	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(t.Context())) }()
	if _, err := tx.Exec(t.Context(), `INSERT INTO languages (code, url_prefix) VALUES ('de', 'de') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	// Eleven events fill two pages of their list.
	if _, err := tx.Exec(t.Context(), `INSERT INTO entries (id, type, slug, lang, translation_group, title, status, published_at)
		SELECT gen_random_uuid(), typ, typ || '-' || n, 'de', gen_random_uuid(), 'Entry', 'published', now()
		FROM generate_series(1, 11) n, unnest(ARRAY['event', 'speaker']) typ`); err != nil {
		t.Fatal(err)
	}
	// Sixteen entries carry the term, but its archive shows only the five with a page.
	if _, err := tx.Exec(t.Context(), `WITH term AS (
			INSERT INTO terms (id, taxonomy, slug, name, lang, translation_group)
			VALUES (gen_random_uuid(), 'category', 'news', 'News', 'de', gen_random_uuid()) RETURNING id)
		INSERT INTO entry_terms (entry_id, term_id) SELECT e.id, term.id FROM entries e, term
		WHERE e.type = 'speaker' OR e.slug = ANY(ARRAY['event-1', 'event-2', 'event-3', 'event-4', 'event-5'])`); err != nil {
		t.Fatal(err)
	}
	after := []Language{twoLanguages[0], {Code: "de", URLPrefix: "deu"}}
	if err := recordLanguageMoveTx(t.Context(), tx, twoLanguages, after, m); err != nil {
		t.Fatal(err)
	}
	for from, want := range map[string]string{
		"/de/events/":               "/deu/events/",
		"/de/events/page/2/":        "/deu/events/page/2/",
		"/de/events/event-1/":       "/deu/events/event-1/",
		"/de/events/event-1.md":     "/deu/events/event-1.md",
		"/de/blog/":                 "/deu/blog/",
		"/de/speaker-1/":            "",
		"/de/category/news/":        "/deu/category/news/",
		"/de/category/news/page/2/": "",
	} {
		if got := redirectAt(t, tx, from); got != want {
			t.Errorf("redirect at %s = %q, want %q", from, got, want)
		}
	}

	// A language that takes over the old prefix serves its own event list there.
	next := append([]Language{{Code: "nl", URLPrefix: "de"}}, after...)
	if err := recordLanguageMoveTx(t.Context(), tx, after, next, m); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/de/events/", "/de/events/page/2/", "/de/events/event-1/"} {
		if got := redirectAt(t, tx, path); got != "" {
			t.Errorf("redirect to %q still hides %s from the new language", got, path)
		}
	}
}
