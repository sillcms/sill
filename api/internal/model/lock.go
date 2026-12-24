package model

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
)

// Lock is the committed snapshot of the model that the next change is compared
// with. It holds what can hurt stored entries and nothing else, so a new label
// or another field order needs no new lock.
type Lock struct {
	Types      []LockedType     `json:"types"`
	Taxonomies []LockedTaxonomy `json:"taxonomies,omitempty"`
}

// LockedTaxonomy is a Taxonomy as the lock carries it.
type LockedTaxonomy struct {
	Key    string   `json:"key"`
	Nested bool     `json:"nested"`
	Types  []string `json:"types"`
}

// LockedType is a Type as the lock carries it.
type LockedType struct {
	Key    string        `json:"key"`
	Fields []LockedField `json:"fields"`
}

// LockedField is a field as the lock carries it. Its names are those of
// FieldDef.
type LockedField struct {
	Key          string   `json:"key"`
	Kind         Kind     `json:"kind"`
	Was          []string `json:"was,omitempty"`
	Required     bool     `json:"required"`
	Translatable bool     `json:"translatable"`
	Unique       bool     `json:"unique"`
	AdminOnly    bool     `json:"admin_only"`
	// HasDefault stands for the default itself, which can change safely.
	HasDefault bool     `json:"has_default"`
	Min        *float64 `json:"min,omitempty"`
	Max        *float64 `json:"max,omitempty"`
	MinLength  *int     `json:"min_length,omitempty"`
	MaxLength  *int     `json:"max_length,omitempty"`
	Pattern    string   `json:"pattern,omitempty"`
	// Options holds the values, not the labels.
	Options          []string `json:"options,omitempty"`
	MinItems         *int     `json:"min_items,omitempty"`
	MaxItems         *int     `json:"max_items,omitempty"`
	TargetType       string   `json:"target_type,omitempty"`
	Multiple         bool     `json:"multiple,omitempty"`
	AllowedMIMETypes []string `json:"allowed_mime_types,omitempty"`
}

// lock sorts everything whose order means nothing to stored entries. Was keeps
// its order, which decides the key a value is read from.
func (m *Model) lock() Lock {
	l := Lock{Types: make([]LockedType, 0, len(m.manifest.Types))}
	for _, t := range m.manifest.Types {
		locked := LockedType{Key: t.Key, Fields: make([]LockedField, 0, len(t.Fields))}
		for _, f := range t.Fields {
			locked.Fields = append(locked.Fields, f.lock())
		}
		slices.SortFunc(locked.Fields, func(a, b LockedField) int { return cmp.Compare(a.Key, b.Key) })
		l.Types = append(l.Types, locked)
	}
	slices.SortFunc(l.Types, func(a, b LockedType) int { return cmp.Compare(a.Key, b.Key) })
	for _, t := range m.manifest.Taxonomies {
		l.Taxonomies = append(l.Taxonomies, LockedTaxonomy{Key: t.Key, Nested: t.Nested, Types: slices.Sorted(slices.Values(t.Types))})
	}
	slices.SortFunc(l.Taxonomies, func(a, b LockedTaxonomy) int { return cmp.Compare(a.Key, b.Key) })
	return l
}

func (f FieldDef) lock() LockedField {
	var options []string
	for _, o := range f.Options {
		options = append(options, o.Value)
	}
	slices.Sort(options)
	return LockedField{
		Key: f.Key, Kind: f.Kind, Was: append([]string(nil), f.Was...),
		Required: f.Required, Translatable: f.Translatable, Unique: f.Unique, AdminOnly: f.AdminOnly, HasDefault: f.Default != nil,
		Min: f.Min, Max: f.Max, MinLength: f.MinLength, MaxLength: f.MaxLength, Pattern: f.Pattern,
		Options: options, MinItems: f.MinItems, MaxItems: f.MaxItems,
		TargetType: f.TargetType, Multiple: f.Multiple,
		AllowedMIMETypes: slices.Sorted(slices.Values(f.AllowedMIMETypes)),
	}
}

// LockJSON is the lock file of m: the same bytes for the same model.
func (m *Model) LockJSON() ([]byte, error) {
	raw, err := json.MarshalIndent(m.lock(), "", "  ")
	if err != nil {
		return nil, err
	}
	return append(raw, '\n'), nil
}

