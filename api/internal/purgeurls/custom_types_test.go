package purgeurls

import (
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/model"
	"gocms/api/internal/testdb"
)

func purgeTestType(key, label, pattern string) model.Type {
	return model.Type{
		Key: key, Label: label, Singular: strings.ToLower(key), Plural: strings.ToLower(label), Icon: "box",
		Drafts: true, Revisions: true, Preview: true, Search: true, SEO: true,
		URLPattern: pattern, ListColumns: []string{"title"},
	}
}

func purgeTestModel(t *testing.T) *model.Model {
	t.Helper()
	m, err := model.New(
		purgeTestType("post", "Posts", "/blog/{slug}"),
		purgeTestType("page", "Pages", "/{slug}"),
		purgeTestType("event", "Events", "/events/{slug}"),
	)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func purgePaths(t *testing.T, urls []string) []string {
	t.Helper()
	paths := make([]string, len(urls))
	for i, u := range urls {
		p, ok := strings.CutPrefix(u, "https://www.example.com")
		if !ok {
			t.Fatalf("url %q is not under the base", u)
		}
		paths[i] = p
	}
	return paths
}

func TestExpandCustomTypeURLs(t *testing.T) {
	pool := testdb.Open(t)
	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO entries (id, type, slug, lang, translation_group, status, title, published_at)
		VALUES ($1, 'event', 'launch', 'en', $2, 'published', 'Launch', now())`, id, uuid.New()); err != nil {
		t.Fatal(err)
	}
	m := purgeTestModel(t)

	urls, err := expand(t.Context(), pool, "https://www.example.com/", nil, m, []string{"entry:" + id.String()})
	if err != nil {
		t.Fatalf("expand entry tag: %v", err)
	}
	for _, want := range []string{"/events/launch/", "/events/launch.md"} {
		if !slices.Contains(purgePaths(t, urls), want) {
			t.Fatalf("entry expansion missing %s: %v", want, purgePaths(t, urls))
		}
	}

	urls, err = expand(t.Context(), pool, "https://www.example.com/", nil, m, []string{"list:event:en"})
	if err != nil {
		t.Fatalf("expand list tag: %v", err)
	}
	paths := purgePaths(t, urls)
	for _, want := range []string{"/events/", "/events/page/2/", "/rss-en.xml", "/sitemap-en.xml", "/llms.txt"} {
		if !slices.Contains(paths, want) {
			t.Fatalf("list expansion missing %s: %v", want, paths)
		}
	}
	for _, unwanted := range []string{"/blog/", "/events/launch/"} {
		if slices.Contains(paths, unwanted) {
			t.Fatalf("list expansion unexpectedly has %s: %v", unwanted, paths)
		}
	}
}
