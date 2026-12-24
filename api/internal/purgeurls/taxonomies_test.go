package purgeurls

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/testdb"
)

func TestExpandFollowsDeclaredTaxonomies(t *testing.T) {
	pool := testdb.Open(t)
	term := func(taxonomy string) uuid.UUID {
		t.Helper()
		id := uuid.New()
		if _, err := pool.Exec(t.Context(), `INSERT INTO terms (id, taxonomy, lang, slug, name, translation_group)
			VALUES ($1, $2, 'en', 'climate', 'Climate', $1)`, id, taxonomy); err != nil {
			t.Fatal(err)
		}
		return id
	}
	entry := func(typ, slug string, terms ...uuid.UUID) {
		t.Helper()
		id := uuid.New()
		if _, err := pool.Exec(t.Context(), `INSERT INTO entries (id, type, slug, lang, translation_group, status, title, published_at)
			VALUES ($1, $2, $3, 'en', $1, 'published', 'Entry', now())`, id, typ, slug); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(t.Context(), `INSERT INTO entry_terms (entry_id, term_id) SELECT $1, unnest($2::uuid[])`, id, terms); err != nil {
			t.Fatal(err)
		}
	}
	topic, series, gone := term("topic"), term("series"), term("gone")
	entry("event", "launch", topic)
	// A topic does not cover pages, so these neither show it nor fill its archive.
	for i := range 10 {
		entry("page", fmt.Sprintf("page-%d", i), topic, gone)
	}
	entry("post", "part-one", series)

	urls, err := expand(t.Context(), pool, "https://www.example.com", nil, testdb.TaxonomyModel(t, testdb.Topic, testdb.Series),
		[]string{"term:" + topic.String(), "term:" + series.String(), "term:" + gone.String()})
	if err != nil {
		t.Fatal(err)
	}
	paths := purgePaths(t, urls)
	want := []string{"/topics/climate/", "/topics/climate/page/2/", "/events/launch/", "/events/launch.md", "/blog/part-one/", "/blog/part-one.md"}
	for _, path := range want {
		if !slices.Contains(paths, path) {
			t.Errorf("urls = %q, want %s", paths, path)
		}
	}
	for _, path := range paths {
		if !slices.Contains(want, path) && !strings.HasPrefix(path, "/sitemap") {
			t.Errorf("urls have %s, which no term is on", path)
		}
	}
}
