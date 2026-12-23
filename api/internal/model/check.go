package model

import (
	"errors"
	"fmt"
	"math"
	"net/mail"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// BuiltInColumns are the entry list columns every type has: the title and the
// ones a saved view can name (entryviews.ColumnIDs).
var BuiltInColumns = []string{"title", "stage", "author", "note", "by", "updated", "tags", "categories", "lang", "published"}

// reservedKeys are the names an entry already uses, so a type or field with one
// would be ambiguous. BuiltInColumns are reserved too, because ListColumns
// mixes them with field keys.
var reservedKeys = []string{
	"id", "type", "slug", "lang", "translation_group", "author_id", "status", "translation_status", "source_changed",
	"title", "body", "seo", "published_at", "publish_at", "created_at", "updated_at", "version", "cover_media_id",
	"cover", "excerpt", "trashed_at", "fields",
	// The entry list uses "all" for no type filter.
	"all",
}

var (
	keyPattern        = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)
	iconPattern       = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	urlPatternPattern = regexp.MustCompile(`^(/[a-z0-9]+(-[a-z0-9]+)*)*/\{slug\}$`)
	mimePattern       = regexp.MustCompile(`^[a-z]+/(\*|[a-z0-9][a-z0-9.+-]*)$`)
)

func check(types []TypeDef) error {
	var problems []error
	typeKeys := map[string]bool{}
	for _, t := range types {
		typeKeys[t.Key] = true
	}
	seen := map[string]bool{}
	urlOwner := map[string]string{}
	for _, t := range types {
		report := func(format string, args ...any) {
			problems = append(problems, fmt.Errorf("type %q: %s", t.Key, fmt.Sprintf(format, args...)))
		}
		if msg := keyProblem(t.Key); msg != "" {
			report("%s", msg)
		}
		if seen[t.Key] {
			report("declared twice")
		}
		seen[t.Key] = true
		if strings.TrimSpace(t.Label) == "" || strings.TrimSpace(t.Singular) == "" || strings.TrimSpace(t.Plural) == "" {
			report("label, singular and plural are all needed")
		}
		if !iconPattern.MatchString(t.Icon) {
			report("icon %q is not a kebab-case icon name", t.Icon)
		}
		if t.URLPattern != "" {
			if !urlPatternPattern.MatchString(t.URLPattern) {
				report(`URL pattern %q must be a lower-case path ending in /{slug}, such as "/events/{slug}"`, t.URLPattern)
			} else if owner, taken := urlOwner[t.URLPattern]; taken {
				report("URL pattern %q is already used by type %q", t.URLPattern, owner)
			} else {
				urlOwner[t.URLPattern] = t.Key
			}
		}

		fieldKeys := map[string]bool{}
		for _, f := range t.Fields {
			reportField := func(format string, args ...any) {
				report("field %q: %s", f.Key, fmt.Sprintf(format, args...))
			}
			if msg := keyProblem(f.Key); msg != "" {
				reportField("%s", msg)
			}
			if fieldKeys[f.Key] {
				reportField("declared twice")
			}
			fieldKeys[f.Key] = true
			if f.Kind == KindReference && !typeKeys[f.TargetType] {
				reportField("target type %q is not declared", f.TargetType)
			}
			checkField(f, reportField)
		}

		if len(t.ListColumns) == 0 {
			report("at least one list column is needed")
		}
		for i, c := range t.ListColumns {
			if !slices.Contains(BuiltInColumns, c) && !fieldKeys[c] {
				report("list column %q is neither a built-in column nor a field of this type", c)
			}
			if slices.Contains(t.ListColumns[:i], c) {
				report("list column %q is listed twice", c)
			}
		}
	}
	return errors.Join(problems...)
}

// keyProblem says what is wrong with a type or field key, or "".
func keyProblem(key string) string {
	switch {
	case !keyPattern.MatchString(key):
		return "the key must be ASCII snake_case, start with a letter and have at most 63 characters"
	case slices.Contains(reservedKeys, key) || slices.Contains(BuiltInColumns, key):
		return "the key is reserved"
	}
	return ""
}

