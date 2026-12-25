package model

import (
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"math/big"
	"net/mail"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

// Values holds an entry's custom field values by field key, each as JSON. A
// field without a value has no key, or null when it has a default that was
// cleared.
type Values map[string]json.RawMessage

// ValueError says why an entry's value for one field is refused.
type ValueError struct {
	Key string
	Msg string
}

func (e ValueError) Error() string { return e.Msg }

var null = json.RawMessage("null")

// ParseValues reads a JSON object of values. Empty input and null hold none.
func ParseValues(raw json.RawMessage) (Values, error) {
	out := Values{}
	if len(raw) == 0 {
		return out, nil
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = Values{}
	}
	return out, nil
}

// JSON is v as a JSON object.
func (v Values) JSON() (json.RawMessage, error) {
	if v == nil {
		v = Values{}
	}
	return json.Marshal(v)
}

// Has reports whether v holds a value for key that is not null.
func (v Values) Has(key string) bool {
	raw, ok := v[key]
	return ok && !isNull(raw)
}

func isNull(raw json.RawMessage) bool { return len(raw) == 0 || string(raw) == "null" }

// Type returns the declared type with this key.
func (m *Model) Type(key string) (TypeDef, bool) {
	i := slices.IndexFunc(m.manifest.Types, func(t TypeDef) bool { return t.Key == key })
	if i < 0 {
		return TypeDef{}, false
	}
	return m.manifest.Types[i], true
}

// TypeKeys lists the declared types' keys in declaration order.
func (m *Model) TypeKeys() []string {
	keys := make([]string, 0, len(m.manifest.Types))
	for _, t := range m.manifest.Types {
		keys = append(keys, t.Key)
	}
	return keys
}

// Declares reports whether the type still uses a stored key, as a field's key
// or as one a field had before.
func (t TypeDef) Declares(key string) bool {
	_, isField := t.field(key)
	_, wasField := t.renamedFrom(key)
	return isField || wasField
}

func (t TypeDef) field(key string) (FieldDef, bool) {
	i := slices.IndexFunc(t.Fields, func(f FieldDef) bool { return f.Key == key })
	if i < 0 {
		return FieldDef{}, false
	}
	return t.Fields[i], true
}

// held returns the value v itself holds for f, under its key or one it had
// before.
func (f FieldDef) held(v Values) (json.RawMessage, bool) {
	for _, key := range append([]string{f.Key}, f.Was...) {
		if raw, ok := v[key]; ok {
			return raw, true
		}
	}
	return nil, false
}

// Holds reports whether v itself has a value for the field with this key. A
// cleared value is none, and neither is a default.
func (t TypeDef) Holds(v Values, key string) bool {
	f, ok := t.field(key)
	raw, held := f.held(v)
	return ok && held && !isNull(raw)
}

// stored is what held returns, or f's default when v has nothing for it.
func (f FieldDef) stored(v Values) (json.RawMessage, bool) {
	if raw, ok := f.held(v); ok {
		return raw, true
	}
	if f.Default == nil {
		return nil, false
	}
	raw, err := json.Marshal(f.Default)
	return raw, err == nil
}

// Visible is what stored values show under the current declaration: declared
// fields only, with defaults filled in. It never fails on a value the field
// would refuse today.
func (t TypeDef) Visible(stored Values) Values {
	out := Values{}
	for _, f := range t.Fields {
		raw, ok := f.stored(stored)
		if !ok || isNull(raw) && f.Default == nil {
			continue
		}
		out[f.Key] = raw
	}
	return out
}

// WithoutAdminOnly is v without the values of admin-only fields.
func (t TypeDef) WithoutAdminOnly(v Values) Values {
	out := Values{}
	for key, raw := range v {
		if f, ok := t.field(key); ok && !f.AdminOnly {
			out[key] = raw
		}
	}
	return out
}

// Check refuses a key the type does not declare and a value its field does not
// take, and returns the values as they are stored. An empty text or list
// becomes null. It does not look at required fields; see Resolve.
func (t TypeDef) Check(values Values) (Values, error) {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	out := make(Values, len(values))
	for _, key := range keys {
		f, ok := t.field(key)
		if !ok {
			return nil, ValueError{Key: key, Msg: fmt.Sprintf("%q is not a field of type %s", key, t.Key)}
		}
		raw, err := f.check(values[key])
		if err != nil {
			return nil, err
		}
		out[key] = raw
	}
	return out, nil
}

func (f FieldDef) check(raw json.RawMessage) (json.RawMessage, error) {
	if isNull(raw) {
		return null, nil
	}
	refuse := func(problem string) (json.RawMessage, error) {
		return nil, ValueError{Key: f.Key, Msg: f.Label + " " + problem}
	}
	var value any
	var err error
	number := false
	problem := "must be text"
	switch {
	case f.Kind == KindNumber:
		var n float64
		problem, err = "must be a number", json.Unmarshal(raw, &n)
		value, number = n, true
		if err == nil && !keepsExactly(raw, n) {
			return refuse("has more digits than a number field can keep exactly: use at most 15, or a text field")
		}
	case f.Kind == KindBoolean:
		var b bool
		problem, err = "must be true or false", json.Unmarshal(raw, &b)
		value = b
	case f.Kind == KindMultiselect || f.Multiple:
		var list []string
		problem, err = "must be a list of texts", json.Unmarshal(raw, &list)
		value = list
	default:
		var s string
		err = json.Unmarshal(raw, &s)
		value = s
	}
	if err != nil {
		return refuse(problem)
	}
	if blank(value) {
		return null, nil
	}
	if f.Kind == KindMedia || f.Kind == KindReference {
		if value, err = canonicalIDs(value); err != nil {
			return refuse("must be an id")
		}
	}
	if problem := valueProblem(f, value); problem != "" {
		return refuse(problem)
	}
	if number {
		return raw, nil
	}
	out, err := json.Marshal(value)
	if err != nil {
		return refuse("cannot be stored")
	}
	return out, nil
}

// keepsExactly reports whether raw is the number n stands for in JSON. Clients
// that read numbers as float64, as JavaScript does, would send any other number
// back changed.
func keepsExactly(raw json.RawMessage, n float64) bool {
	sent, ok := new(big.Rat).SetString(string(raw))
	if !ok {
		return false
	}
	read, ok := new(big.Rat).SetString(strconv.FormatFloat(n, 'g', -1, 64))
	return ok && sent.Cmp(read) == 0
}

// canonicalIDs rewrites an id, or each id of a list, in the one form ids are
// stored and compared in.
func canonicalIDs(value any) (any, error) {
	if s, ok := value.(string); ok {
		id, err := uuid.Parse(s)
		return id.String(), err
	}
	list, _ := value.([]string)
	out := make([]string, 0, len(list))
	for _, s := range list {
		id, err := uuid.Parse(s)
		if err != nil {
			return nil, err
		}
		out = append(out, id.String())
	}
	return out, nil
}

// Carry is what an entry of this type keeps of values stored under type from:
// a field both types declare. An admin-only value stays behind unless the field
// is admin-only here too, and so does a value from does not declare, because
// nothing says whether it was. A type from the model no longer has carries none.
func (t TypeDef) Carry(from TypeDef, stored Values) Values {
	out := Values{}
	for _, f := range t.Fields {
		before, ok := from.field(f.Key)
		if !ok || before.AdminOnly && !f.AdminOnly {
			continue
		}
		if raw, ok := before.stored(stored); ok {
			out[f.Key] = raw
		}
	}
	return out
}

// Merge lays changes over stored: a key changes leaves out keeps its value, or
// takes the default when it has none, and null clears it. Keys the type does
// not declare stay as they are stored, so a field that comes back to the code
// finds its values again. The result still has to pass Resolve.
func (t TypeDef) Merge(stored, changes Values) Values {
	out := Values{}
	maps.Copy(out, stored)
	for _, f := range t.Fields {
		raw, ok := f.stored(stored)
		if change, changed := changes[f.Key]; changed {
			raw, ok = change, true
		}
		out.set(f, raw, ok)
	}
	return out
}

// set stores raw for f, and drops the value of a key f had before. Null is kept only for a field with a default, where a
// missing key would bring the default back.
func (v Values) set(f FieldDef, raw json.RawMessage, ok bool) {
	delete(v, f.Key)
	for _, key := range f.Was {
		delete(v, key)
	}
	switch {
	case !ok || isNull(raw) && f.Default == nil:
	case isNull(raw):
		v[f.Key] = null
	default:
		v[f.Key] = raw
	}
}

// Resolve checks every declared field of merged, required ones included, and
// returns the values to store.
func (t TypeDef) Resolve(merged Values) (Values, error) {
	declared := Values{}
	for _, f := range t.Fields {
		if raw, ok := merged[f.Key]; ok {
			declared[f.Key] = raw
		}
	}
	checked, err := t.Check(declared)
	if err != nil {
		return nil, err
	}
	out := t.Merge(merged, checked)
	for _, f := range t.Fields {
		if f.Required && !out.Has(f.Key) {
			return nil, ValueError{Key: f.Key, Msg: f.Label + " is required"}
		}
	}
	return out, nil
}

// Shared lists the fields all translations of an entry have one value for.
func (t TypeDef) Shared() []FieldDef {
	var out []FieldDef
	for _, f := range t.Fields {
		if !f.Translatable {
			out = append(out, f)
		}
	}
	return out
}

// WithShared is values with the shared fields as source shows them.
func (t TypeDef) WithShared(values, source Values) Values {
	changes := Values{}
	for _, f := range t.Shared() {
		raw, ok := f.stored(source)
		if !ok {
			raw = null
		}
		changes[f.Key] = raw
	}
	return t.Merge(values, changes)
}

// Translatable is the part of what v shows that each language has its own
// value for.
func (t TypeDef) Translatable(v Values) Values {
	out := t.Visible(v)
	for _, f := range t.Shared() {
		delete(out, f.Key)
	}
	return out
}

// SearchText is the text of the searchable fields: what anyone may find, and
// what only the admin search may, because its field is admin-only. A choice is
// found by its label.
func (t TypeDef) SearchText(stored Values) (public, adminOnly string) {
	var open, admin []string
	for _, f := range t.Fields {
		raw, ok := f.stored(stored)
		if !f.Searchable || !ok || isNull(raw) {
			continue
		}
		text := f.searchText(raw)
		if f.AdminOnly {
			admin = append(admin, text...)
		} else {
			open = append(open, text...)
		}
	}
	return strings.Join(open, " "), strings.Join(admin, " ")
}

func (f FieldDef) searchText(raw json.RawMessage) []string {
	switch f.Kind {
	case KindBoolean, KindMedia, KindReference:
		return nil
	case KindNumber:
		// jsonb writes 1e3 as 1000, so the text comes from the value and is the
		// same before and after storing.
		var n float64
		if json.Unmarshal(raw, &n) != nil {
			return nil
		}
		return []string{formatNumber(n)}
	}
	list := textList(raw)
	for i, value := range list {
		for _, o := range f.Options {
			if o.Value == value {
				list[i] = o.Label
			}
		}
	}
	return list
}

// textList is a stored text, or list of texts, as a list. A value that is
// neither, left by an older declaration, gives none.
func textList(raw json.RawMessage) []string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return []string{s}
	}
	var list []string
	if json.Unmarshal(raw, &list) != nil {
		return nil
	}
	return list
}

