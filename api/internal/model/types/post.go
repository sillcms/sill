package types

import "gocms/api/internal/model"

var post = model.Type{
	Key: "post", Label: "Posts", Singular: "post", Plural: "posts", Icon: "newspaper",
	Drafts: true, Revisions: true, Preview: true, Search: true, SEO: true,
	URLPattern:  "/blog/{slug}",
	ListColumns: []string{"title", "stage", "author", "note", "by", "updated"},
}
