// Package slug canonicalises and validates publication addresses.
package slug

import (
	"errors"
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
)

var ErrInvalid = errors.New("invalid slug")

var lower = cases.Lower(language.Und)

// Canonical returns the stored spelling of s: NFC, Unicode default lowercase,
// NFC. It reports ErrInvalid when the result is not parts of Unicode letters,
// decimal digits and combining marks joined by single dashes, or is over one
// of the length limits.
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
	_, err := Canonical(s)
	return err == nil
}

func valid(s string) bool {
	if s == "" || utf8.RuneCountInString(s) > MaxScalarValues || len(s) > MaxBytes || len(Encode(s)) > MaxEncodedBytes {
		return false
	}
	for _, part := range strings.Split(s, "-") {
		if part == "" {
			return false
		}
		for i, r := range part {
			allowed := unicode.IsLetter(r) || unicode.Is(unicode.Nd, r) || i > 0 && unicode.Is(unicode.M, r)
			if !allowed {
				return false
			}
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

// FromTitle derives a slug from a title. Latin accents are dropped with their
// combining marks; letters of other scripts and their combining marks are
// kept. Everything outside the slug grammar becomes a dash.
func FromTitle(title string) string {
	if !utf8.ValidString(title) {
		return ""
	}
	var out []rune
	keepMark := false
	for _, r := range norm.NFD.String(title) {
		switch {
		case unicode.IsLetter(r):
			keep := r <= 'z' && r >= 'a' || r <= 'Z' && r >= 'A' || !unicode.Is(unicode.Latin, r)
			if keep {
				out = append(out, r)
			}
			keepMark = keep && !unicode.Is(unicode.Latin, r)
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