// ParseLock reads a lock file.
func ParseLock(raw []byte) (Lock, error) {
	// The earlier format held whole definitions, a default and no has_default.
	// Read as this one, a field would lose its default without a word.
	var format struct {
		Types []struct {
			Fields []struct {
				HasDefault *bool `json:"has_default"`
			} `json:"fields"`
		} `json:"types"`
	}
	if err := json.Unmarshal(raw, &format); err != nil {
		return Lock{}, fmt.Errorf("read the model lock: %w", err)
	}
	for _, t := range format.Types {
		for _, f := range t.Fields {
			if f.HasDefault == nil {
				return Lock{}, errors.New("read the model lock: it is in an earlier format that cannot be compared. " +
					"Set your model change aside, run `sill model lock` to write the lock again, commit it, then check the change")
			}
		}
	}
	var l Lock
	if err := json.Unmarshal(raw, &l); err != nil {
		return Lock{}, fmt.Errorf("read the model lock: %w", err)
	}
	return l, nil
}

// Changes names the types, fields and taxonomies that are new since the lock or
// have other rules, safe changes included. What is gone is in Breaks.
func (m *Model) Changes(l Lock) []string {
	var out []string
	current := m.lock()
	for _, t := range current.Types {
		i := slices.IndexFunc(l.Types, func(old LockedType) bool { return old.Key == t.Key })
		if i < 0 {
			out = append(out, fmt.Sprintf("type %q is new", t.Key))
			continue
		}
		old := l.Types[i].Fields
		for _, f := range t.Fields {
			j := slices.IndexFunc(old, func(before LockedField) bool { return before.Key == f.Key })
			switch {
			case j < 0:
				out = append(out, fmt.Sprintf("type %q: field %q is new", t.Key, f.Key))
			case !reflect.DeepEqual(old[j], f):
				out = append(out, fmt.Sprintf("type %q: field %q has other rules", t.Key, f.Key))
			}
		}
	}
	for _, t := range current.Taxonomies {
		i := slices.IndexFunc(l.Taxonomies, func(old LockedTaxonomy) bool { return old.Key == t.Key })
		switch {
		case i < 0:
			out = append(out, fmt.Sprintf("taxonomy %q is new", t.Key))
		case !reflect.DeepEqual(l.Taxonomies[i], t):
			out = append(out, fmt.Sprintf("taxonomy %q has other rules", t.Key))
		}
	}
	return out
}

// Breaks lists what changed since the lock in a way that entries and terms
// stored under it may not survive: their values would disappear, change meaning
// or be refused at the next save. Each line names the type and field, or the
// taxonomy, and says what to do.
func (m *Model) Breaks(l Lock) []string {
	var out []string
	for _, old := range l.Types {
		t, ok := m.Type(old.Key)
		if !ok {
			out = append(out, fmt.Sprintf("type %q was removed: its entries can no longer be edited. Delete or move them first", old.Key))
			continue
		}
		for _, problem := range typeBreaks(old, t) {
			out = append(out, fmt.Sprintf("type %q: %s", t.Key, problem))
		}
	}
	for _, old := range l.Taxonomies {
		out = append(out, m.taxonomyBreaks(old)...)
	}
	return out
}

func (m *Model) taxonomyBreaks(old LockedTaxonomy) []string {
	t, ok := m.Taxonomy(old.Key)
	if !ok {
		return []string{fmt.Sprintf("taxonomy %q was removed: its terms are no longer shown and its archives answer 404. "+
			"The terms stay stored until it is declared again. If it was renamed, keep the key and change the label or URL pattern", old.Key)}
	}
	var out []string
	for _, typ := range old.Types {
		if !slices.Contains(t.Types, typ) {
			out = append(out, fmt.Sprintf("taxonomy %q no longer covers type %q: entries of that type stop showing their terms until it is back", t.Key, typ))
		}
	}
	if old.Nested && !t.Nested {
		out = append(out, fmt.Sprintf("taxonomy %q is no longer nested: the parents of its terms are ignored, and a term's next save clears its parent", t.Key))
	}
	return out
}

func typeBreaks(old LockedType, t TypeDef) []string {
	var out []string
	known := map[string]string{}
	for _, before := range old.Fields {
		f, ok := t.field(before.Key)
		if !ok {
			f, ok = t.renamedFrom(before.Key)
		}
		if !ok {
			out = append(out, fmt.Sprintf("field %q was removed: its stored values are no longer shown. If it was renamed, declare Was(%q) on the new field", before.Key, before.Key))
			continue
		}
		if first, taken := known[f.Key]; taken {
			out = append(out, fmt.Sprintf("field %q takes the values of both %q and %q: an entry that has both loses one. Keep the two fields apart", f.Key, first, before.Key))
			continue
		}
		known[f.Key] = before.Key
		for _, problem := range fieldBreaks(before, f) {
			out = append(out, fmt.Sprintf("field %q %s", f.Key, problem))
		}
	}
	for _, f := range t.Fields {
		if _, ok := known[f.Key]; !ok && f.Required && f.Default == nil {
			out = append(out, fmt.Sprintf("field %q is new and required, but has no default: existing entries cannot be saved without it. %s", f.Key, withoutRequired(f)))
		}
	}
	return out
}

