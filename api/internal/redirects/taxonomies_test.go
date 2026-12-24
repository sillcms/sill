package redirects

import (
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/testdb"
)

func TestTermPathFollowsTheModel(t *testing.T) {
	m := testdb.TaxonomyModel(t, testdb.Topic, testdb.Series)
	for _, c := range []struct{ taxonomy, lang, path, deleted string }{
		{"category", "en", "/category/x/", "/blog/"},
		{"tag", "de", "/de/tag/x/", "/de/blog/"},
		{"topic", "en", "/topics/x/", "/blog/"},
		{"topic", "de", "/de/topics/x/", "/de/blog/"},
		{"series", "en", "", "/blog/"},
		{"undeclared", "en", "", "/"},
	} {
		ref := TermRef{Taxonomy: c.taxonomy, Slug: "x", Lang: c.lang}
		if got := TermPathForModel(ref, twoLanguages, m); got != c.path {
			t.Errorf("a %s in %s is at %q, want %q", c.taxonomy, c.lang, got, c.path)
		}
		if got := DeletedTermTarget(ref, twoLanguages, m); got != c.deleted {
			t.Errorf("a deleted %s in %s leads to %q, want %q", c.taxonomy, c.lang, got, c.deleted)
		}
	}
	for _, c := range []struct {
		types []string
		want  string
	}{{[]string{"page"}, "/de/"}, {[]string{"page", "event", "post"}, "/de/events/"}} {
		topic := testdb.Topic
		topic.Types = c.types
		if got := DeletedTermTarget(TermRef{Taxonomy: "topic", Slug: "x", Lang: "de"}, twoLanguages, testdb.TaxonomyModel(t, topic)); got != c.want {
			t.Errorf("a deleted topic of %q leads to %q, want %q", c.types, got, c.want)
		}
	}
	for prefix, want := range map[string]bool{"topics": true, "topic": false, "events": true, "series": false} {
		if got := contentTypePrefix(prefix, m); got != want {
			t.Errorf("language prefix %q is taken = %v, want %v", prefix, got, want)
		}
	}
}

func TestLanguageMoveFollowsDeclaredTaxonomies(t *testing.T) {
	pool := testdb.Open(t)
	m := testdb.TaxonomyModel(t, testdb.Topic, testdb.Series)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(t.Context(), sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	term := func(taxonomy string) uuid.UUID {
		t.Helper()
		id := uuid.New()
		exec(`INSERT INTO terms (id, taxonomy, lang, slug, name, translation_group) VALUES ($1, $2, 'en', 'climate', 'Climate', $1)`, id, taxonomy)
		return id
	}
	topic := term("topic")
	term("series")
	term("gone")
	// Eleven stored entries would fill a second page, but a topic does not cover pages.
	for i := range 11 {
		typ := "event"
		if i > 0 {
			typ = "page"
		}
		id := uuid.New()
		exec(`INSERT INTO entries (id, type, slug, lang, translation_group, title, status, published_at)
			VALUES ($1, $2, $3, 'en', $1, 'Entry', 'published', now())`, id, typ, "e-"+id.String())
		exec(`INSERT INTO entry_terms (entry_id, term_id) VALUES ($1, $2)`, id, topic)
	}
	before := []Language{{Code: "de", IsDefault: true}, {Code: "en", URLPrefix: "en"}}
	after := []Language{{Code: "de", IsDefault: true}, {Code: "en", URLPrefix: "uk"}}
	if err := pgx.BeginFunc(t.Context(), pool, func(tx pgx.Tx) error {
		return recordLanguageMoveTx(t.Context(), tx, before, after, m)
	}); err != nil {
		t.Fatal(err)
	}
	for from, want := range map[string]string{
		"/en/topics/climate/": "/uk/topics/climate/", "/en/topics/climate/page/1/": "/uk/topics/climate/", "/en/topics/climate/page/2/": "",
		"/en/series/climate/": "", "/en/gone/climate/": "", "page/1/": "",
	} {
		if got := redirectAt(t, pool, from); got != want {
			t.Errorf("redirect from %q leads to %q, want %q", from, got, want)
		}
	}
}
