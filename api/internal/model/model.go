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
	"strings"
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
	public   Manifest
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
	manifest, err := hashed(defs)
	if err != nil {
		return nil, err
	}
	public, err := hashed(publicTypes(defs))
	if err != nil {
		return nil, err
	}
	return &Model{manifest: manifest, public: public}, nil
}

func hashed(types []TypeDef) (Manifest, error) {
	raw, err := json.Marshal(types)
	if err != nil {
		return Manifest{}, fmt.Errorf("encode content model: %w", err)
	}
	sum := sha256.Sum256(raw)
	return Manifest{ModelHash: hex.EncodeToString(sum[:]), Types: types}, nil
}

// Manifest returns the model for API clients. Callers must not change it.
func (m *Model) Manifest() Manifest { return m.manifest }

// PublicManifest returns the manifest visitors and the public site may read:
// the same types, without fields marked admin-only and without help texts,
// which are written for editors. Its hash covers only what it shows, so it
// says nothing about a hidden field. Callers must not change it.
func (m *Model) PublicManifest() Manifest { return m.public }

func publicTypes(types []TypeDef) []TypeDef {
	out := make([]TypeDef, 0, len(types))
	for _, t := range types {
		copyType := t
		copyType.ListColumns = make([]string, 0, len(t.ListColumns))
		for _, column := range t.ListColumns {
			if f, ok := t.field(column); !ok || !f.AdminOnly {
				copyType.ListColumns = append(copyType.ListColumns, column)
			}
		}
		copyType.Fields = make([]FieldDef, 0, len(t.Fields))
		for _, f := range t.Fields {
			if !f.AdminOnly {
				f.Help = ""
				copyType.Fields = append(copyType.Fields, f)
			}
		}
		out = append(out, copyType)
	}
	return out
}

// PageTypeKeys lists the types whose entries have a page on the public site.
func (m *Model) PageTypeKeys() []string {
	return m.keysOf(func(t TypeDef) bool { return t.URLPattern != "" })
}

// SearchTypeKeys lists the types whose entries public search may return. A
// result links to a page, so a type without pages is not among them.
func (m *Model) SearchTypeKeys() []string {
	return m.keysOf(func(t TypeDef) bool { return t.Search && t.URLPattern != "" })
}

func (m *Model) keysOf(keep func(TypeDef) bool) []string {
	keys := make([]string, 0, len(m.manifest.Types))
	for _, t := range m.manifest.Types {
		if keep(t) {
			keys = append(keys, t.Key)
		}
	}
	return keys
}

// EntryPath is the type's path pattern with slug filled in, without a language
// prefix and with the trailing slash the site serves. It is empty when the
// type declares no entry pages.
func (t TypeDef) EntryPath(slug string) string {
	if t.URLPattern == "" {
		return ""
	}
	return strings.ReplaceAll(t.URLPattern, "{slug}", slug) + "/"
}

// ListPath is the path of the type's list page, without a language prefix.
// It is the part before /{slug}; a type whose entries sit at the root, and a
// type without entry pages, has no separate list page.
func (t TypeDef) ListPath() string {
	base, ok := strings.CutSuffix(t.URLPattern, "/{slug}")
	if !ok || base == "" {
		return ""
	}
	return base + "/"
}
