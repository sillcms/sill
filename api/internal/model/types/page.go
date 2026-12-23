package types

import "gocms/api/internal/model"

var page = model.Type{
	Key: "page", Label: "Pages", Singular: "page", Plural: "pages", Icon: "file-text",
	Drafts: true, Revisions: true, Preview: true, Search: true, SEO: true,
	URLPattern:  "/{slug}",
	ListColumns: []string{"title", "stage", "author", "note", "by", "updated"},
}
