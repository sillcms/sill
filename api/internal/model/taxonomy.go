package model

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Taxonomy declares a way to group entries besides category and tag, which
// every site has and which cover every type.
type Taxonomy struct {
	// Key identifies the taxonomy in the API and in stored terms, such as "topic".
	Key string
	// Label names the taxonomy in navigation ("Topics"); Singular and Plural are
	// the words used in a sentence ("topic", "topics").
	Label    string
	Singular string
	Plural   string
	// Nested lets a term have a parent.
	Nested bool
	// Types holds the keys of the content types whose entries can have its terms.
	Types []string
	// URLPattern is the path of a term's archive without its language prefix:
	// one segment and {slug}, such as "/topics/{slug}". Empty means terms have
	// no archive.
	URLPattern string
}

// TaxonomyDef is a Taxonomy as the manifest carries it.
type TaxonomyDef struct {
	Key        string   `json:"key"`
	Label      string   `json:"label"`
	Singular   string   `json:"singular"`
	Plural     string   `json:"plural"`
	Nested     bool     `json:"nested"`
	Types      []string `json:"types"`
	URLPattern string   `json:"url_pattern"`
}

// builtInTaxonomies exist on every site and are never declared.
var builtInTaxonomies = []string{"category", "tag"}

var (
	// WordPress allows 32 characters, so a longer key would break an export.
	taxonomyKeyPattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)
	taxonomyURLPattern = regexp.MustCompile(`^/[a-z0-9]+(-[a-z0-9]+)*/\{slug\}$`)
)

func taxonomyDefs(taxonomies []Taxonomy) []TaxonomyDef {
	defs := make([]TaxonomyDef, 0, len(taxonomies))
	for _, t := range taxonomies {
		defs = append(defs, TaxonomyDef{
			Key: t.Key, Label: t.Label, Singular: t.Singular, Plural: t.Plural,
			Nested: t.Nested, Types: append([]string{}, t.Types...), URLPattern: t.URLPattern,
		})
	}
	return defs
}

func checkTaxonomies(taxonomies []TaxonomyDef, types []TypeDef) []error {
	var problems []error
	seen := map[string]bool{}
	segmentOwner := map[string]string{}
	for _, t := range taxonomies {
		report := func(format string, args ...any) {
			problems = append(problems, fmt.Errorf("taxonomy %q: %s", t.Key, fmt.Sprintf(format, args...)))
		}
		switch {
		case !taxonomyKeyPattern.MatchString(t.Key):
			report("the key must be ASCII snake_case, start with a letter and have at most 32 characters")
		case slices.Contains(builtInTaxonomies, t.Key):
			report("the key is reserved: every site has this taxonomy")
		case t.Key == "post_tag":
			report("the key is reserved: a WordPress export uses it for tags")
		}
		if seen[t.Key] {
			report("declared twice")
		}
		seen[t.Key] = true
		if strings.TrimSpace(t.Label) == "" || strings.TrimSpace(t.Singular) == "" || strings.TrimSpace(t.Plural) == "" {
			report("label, singular and plural are all needed")
		}
		if len(t.Types) == 0 {
			report("at least one content type is needed")
		}
		for i, key := range t.Types {
			if !slices.ContainsFunc(types, func(typ TypeDef) bool { return typ.Key == key }) {
				report("type %q is not declared", key)
			}
			if slices.Contains(t.Types[:i], key) {
				report("type %q is listed twice", key)
			}
		}
		if t.URLPattern == "" {
			continue
		}
		if !taxonomyURLPattern.MatchString(t.URLPattern) {
			report(`URL pattern %q must be one lower-case segment and {slug}, such as "/topics/{slug}"`, t.URLPattern)
			continue
		}
		if serverOwnedURLPattern(t.URLPattern) {
			report("URL pattern %q uses a path the server owns", t.URLPattern)
		}
		segment := firstSegment(t.URLPattern)
		for _, typ := range types {
			if typ.URLPattern != "" && firstSegment(typ.URLPattern) == segment {
				report("URL pattern %q starts with /%s/, which type %q uses", t.URLPattern, segment, typ.Key)
			}
		}
		if owner, taken := segmentOwner[segment]; taken {
			report("URL pattern %q starts with /%s/, which taxonomy %q uses", t.URLPattern, segment, owner)
		}
		segmentOwner[segment] = t.Key
	}
	return problems
}

