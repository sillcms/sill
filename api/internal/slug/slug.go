// Package slug canonicalises and validates publication addresses.
package slug

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"golang.org/x/text/unicode/norm"
)

const (
	MaxScalarValues = 200
	MaxBytes        = 200
	MaxEncodedBytes = 600
	// maxCombiningRun stays well below the 30 non-starters after which Go's
	// stream-safe normaliser inserts U+034F, which JavaScript does not do.
	maxCombiningRun = 8
)

var ErrInvalid = errors.New("invalid slug")

var lower = cases.Lower(language.Und)

// Canonical returns the stored spelling of s: NFC, Unicode default lowercase,
// NFC. It reports ErrInvalid when the result is not parts of Unicode letters,
// decimal digits and combining marks joined by single dashes, holds a
// character that draws nothing, or is over one of the length limits.
func Canonical(s string) (string, error) {
	if !utf8.ValidString(s) {
		return "", ErrInvalid
	}
	canonical := norm.NFC.String(lower.String(norm.NFC.String(s)))
	if !valid(canonical) {
		return "", ErrInvalid
	}
	return canonical, nil
}

// Valid reports whether s is already a canonical slug.
func Valid(s string) bool {
	canonical, err := Canonical(s)
	return err == nil && canonical == s
}

func valid(s string) bool {
	if s == "" || utf8.RuneCountInString(s) > MaxScalarValues || len(s) > MaxBytes || len(Encode(s)) > MaxEncodedBytes || !combiningRunValid(s) {
		return false
	}
	for _, part := range strings.Split(s, "-") {
		if part == "" {
			return false
		}
		for i, r := range part {
			allowed := unicode.IsLetter(r) || unicode.Is(unicode.Nd, r) || i > 0 && unicode.Is(unicode.M, r)
			if !allowed || ignorable(r) {
				return false
			}
		}
	}
	return true
}

// ignorable reports Unicode's default-ignorable code points and variation
// selectors, some of which are letters or marks.
func ignorable(r rune) bool {
	return unicode.In(r, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector)
}

// combiningRunValid counts consecutive marks in the fully decomposed form, so
// a precomposed base cannot hide the length of the run that follows it.
func combiningRunValid(s string) bool {
	run := 0
	for _, r := range norm.NFD.String(s) {
		if unicode.Is(unicode.M, r) {
			run++
			if run > maxCombiningRun {
				return false
			}
		} else {
			run = 0
		}
	}
	return true
}

const hex = "0123456789ABCDEF"

// Encode returns the canonical URI spelling of a slug: every non-unreserved
// UTF-8 byte percent-encoded with uppercase hex digits.
func Encode(s string) string {
	ascii := true
	for i := 0; i < len(s); i++ {
		if !unreserved(s[i]) {
			ascii = false
			break
		}
	}
	if ascii {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if unreserved(c) {
			b.WriteByte(c)
		} else {
			b.WriteByte('%')
			b.WriteByte(hex[c>>4])
			b.WriteByte(hex[c&15])
		}
	}
	return b.String()
}

func unreserved(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '.' || c == '_' || c == '~'
}

// Truncate cuts s at a UTF-8 boundary within the slug byte and scalar-value
// limits, then drops trailing dashes. It does not otherwise change or validate
// s; callers validate the result before storing it.
func Truncate(s string) string {
	return truncate(s, MaxBytes, MaxScalarValues)
}

// TruncateBytes is Truncate with a smaller byte limit.
func TruncateBytes(s string, maxBytes int) string {
	return truncate(s, maxBytes, MaxScalarValues)
}

func truncate(s string, maxBytes, maxScalars int) string {
	bytes, scalars, end := 0, 0, 0
	for i, r := range s {
		size := utf8.RuneLen(r)
		if bytes+size > maxBytes || scalars == maxScalars {
			break
		}
		bytes += size
		scalars++
		end = i + size
	}
	return strings.TrimRight(s[:end], "-")
}

// latinASCII spells the Latin letters that have no ASCII base letter of
// their own. shared/slug-cases.json pins this table for Go and TypeScript.
var latinASCII = map[rune]string{
	'ß': "ss", 'ẞ': "ss",
	'æ': "ae", 'Æ': "ae",
	'œ': "oe", 'Œ': "oe",
	'ø': "o", 'Ø': "o",
	'ł': "l", 'Ł': "l",
	'đ': "d", 'Đ': "d",
	'ð': "d", 'Ð': "d",
	'þ': "th", 'Þ': "th",
	'ħ': "h", 'Ħ': "h",
	'ŋ': "n", 'Ŋ': "n",
	'ı': "i",
}

// overlongMarks is dropped from a title. Past 30 marks Go and JavaScript order
// them differently, so the title is first decomposed rune by rune, which orders
// nothing, and normalised as a whole only once the long runs are gone.
var overlongMarks = regexp.MustCompile(fmt.Sprintf(`\p{M}{%d,}`, maxCombiningRun+1))

// FromTitle derives a slug from a title. Latin accents are dropped with their
// combining marks, Latin letters without an ASCII base are spelled out or kept,
// and letters of other scripts and their combining marks are kept. Everything
// outside the slug grammar becomes a dash.
func FromTitle(title string) string {
	if !utf8.ValidString(title) {
		return ""
	}
	var out []rune
	keepMark := false
	var decomposed strings.Builder
	for _, r := range title {
		// An invisible letter or mark goes without a trace; a format character
		// such as a joiner stays a break between words.
		if ignorable(r) && (unicode.IsLetter(r) || unicode.Is(unicode.M, r)) {
			continue
		}
		decomposed.WriteString(norm.NFD.String(string(r)))
	}
	for _, r := range norm.NFD.String(overlongMarks.ReplaceAllString(decomposed.String(), "")) {
		if spelling, ok := latinASCII[r]; ok {
			for _, spelled := range spelling {
				out = append(out, spelled)
			}
			keepMark = false
			continue
		}
		switch {
		case unicode.IsLetter(r):
			out = append(out, r)
			keepMark = !unicode.Is(unicode.Latin, r)
		case unicode.Is(unicode.Nd, r):
			out = append(out, r)
			keepMark = true
		case unicode.Is(unicode.M, r):
			if keepMark {
				out = append(out, r)
			}
		default:
			if len(out) > 0 && out[len(out)-1] != '-' {
				out = append(out, '-')
			}
			keepMark = false
		}
	}
	slug := strings.Trim(string(out), "-")
	slug = norm.NFC.String(lower.String(norm.NFC.String(slug)))
	slug = Truncate(slug)
	if canonical, err := Canonical(slug); err == nil {
		return canonical
	}
	return ""
}
