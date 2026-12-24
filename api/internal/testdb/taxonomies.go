package testdb

import (
	"testing"

	"gocms/api/internal/model"
)

// Topic is a nested taxonomy of posts and events with archives, and Series a
// flat one of posts without.
var (
	Topic = model.Taxonomy{Key: "topic", Label: "Topics", Singular: "topic", Plural: "topics",
		Nested: true, Types: []string{"post", "event"}, URLPattern: "/topics/{slug}"}
	Series = model.Taxonomy{Key: "series", Label: "Series", Singular: "series", Plural: "series", Types: []string{"post"}}
)

// TaxonomyModel is a content model with posts, pages, events and taxonomies.
func TaxonomyModel(t *testing.T, taxonomies ...model.Taxonomy) *model.Model {
	t.Helper()
	declare := func(key, label, pattern string) model.Type {
		return model.Type{Key: key, Label: label, Singular: key, Plural: key + "s", Icon: "box",
			Drafts: true, Revisions: true, Preview: true, Search: true, SEO: true, URLPattern: pattern, ListColumns: []string{"title"}}
	}
	m, err := model.NewWithTaxonomies([]model.Type{
		declare("post", "Posts", "/blog/{slug}"), declare("page", "Pages", "/{slug}"), declare("event", "Events", "/events/{slug}"),
	}, taxonomies)
	if err != nil {
		t.Fatal(err)
	}
	return m
}