func firstSegment(pattern string) string {
	segment, _, _ := strings.Cut(strings.TrimPrefix(pattern, "/"), "/")
	return segment
}

// TermPath is the archive path of the term with slug, without a language prefix
// and with the trailing slash the site serves. It is empty when the taxonomy
// declares no archives.
func (t TaxonomyDef) TermPath(slug string) string {
	if t.URLPattern == "" {
		return ""
	}
	return strings.ReplaceAll(t.URLPattern, "{slug}", slug) + "/"
}

// Taxonomy returns the taxonomy with key. Category and tag are taxonomies of
// every model, and cover all of its types.
func (m *Model) Taxonomy(key string) (TaxonomyDef, bool) {
	if slices.Contains(builtInTaxonomies, key) {
		return TaxonomyDef{Key: key, Nested: true, Types: m.TypeKeys(), URLPattern: "/" + key + "/{slug}"}, true
	}
	i := slices.IndexFunc(m.manifest.Taxonomies, func(t TaxonomyDef) bool { return t.Key == key })
	if i < 0 {
		return TaxonomyDef{}, false
	}
	return m.manifest.Taxonomies[i], true
}

// TaxonomyKeys lists category, tag and the declared taxonomies.
func (m *Model) TaxonomyKeys() []string {
	return m.taxonomyKeysOf(func(TaxonomyDef) bool { return true })
}

// ArchiveTaxonomyKeys lists the taxonomies whose terms have an archive page.
func (m *Model) ArchiveTaxonomyKeys() []string {
	return m.taxonomyKeysOf(func(t TaxonomyDef) bool { return t.URLPattern != "" })
}

// NestedTaxonomyKeys lists the taxonomies whose terms can have a parent.
func (m *Model) NestedTaxonomyKeys() []string {
	return m.taxonomyKeysOf(func(t TaxonomyDef) bool { return t.Nested })
}

// TypeTaxonomyKeys lists the taxonomies whose terms an entry of type typ can
// have: category and tag, also for a type that is not declared, and the
// declared taxonomies that name it.
func (m *Model) TypeTaxonomyKeys(typ string) []string {
	return m.taxonomyKeysOf(func(t TaxonomyDef) bool { return slices.Contains(t.Types, typ) })
}

func (m *Model) taxonomyKeysOf(keep func(TaxonomyDef) bool) []string {
	keys := slices.Clone(builtInTaxonomies)
	for _, t := range m.manifest.Taxonomies {
		if keep(t) {
			keys = append(keys, t.Key)
		}
	}
	return keys
}

// TermCounts is the SQL condition that an entry's term counts: its taxonomy is
// category or tag, or a declared one that covers the entry's type. taxonomy and
// typ are SQL expressions for the two, and pairs the placeholder that takes
// TaxonomyTypes. Every read that joins entries to terms applies it, because
// stored assignments stay when a declaration or an entry's type changes.
func TermCounts(taxonomy, typ, pairs string) string {
	return `(` + taxonomy + ` IN ('category', 'tag') OR ` + taxonomy + ` || ':' || ` + typ + ` = ANY(` + pairs + `::text[]))`
}

// TaxonomyTypes lists each declared taxonomy with each type it covers, as
// "topic:post", for TermCounts.
func (m *Model) TaxonomyTypes() []string {
	pairs := []string{}
	for _, t := range m.manifest.Taxonomies {
		for _, typ := range t.Types {
			pairs = append(pairs, t.Key+":"+typ)
		}
	}
	return pairs
}
