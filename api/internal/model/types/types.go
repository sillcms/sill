// Package types declares the site's content types and taxonomies, one file for
// each.
package types

import "gocms/api/internal/model"

// All lists every declared content type, in the order clients show them. A type
// that is not in this list does not exist.
func All() []model.Type {
	return []model.Type{post, page}
}

// Taxonomies lists every declared taxonomy, in the order clients show them.
// Category and tag exist without a declaration.
func Taxonomies() []model.Taxonomy {
	return nil
}

// Model checks everything declared here and returns the site's model.
func Model() (*model.Model, error) {
	return model.NewWithTaxonomies(All(), Taxonomies())
}