// withoutRequired says how to keep entries without a value for f savable.
func withoutRequired(f FieldDef) string {
	if f.Unique {
		return "Drop Required"
	}
	return "Add Default or drop Required"
}

func (t TypeDef) renamedFrom(key string) (FieldDef, bool) {
	i := slices.IndexFunc(t.Fields, func(f FieldDef) bool { return slices.Contains(f.Was, key) })
	if i < 0 {
		return FieldDef{}, false
	}
	return t.Fields[i], true
}

func fieldBreaks(old LockedField, f FieldDef) []string {
	var out []string
	report := func(format string, args ...any) { out = append(out, fmt.Sprintf(format, args...)) }
	if old.AdminOnly && !f.AdminOnly {
		report("is no longer admin-only: its stored values become public. Add a field with another key instead")
	}
	if old.Kind != f.Kind {
		report("changed from %s to %s: stored values do not fit the new kind. Add a field with another key instead", old.Kind, f.Kind)
		return out
	}
	if old.Multiple != f.Multiple {
		report("changed between one reference and a list: stored values do not fit. Add a field with another key instead")
	}
	if old.TargetType != f.TargetType {
		report("links to type %q instead of %q: stored links are refused. Add a field with another key instead", f.TargetType, old.TargetType)
	}
	for _, key := range old.Was {
		if key != f.Key && !slices.Contains(f.Was, key) {
			report("no longer declares Was(%q): entries not saved since that rename lose the value. Keep the old key in Was", key)
		}
	}
	switch {
	case f.Required && f.Default == nil && (!old.Required || old.HasDefault):
		report("is now required without a default: entries without a value cannot be saved. %s", withoutRequired(f))
	// A cleared default is stored as null, which the default does not replace.
	case f.Required && !old.Required && old.HasDefault:
		report("is now required: entries that cleared its default cannot be saved. Drop Required")
	}
	if f.Unique && !old.Unique {
		report("is now unique: entries that share a value cannot be saved")
	}
	if old.Translatable && !f.Translatable {
		report("is no longer translatable: translations lose their own value")
	}
	narrower := func(what string, was, is any) {
		report("has a narrower %s (%v, was %v): stored values outside it are refused at the next save", what, is, was)
	}
	lowered(narrower, "max", old.Max, f.Max)
	lowered(narrower, "max length", old.MaxLength, f.MaxLength)
	lowered(narrower, "max items", old.MaxItems, f.MaxItems)
	raised(narrower, "min", old.Min, f.Min)
	raised(narrower, "min length", old.MinLength, f.MinLength)
	raised(narrower, "min items", old.MinItems, f.MinItems)
	if f.Pattern != "" && f.Pattern != old.Pattern {
		report("has a new pattern %q: stored values that do not match it are refused at the next save", f.Pattern)
	}
	for _, option := range old.Options {
		if !hasOption(f, option) {
			report("lost the option %q: entries that chose it are refused at the next save. Keep the option", option)
		}
	}
	if len(f.AllowedMIMETypes) > 0 && (len(old.AllowedMIMETypes) == 0 ||
		slices.ContainsFunc(old.AllowedMIMETypes, func(mime string) bool { return !f.AllowsMIME(mime) })) {
		report("allows fewer file types: a stored file of another type is refused at the next save")
	}
	return out
}

func lowered[N int | float64](report func(what string, was, is any), what string, old, limit *N) {
	if limit != nil && (old == nil || *limit < *old) {
		report(what, orNone(old), *limit)
	}
}

func raised[N int | float64](report func(what string, was, is any), what string, old, limit *N) {
	if limit != nil && (old == nil || *limit > *old) {
		report(what, orNone(old), *limit)
	}
}

func orNone[N int | float64](n *N) any {
	if n == nil {
		return "none"
	}
	return *n
}

// AllowsMIME reports whether a media field takes a file of this type. A family
// such as "image/*" is allowed only by the same family.
func (f FieldDef) AllowsMIME(mime string) bool {
	return len(f.AllowedMIMETypes) == 0 || slices.ContainsFunc(f.AllowedMIMETypes, func(a string) bool {
		family, any := strings.CutSuffix(a, "*")
		return a == mime || any && strings.HasPrefix(mime, family)
	})
}
