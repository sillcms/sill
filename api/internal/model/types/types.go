// Package types declares the site's content types, one file per type.
package types

import "gocms/api/internal/model"

// All lists every declared content type, in the order clients show them. A type
// that is not in this list does not exist.
func All() []model.Type {
	return []model.Type{post, page}
}
