package model

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// Lock is the committed snapshot of the model that the next change is compared
// with.
type Lock struct {
	Types []TypeDef `json:"types"`
}

// LockJSON is the lock file of m. The hash stays out, so that two branches that
// change different types do not conflict on it.
func (m *Model) LockJSON() ([]byte, error) {
	raw, err := json.MarshalIndent(Lock{Types: m.manifest.Types}, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(raw, '\n'), nil
}

// ParseLock reads a lock file.
func ParseLock(raw []byte) (Lock, error) {
	var l Lock
	if err := json.Unmarshal(raw, &l); err != nil {
		return Lock{}, fmt.Errorf("read the model lock: %w", err)
	}
	return l, nil
}

// Breaks lists what changed since the lock in a way that entries stored under
// it may not survive: their values would disappear, change meaning or be
// refused at the next save. Each line names the type and field and says what
// to do.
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
	return out
}

func typeBreaks(old, t TypeDef) []string {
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

func fieldBreaks(old, f FieldDef) []string {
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
	case f.Required && f.Default == nil && (!old.Required || old.Default != nil):
		report("is now required without a default: entries without a value cannot be saved. %s", withoutRequired(f))
	// A cleared default is stored as null, which the default does not replace.
	case f.Required && !old.Required && old.Default != nil:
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
	for _, o := range old.Options {
		if !hasOption(f, o.Value) {
			report("lost the option %q: entries that chose it are refused at the next save. Keep the option", o.Value)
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
