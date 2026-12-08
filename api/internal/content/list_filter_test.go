package content_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/content"
	"gocms/api/internal/testdb"
)

func TestListAllFilters(t *testing.T) {
	pool := testdb.Open(t)
	store := content.NewStore(pool, &testdb.Notifier{})
	ctx := t.Context()
	if _, err := pool.Exec(ctx, `INSERT INTO languages (code, url_prefix) VALUES ('de', 'de') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	group, other := uuid.New(), uuid.New()
	insert := func(typ, slug, lang, status, title string, group uuid.UUID) {
		t.Helper()
		if _, err := pool.Exec(ctx, `INSERT INTO entries (id, type, slug, lang, translation_group, status, title, published_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, CASE WHEN $6 = 'published' THEN now() END)`,
			uuid.New(), typ, slug, lang, group, status, title); err != nil {
			t.Fatalf("insert %s: %v", slug, err)
		}
	}
	insert("post", "alpha", "en", "draft", "Alpha 100% done", group)
	insert("post", "alpha-de", "de", "draft", "Gamma", group)
	insert("page", "beta-test", "en", "published", "Beta_test", other)
	insert("post", "abc", "en", "trash", "Alphabet", uuid.New())

	tests := []struct {
		name string
		f    content.ListFilter
		want []string
	}{
		{"no filter", content.ListFilter{}, []string{"abc", "alpha", "alpha-de", "beta-test"}},
		{"type", content.ListFilter{Type: "page"}, []string{"beta-test"}},
		{"lang", content.ListFilter{Lang: "de"}, []string{"alpha-de"}},
		{"status", content.ListFilter{Status: "trash"}, []string{"abc"}},
		{"q matches title or slug, any case", content.ListFilter{Q: "ALPHA"}, []string{"abc", "alpha", "alpha-de"}},
		{"q percent is literal", content.ListFilter{Q: "%"}, []string{"alpha"}},
		{"q underscore is literal", content.ListFilter{Q: "_"}, []string{"beta-test"}},
		{"q backslash is literal", content.ListFilter{Q: `\`}, nil},
		{"translation group", content.ListFilter{TranslationGroup: &group}, []string{"alpha", "alpha-de"}},
		{"combined", content.ListFilter{Q: "alpha", Lang: "en", Status: "draft", Type: "post"}, []string{"alpha"}},
		{"group and lang", content.ListFilter{TranslationGroup: &group, Lang: "de"}, []string{"alpha-de"}},
		{"200 character q", content.ListFilter{Q: strings.Repeat("ש", content.MaxListQuery)}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			list, err := store.ListAll(ctx, tt.f)
			if err != nil {
				t.Fatalf("ListAll: %v", err)
			}
			var got []string
			for _, e := range list {
				got = append(got, e.Slug)
			}
			slices.Sort(got)
			if !slices.Equal(got, tt.want) {
				t.Fatalf("slugs = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestListAllRejectsBadFilters(t *testing.T) {
	pool := testdb.Open(t)
	store := content.NewStore(pool, &testdb.Notifier{})
	for field, f := range map[string]content.ListFilter{
		"type":   {Type: "article"},
		"status": {Status: "deleted"},
		"lang":   {Lang: "zz"},
		"q":      {Q: strings.Repeat("q", content.MaxListQuery+1)},
	} {
		_, err := store.ListAll(t.Context(), f)
		var v content.ValidationError
		if !errors.As(err, &v) || v.Field != field {
			t.Errorf("ListAll(%+v) = %v, want ValidationError on %s", f, err, field)
		}
	}
	nul := content.ListFilter{Q: "a\x00b"}
	var v content.ValidationError
	if _, err := store.ListAll(t.Context(), nul); !errors.As(err, &v) || v.Field != "q" {
		t.Errorf("ListAll with NUL in q = %v, want ValidationError on q", err)
	}
}
