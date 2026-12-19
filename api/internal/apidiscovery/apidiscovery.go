// Package apidiscovery holds the public API catalog served at /.well-known/api-catalog.
package apidiscovery

import (
	_ "embed"
	"encoding/json"
)

// Catalog is the RFC 9727 linkset for the public content API.
//
//go:embed catalog.json
var Catalog []byte

// CatalogWithSearch is Catalog plus the agent search at /.well-known/search,
// served while the site turns search for agents on.
var CatalogWithSearch = withSearch(Catalog)

// withSearch appends the search route to a linkset. It answers in the public
// search's shape, so the public API's OpenAPI document describes it.
func withSearch(catalog []byte) []byte {
	var doc struct {
		Linkset []json.RawMessage `json:"linkset"`
	}
	if err := json.Unmarshal(catalog, &doc); err != nil {
		panic("apidiscovery: catalog.json: " + err.Error())
	}
	doc.Linkset = append(doc.Linkset, json.RawMessage(`{"anchor":"/.well-known/search","service-desc":[{"href":"/api/public/v1/openapi.json","type":"application/vnd.oai.openapi+json"}]}`))
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		panic("apidiscovery: catalog with search: " + err.Error())
	}
	return append(out, '\n')
}
