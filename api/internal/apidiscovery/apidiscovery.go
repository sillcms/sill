// Package apidiscovery holds the public API catalog served at /.well-known/api-catalog.
package apidiscovery

import _ "embed"

// Catalog is the RFC 9727 linkset for the public content API.
//
//go:embed catalog.json
var Catalog []byte