func checkField(f FieldDef, report func(format string, args ...any)) {
	if strings.TrimSpace(f.Label) == "" {
		report("the label is empty")
	}
	finite := true
	for _, n := range []*float64{f.Min, f.Max} {
		if n != nil && (math.IsNaN(*n) || math.IsInf(*n, 0)) {
			report("min and max must be finite numbers")
			finite = false
		}
	}
	if finite && f.Min != nil && f.Max != nil && *f.Min > *f.Max {
		report("min %v is greater than max %v", *f.Min, *f.Max)
	}
	checkCounts(f.MinLength, f.MaxLength, "min length", "max length", report)
	checkCounts(f.MinItems, f.MaxItems, "min items", "max items", report)
	if _, err := regexp.Compile(f.Pattern); err != nil {
		report("pattern does not compile as RE2: %v", err)
		return
	}
	if f.Kind == KindSelect || f.Kind == KindMultiselect {
		checkOptions(f, report)
	}
	for _, m := range f.AllowedMIMETypes {
		if !mimePattern.MatchString(m) {
			report(`allowed MIME type %q must look like "image/png" or "image/*"`, m)
		}
	}
	if f.Default != nil {
		if msg := defaultProblem(f); msg != "" {
			report("the default %s", msg)
		}
	}
}

func checkCounts(low, high *int, lowName, highName string, report func(format string, args ...any)) {
	if low != nil && *low < 0 {
		report("%s must not be negative", lowName)
	}
	if high != nil && *high < 1 {
		report("%s must be at least 1", highName)
	}
	if low != nil && high != nil && *low > *high {
		report("%s %d is greater than %s %d", lowName, *low, highName, *high)
	}
}

func checkOptions(f FieldDef, report func(format string, args ...any)) {
	if len(f.Options) == 0 {
		report("at least one option is needed")
	}
	seen := map[string]bool{}
	for _, o := range f.Options {
		if strings.TrimSpace(o.Value) == "" || strings.TrimSpace(o.Label) == "" {
			report("every option needs a value and a label")
		}
		if seen[o.Value] {
			report("option %q is listed twice", o.Value)
		}
		seen[o.Value] = true
	}
	if f.MinItems != nil && *f.MinItems > len(f.Options) {
		report("min items %d is more than the %d options", *f.MinItems, len(f.Options))
	}
}

// defaultProblem says why the field would refuse its own default, or "".
func defaultProblem(f FieldDef) string {
	switch v := f.Default.(type) {
	case float64:
		switch {
		case math.IsNaN(v) || math.IsInf(v, 0):
			return "must be a finite number"
		case f.Min != nil && v < *f.Min, f.Max != nil && v > *f.Max:
			return "is outside min and max"
		}
	case []string:
		if f.Required && len(v) == 0 {
			return "is empty, but the field is required"
		}
		if f.MinItems != nil && len(v) < *f.MinItems || f.MaxItems != nil && len(v) > *f.MaxItems {
			return "has fewer or more items than allowed"
		}
		for i, value := range v {
			if !hasOption(f, value) {
				return fmt.Sprintf("%q is not one of the options", value)
			}
			if slices.Contains(v[:i], value) {
				return fmt.Sprintf("lists %q twice", value)
			}
		}
	case string:
		if f.Required && strings.TrimSpace(v) == "" {
			return "is empty, but the field is required"
		}
		return textDefaultProblem(f, v)
	}
	return ""
}

func textDefaultProblem(f FieldDef, v string) string {
	switch f.Kind {
	case KindSelect:
		if !hasOption(f, v) {
			return fmt.Sprintf("%q is not one of the options", v)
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
	}
	n := utf8.RuneCountInString(v)
	switch {
	case f.MinLength != nil && n < *f.MinLength, f.MaxLength != nil && n > *f.MaxLength:
		return "is shorter or longer than allowed"
	case f.Pattern != "" && !regexp.MustCompile(f.Pattern).MatchString(v):
		return "does not match the pattern"
	}
	return ""
}

func hasOption(f FieldDef, value string) bool {
	return slices.ContainsFunc(f.Options, func(o Option) bool { return o.Value == value })
}
