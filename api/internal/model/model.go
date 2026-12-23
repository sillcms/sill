// Package model declares content types and their fields in Go. A type is a Type
// value with a list of typed field constructors; New checks a set of types as a
// whole and turns it into the read-only Manifest that API clients build forms,
// lists and pickers from. Declarations live in the types subpackage. Nothing
// here is stored: changing the model means changing code.
package model

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
)

// Type declares one content type. The toggles are off unless set.
type Type struct {
	// Key identifies the type in the API and in stored entries, such as "event".
	Key string
	// Label names the type in navigation ("Events"); Singular and Plural are
	// the words used in a sentence ("event", "events").
	Label    string
	Singular string
	Plural   string
	// Icon is a Lucide icon name in kebab case, such as "calendar-days".
	Icon      string
	Drafts    bool
	Revisions bool
	Preview   bool
	Search    bool
	SEO       bool
	// URLPattern is the path of an entry without its language prefix, ending in
	// {slug}, such as "/events/{slug}". Empty means entries have no page.
	URLPattern string
	// ListColumns holds BuiltInColumns and keys from Fields, in display order.
	ListColumns []string
	Fields      []Field
}

// Manifest is the JSON form of a checked model.
type Manifest struct {
	// ModelHash changes whenever anything else in the manifest does.
	ModelHash string    `json:"model_hash"`
	Types     []TypeDef `json:"types"`
}

// TypeDef is a Type as the manifest carries it.
type TypeDef struct {
	Key         string     `json:"key"`
	Label       string     `json:"label"`
	Singular    string     `json:"singular"`
	Plural      string     `json:"plural"`
	Icon        string     `json:"icon"`
	Drafts      bool       `json:"drafts"`
	Revisions   bool       `json:"revisions"`
	Preview     bool       `json:"preview"`
	Search      bool       `json:"search"`
	SEO         bool       `json:"seo"`
	URLPattern  string     `json:"url_pattern"`
	ListColumns []string   `json:"list_columns"`
	Fields      []FieldDef `json:"fields"`
}

// Model is a checked set of content types.
type Model struct {
	manifest Manifest
}

// New checks the types and returns their model. The error joins every problem
// found, each naming its type and, when it has one, its field.
func New(types ...Type) (*Model, error) {
	defs := make([]TypeDef, 0, len(types))
	for _, t := range types {
		def := TypeDef{
			Key: t.Key, Label: t.Label, Singular: t.Singular, Plural: t.Plural, Icon: t.Icon,
			Drafts: t.Drafts, Revisions: t.Revisions, Preview: t.Preview, Search: t.Search, SEO: t.SEO,
			URLPattern:  t.URLPattern,
			ListColumns: append([]string{}, t.ListColumns...),
			Fields:      make([]FieldDef, 0, len(t.Fields)),
		}
		for _, f := range t.Fields {
			def.Fields = append(def.Fields, f.definition())
		}
		defs = append(defs, def)
	}
	if err := check(defs); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(defs)
	if err != nil {
		return nil, fmt.Errorf("encode content model: %w", err)
	}
	sum := sha256.Sum256(raw)
	return &Model{manifest: Manifest{ModelHash: hex.EncodeToString(sum[:]), Types: defs}}, nil
}

// Manifest returns the model for API clients. Callers must not change it.
func (m *Model) Manifest() Manifest { return m.manifest }