// IDs returns the ids v holds for f, a media or reference field.
func (f FieldDef) IDs(v Values) []uuid.UUID {
	var out []uuid.UUID
	raw, ok := f.stored(v)
	if !ok || isNull(raw) {
		return nil
	}
	for _, s := range textList(raw) {
		if id, err := uuid.Parse(s); err == nil {
			out = append(out, id)
		}
	}
	return out
}

// URL returns the address v holds for f, a URL field, or "".
func (f FieldDef) URL(v Values) string {
	raw, ok := f.stored(v)
	if !ok {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return ""
	}
	return s
}

// blank reports an empty value: text of nothing but spaces, or an empty list.
func blank(value any) bool {
	switch v := value.(type) {
	case string:
		return strings.TrimSpace(v) == ""
	case []string:
		return len(v) == 0
	}
	return false
}

// valueProblem says why the field refuses value, or "". The text follows the
// field's label or "the default". It never quotes value, which can be a stored
// admin-only one that the caller of a save may not read.
func valueProblem(f FieldDef, value any) string {
	switch v := value.(type) {
	case float64:
		switch {
		case math.IsNaN(v) || math.IsInf(v, 0):
			return "must be a finite number"
		case f.Min != nil && v < *f.Min:
			return "must be at least " + formatNumber(*f.Min)
		case f.Max != nil && v > *f.Max:
			return "must be at most " + formatNumber(*f.Max)
		}
	case []string:
		return listProblem(f, v)
	case string:
		return textProblem(f, v)
	}
	return ""
}

