package model

import (
	"slices"
	"strings"
)

// Kind says what a field holds and which options it takes.
type Kind string

const (
	KindText        Kind = "text"
	KindTextarea    Kind = "textarea"
	KindNumber      Kind = "number"
	KindBoolean     Kind = "boolean"
	KindDate        Kind = "date"
	KindDateTime    Kind = "datetime"
	KindSelect      Kind = "select"
	KindMultiselect Kind = "multiselect"
	KindURL         Kind = "url"
	KindEmail       Kind = "email"
	KindMedia       Kind = "media"
	KindReference   Kind = "reference"
)

// Option is one choice of a select or multiselect field.
type Option struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// FieldDef is a field as the manifest carries it. An option that is not set, or
// that the kind does not take, stays out of the JSON.
type FieldDef struct {
	Key          string `json:"key"`
	Kind         Kind   `json:"kind"`
	Label        string `json:"label"`
	Help         string `json:"help,omitempty"`
	Required     bool   `json:"required"`
	Translatable bool   `json:"translatable"`
	Searchable   bool   `json:"searchable"`
	Unique       bool   `json:"unique"`
	AdminOnly    bool   `json:"admin_only"`
	Sortable     bool   `json:"sortable"`
	// Was holds the keys the field had before, latest first.
	Was []string `json:"was,omitempty"`
	// Default is a string, float64, bool or []string, depending on the kind.
	Default          any      `json:"default,omitempty"`
	Min              *float64 `json:"min,omitempty"`
	Max              *float64 `json:"max,omitempty"`
	MinLength        *int     `json:"min_length,omitempty"`
	MaxLength        *int     `json:"max_length,omitempty"`
	Pattern          string   `json:"pattern,omitempty"`
	Options          []Option `json:"options,omitempty"`
	MinItems         *int     `json:"min_items,omitempty"`
	MaxItems         *int     `json:"max_items,omitempty"`
	TargetType       string   `json:"target_type,omitempty"`
	Multiple         bool     `json:"multiple,omitempty"`
	AllowedMIMETypes []string `json:"allowed_mime_types,omitempty"`
}

// Field is a field declaration, built with one of this package's constructors.
type Field interface {
	definition() FieldDef
}

// base holds the options every kind takes. B is the kind's own type, so a chain
// keeps offering that kind's options, and only those.
type base[B any] struct {
	def  FieldDef
	self *B
}

func newBase[B any](self *B, key string, kind Kind) base[B] {
	return base[B]{self: self, def: FieldDef{Key: key, Kind: kind, Label: labelFromKey(key), Translatable: true}}
}

// labelFromKey turns starts_on into "Starts on".
func labelFromKey(key string) string {
	label := strings.ReplaceAll(key, "_", " ")
	if label == "" {
		return ""
	}
	return strings.ToUpper(label[:1]) + label[1:]
}

func (b *base[B]) definition() FieldDef { return b.def }

// Label replaces the label made from the key ("starts_on" gives "Starts on").
func (b *base[B]) Label(label string) *B { b.def.Label = label; return b.self }

// Help is a line of guidance shown with the field.
func (b *base[B]) Help(text string) *B { b.def.Help = text; return b.self }

// Required refuses an entry without a value.
func (b *base[B]) Required() *B { b.def.Required = true; return b.self }

// NotTranslatable makes every translation of an entry share one value.
func (b *base[B]) NotTranslatable() *B { b.def.Translatable = false; return b.self }

// Searchable adds the value to entry search.
func (b *base[B]) Searchable() *B { b.def.Searchable = true; return b.self }

// Unique refuses a value another entry of the type has in the same language. It
// cannot go with Default, which would give two entries the same value.
func (b *base[B]) Unique() *B { b.def.Unique = true; return b.self }

// AdminOnly keeps the field out of everything the public can read.
func (b *base[B]) AdminOnly() *B { b.def.AdminOnly = true; return b.self }

// Was names the keys the field had before it was renamed, latest first. An
// entry that still has its value under one of them shows it, and its next save
// moves the value to the new key.
func (b *base[B]) Was(oldKeys ...string) *B { b.def.Was = slices.Clone(oldKeys); return b.self }

// TextField is a text, textarea, url or email field.
type TextField struct{ base[TextField] }

func newText(key string, kind Kind) *TextField {
	f := &TextField{}
	f.base = newBase(f, key, kind)
	return f
}

// Text is a single line of text.
func Text(key string) *TextField { return newText(key, KindText) }

// Textarea is plain text over several lines.
func Textarea(key string) *TextField { return newText(key, KindTextarea) }

// URL is an absolute http or https address.
func URL(key string) *TextField { return newText(key, KindURL) }

// Email is one email address.
func Email(key string) *TextField { return newText(key, KindEmail) }

func (f *TextField) Default(value string) *TextField { f.def.Default = value; return f }

// MinLength is counted in characters, not bytes, as is MaxLength.
func (f *TextField) MinLength(n int) *TextField { f.def.MinLength = &n; return f }

