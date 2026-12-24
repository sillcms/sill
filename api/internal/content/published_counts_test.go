package content_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/content"
)

// A list and its count come from two queries that each apply the language
// fallback, so every language's count is checked against its list.
func TestPublishedCountsMatchTheListsOfEveryLanguage(t *testing.T) {
	f := newFieldsFixture(t)
	f.Store = f.WithModel(siteModel(t))
	const none, off = "xq", "xo"
	if _, err := f.pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix, active) VALUES ('de', 'de', true), ($1, $1, true), ($2, $2, false) ON CONFLICT DO NOTHING`, none, off); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = f.pool.Exec(context.Background(), `DELETE FROM entries WHERE lang = $1`, off)
		_, _ = f.pool.Exec(context.Background(), `DELETE FROM languages WHERE code = ANY($1::text[])`, []string{none, off})
	})
	insert := func(typ, lang, status string, group uuid.UUID) {
		t.Helper()
		if _, err := f.pool.Exec(t.Context(), `INSERT INTO entries (id, type, slug, lang, translation_group, title, status, published_at)
			VALUES (gen_random_uuid(), $1, $2, $3, $4, $2, $5, now())`, typ, "counted-"+uuid.NewString(), lang, group, status); err != nil {
			t.Fatal(err)
		}
	}
	for _, typ := range []string{"post", "page", "event"} {
		for i := range 5 {
			group := uuid.New()
			insert(typ, "en", "published", group)
			switch i {
			case 0, 1:
				insert(typ, "de", "published", group)
			case 2:
				insert(typ, "de", "draft", group)
			}
		}
		insert(typ, "en", "draft", uuid.New())
		insert(typ, "de", "published", uuid.New())
		insert(typ, off, "published", uuid.New())
	}
	for _, fb := range []content.Fallback{{}, {Lang: "en"}, {Lang: "en", Types: []string{"post"}}, {Lang: "en", Types: []string{"post", "event"}}} {
		for _, typ := range []string{"", "post", "page", "event"} {
			counts, err := f.PublishedCounts(t.Context(), typ, fb)
			if err != nil {
				t.Fatal(err)
			}
			want := map[string]int64{}
			for _, lang := range []string{"en", "de", none} {
				list, _, err := f.ListPublishedKeyset(t.Context(), lang, typ, 100, 0, nil, fb)
				if err != nil {
					t.Fatal(err)
				}
				if len(list) > 0 {
					want[lang] = int64(len(list))
				}
			}
			for lang, n := range want {
				if counts[lang] != n {
					t.Errorf("type %q, fallback %v: %s counts %d, lists %d", typ, fb, lang, counts[lang], n)
				}
			}
			if _, counted := counts[none]; counted && want[none] == 0 {
				t.Errorf("type %q, fallback %v: %s is counted as %d with an empty list", typ, fb, none, counts[none])
			}
			if n, counted := counts[off]; counted {
				t.Errorf("type %q, fallback %v: %s is switched off and counted as %d", typ, fb, off, n)
			}
		}
	}
	posts, err := f.PublishedCounts(t.Context(), "post", content.Fallback{Lang: "en", Types: []string{"post"}})
	if got := fmt.Sprint(posts["en"], posts["de"], posts[none]); err != nil || got != "5 6 5" {
		t.Errorf("posts in en, de and a language without entries = %s, %v; want 5 6 5", got, err)
	}
}