func formatNumber(n float64) string {
	if n == 0 {
		return "0" // Not "-0".
	}
	return strconv.FormatFloat(n, 'f', -1, 64)
}

func listProblem(f FieldDef, list []string) string {
	switch {
	case f.MinItems != nil && len(list) < *f.MinItems:
		return "must have at least " + count(*f.MinItems, "item")
	case f.MaxItems != nil && len(list) > *f.MaxItems:
		return "must have at most " + count(*f.MaxItems, "item")
	}
	for i, value := range list {
		if f.Kind == KindMultiselect && !hasOption(f, value) {
			return "has a value that is not one of the options"
		}
		if slices.Contains(list[:i], value) {
			return "lists a value twice"
		}
	}
	return ""
}

func count(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return strconv.Itoa(n) + " " + noun + "s"
}

func textProblem(f FieldDef, v string) string {
	// PostgreSQL refuses U+0000 in jsonb.
	if !utf8.ValidString(v) || strings.ContainsRune(v, 0) {
		return "must be valid text"
	}
	switch f.Kind {
	case KindSelect:
		if !hasOption(f, v) {
			return "must be one of the options"
		}
		return ""
	case KindDate:
		if _, err := time.Parse(time.DateOnly, v); err != nil {
			return "must be a date such as 2027-01-31"
		}
		return ""
	case KindDateTime:
		if _, err := time.Parse(time.RFC3339, v); err != nil {
			return "must be a time such as 2027-01-31T09:00:00Z"
		}
		return ""
	case KindURL:
		if u, err := url.Parse(v); err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Hostname() == "" {
			return "must be an absolute http or https URL"
		}
	case KindEmail:
		if a, err := mail.ParseAddress(v); err != nil || a.Address != v {
			return "must be an email address"
		}
	case KindText:
		if strings.ContainsAny(v, "\r\n") {
			return "must be one line"
		}
	}
	n := utf8.RuneCountInString(v)
	switch {
	case f.MinLength != nil && n < *f.MinLength:
		return "must be at least " + count(*f.MinLength, "character") + " long"
	case f.MaxLength != nil && n > *f.MaxLength:
		return "must be at most " + count(*f.MaxLength, "character") + " long"
	case f.Pattern != "" && !regexp.MustCompile(f.Pattern).MatchString(v):
		return "does not match the pattern"
	}
	return ""
}
