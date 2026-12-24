package exports

import (
	"bytes"
	"strings"
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/content"
	"gocms/api/internal/model"
	"gocms/api/internal/testdb"
)

func TestWXRCarriesTermsOfDeclaredTaxonomies(t *testing.T) {
	pool := testdb.Open(t)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(t.Context(), sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	parent, climate, post, page := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	exec(`INSERT INTO terms (id, taxonomy, lang, slug, name, translation_group, parent_id)
		VALUES ($1, 'topic', 'en', 'science', 'Science', $1, NULL), ($2, 'topic', 'en', 'climate', 'Climate', $2, $1)`, parent, climate)
	for id, typ := range map[uuid.UUID]string{post: "post", page: "page"} {
		exec(`INSERT INTO entries (id, type, slug, lang, translation_group, title, status, published_at)
			VALUES ($1, $2, $3, 'en', $1, 'Entry', 'published', now())`, id, typ, "the-"+typ)
		exec(`INSERT INTO entry_terms (entry_id, term_id) VALUES ($1, $2)`, id, climate)
	}
	// export returns the lines of the file about terms.
	export := func(typ string, taxonomies ...model.Taxonomy) string {
		t.Helper()
		store := content.NewStore(pool, &testdb.Notifier{}).WithModel(testdb.TaxonomyModel(t, taxonomies...))
		var out bytes.Buffer
		_, err := NewWorker(pool, store, nil, "https://site.example").writeWXR(t.Context(), &out, Filters{Types: []string{typ}, Langs: []string{}},
			func(e content.Entry) bool { return e.Type == typ }, nil, func(int) error { return nil })
		if err != nil {
			t.Fatal(err)
		}
		var lines []string
		for line := range strings.Lines(out.String()) {
			if strings.Contains(line, "<category") || strings.Contains(line, "<wp:term") {
				lines = append(lines, line)
			}
		}
		return strings.Join(lines, "")
	}
	const onItem, defined = `<category domain="topic" nicename="climate">`, `<wp:term_parent><![CDATA[science]]></wp:term_parent>`
	if file := export("post", testdb.Topic); !strings.Contains(file, onItem) || !strings.Contains(file, defined) {
		t.Errorf("export of the post = %s, want its topic, and the topic with its parent", file)
	}
	flat := testdb.Topic
	flat.Nested = false
	if file := export("post", flat); !strings.Contains(file, onItem) || strings.Contains(file, "science") {
		t.Errorf("export with a flat taxonomy = %s, want the topic without the stored parent", file)
	}
	for name, file := range map[string]string{"a page, which a topic does not cover": export("page", testdb.Topic), "an undeclared taxonomy": export("post")} {
		if strings.Contains(file, "climate") {
			t.Errorf("export of %s = %s, want no topic", name, file)
		}
	}
}