func (f *TextField) MaxLength(n int) *TextField { f.def.MaxLength = &n; return f }

// Pattern is an RE2 expression the value must match somewhere; anchor it with ^
// and $ to match the whole value.
func (f *TextField) Pattern(expr string) *TextField { f.def.Pattern = expr; return f }

// Sortable lets the entry list sort by the field. A select sorts in the order
// of its options. The kinds that hold a list, a file or a link do not take it.
func (f *TextField) Sortable() *TextField { f.def.Sortable = true; return f }

// NumberField is a number field.
type NumberField struct{ base[NumberField] }

// Number is an integer or a decimal number.
func Number(key string) *NumberField {
	f := &NumberField{}
	f.base = newBase(f, key, KindNumber)
	return f
}

func (f *NumberField) Default(value float64) *NumberField { f.def.Default = value; return f }

// Min is the smallest value allowed.
func (f *NumberField) Min(n float64) *NumberField { f.def.Min = &n; return f }

// Max is the largest value allowed.
func (f *NumberField) Max(n float64) *NumberField { f.def.Max = &n; return f }

func (f *NumberField) Sortable() *NumberField { f.def.Sortable = true; return f }

// BooleanField is a yes or no field.
type BooleanField struct{ base[BooleanField] }

func Boolean(key string) *BooleanField {
	f := &BooleanField{}
	f.base = newBase(f, key, KindBoolean)
	return f
}

func (f *BooleanField) Default(value bool) *BooleanField { f.def.Default = value; return f }

func (f *BooleanField) Sortable() *BooleanField { f.def.Sortable = true; return f }

// DateField is a date or datetime field.
type DateField struct{ base[DateField] }

// Date is a calendar day, YYYY-MM-DD.
func Date(key string) *DateField {
	f := &DateField{}
	f.base = newBase(f, key, KindDate)
	return f
}

// DateTime is a moment in time, in RFC 3339 form.
func DateTime(key string) *DateField {
	f := &DateField{}
	f.base = newBase(f, key, KindDateTime)
	return f
}

// Default is written in the field's own form, such as "2027-01-31" for a date.
func (f *DateField) Default(value string) *DateField { f.def.Default = value; return f }

func (f *DateField) Sortable() *DateField { f.def.Sortable = true; return f }

// SelectField is a field with one value from a list.
type SelectField struct{ base[SelectField] }

func Select(key string, options ...Option) *SelectField {
	f := &SelectField{}
	f.base = newBase(f, key, KindSelect)
	f.def.Options = slices.Clone(options)
	return f
}

// Default is the value, not the label, of one of the options.
func (f *SelectField) Default(value string) *SelectField { f.def.Default = value; return f }

func (f *SelectField) Sortable() *SelectField { f.def.Sortable = true; return f }

// MultiselectField is a field with any number of values from a list.
type MultiselectField struct{ base[MultiselectField] }

func Multiselect(key string, options ...Option) *MultiselectField {
	f := &MultiselectField{}
	f.base = newBase(f, key, KindMultiselect)
	f.def.Options = slices.Clone(options)
	return f
}

// Default holds option values, not labels.
func (f *MultiselectField) Default(values ...string) *MultiselectField {
	// Not nil, so that an empty default is [] and not null in JSON.
	f.def.Default = append([]string{}, values...)
	return f
}

func (f *MultiselectField) MinItems(n int) *MultiselectField { f.def.MinItems = &n; return f }

func (f *MultiselectField) MaxItems(n int) *MultiselectField { f.def.MaxItems = &n; return f }

// MediaField is a field with one item from the media library.
type MediaField struct{ base[MediaField] }

func Media(key string) *MediaField {
	f := &MediaField{}
	f.base = newBase(f, key, KindMedia)
	return f
}

// AllowedMIMETypes takes full types ("application/pdf") and whole families
// ("image/*"). Without it any file will do.
func (f *MediaField) AllowedMIMETypes(types ...string) *MediaField {
	f.def.AllowedMIMETypes = slices.Clone(types)
	return f
}

// ReferenceField is a link to one entry.
type ReferenceField struct{ base[ReferenceField] }

// Reference links to one entry of the target type.
func Reference(key, targetType string) *ReferenceField {
	f := &ReferenceField{}
	f.base = newBase(f, key, KindReference)
	f.def.TargetType = targetType
	return f
}

// ReferencesField is an ordered list of links to entries.
type ReferencesField struct{ base[ReferencesField] }

// References links to several entries of the target type. Its kind is reference,
// with multiple set.
func References(key, targetType string) *ReferencesField {
	f := &ReferencesField{}
	f.base = newBase(f, key, KindReference)
	f.def.TargetType = targetType
	f.def.Multiple = true
	return f
}

func (f *ReferencesField) MinItems(n int) *ReferencesField { f.def.MinItems = &n; return f }

func (f *ReferencesField) MaxItems(n int) *ReferencesField { f.def.MaxItems = &n; return f }
