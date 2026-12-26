// Package themes knows the site's themes and what an administrator can set for
// each. Themes are code in web/src/themes; themes.json is made from it, and
// web/src/themes/catalog.test.ts fails while the two differ.
package themes

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Fallback is the theme a site gets when the chosen one is not in this version.
const Fallback = "starter"

// The kinds of value an option takes.
const (
	Color = "color"
	Image = "image"
	Text  = "text"
)

// minContrast is what WCAG 2 level AA asks of text.
const minContrast = 4.5

// Theme is one theme of the site.
type Theme struct {
	Key         string   `json:"key"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Colors      Colors   `json:"-"`
	Options     []Option `json:"options"`
}

// Colors are the light-mode colours a chosen accent is read on, and the text
// colour that is read on the accent.
type Colors struct {
	Background string `json:"background"`
	Surface    string `json:"surface"`
	OnAccent   string `json:"on_accent"`
}

// Option is one value an administrator can set. Default is the theme's own
// colour, for a Color option only; MaxLength is set for a Text option only.
type Option struct {
	Key         string `json:"key"`
	Type        string `json:"type"`
	Label       string `json:"label"`
	Description string `json:"description"`
	Default     string `json:"default,omitempty"`
	MaxLength   int    `json:"max_length,omitempty"`
}

// ValidationError is safe to show to API callers.
type ValidationError struct {
	Msg   string
	Field string
}

func (e ValidationError) Error() string { return e.Msg }

// ValidationField names the option the message is about.
func (e ValidationError) ValidationField() string { return e.Field }

//go:embed themes.json
var catalogJSON []byte

var catalog = mustParse(catalogJSON)

var hexColor = regexp.MustCompile(`^#[0-9a-f]{6}$`)

func mustParse(raw []byte) []Theme {
	var in []struct {
		Theme
		Colors Colors `json:"colors"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		panic(fmt.Sprintf("themes.json: %v", err))
	}
	out := make([]Theme, len(in))
	for i, t := range in {
		out[i] = t.Theme
		out[i].Colors = t.Colors
	}
	return out
}

// All returns every theme, in the order the site's code lists them.
func All() []Theme { return slices.Clone(catalog) }

// Find returns the theme with this key.
func Find(key string) (Theme, bool) {
	i := slices.IndexFunc(catalog, func(t Theme) bool { return t.Key == key })
	if i < 0 {
		return Theme{}, false
	}
	return catalog[i], true
}

// Option returns the theme's option with this key.
func (t Theme) Option(key string) (Option, bool) {
	i := slices.IndexFunc(t.Options, func(o Option) bool { return o.Key == key })
	if i < 0 {
		return Option{}, false
	}
	return t.Options[i], true
}

// Normalize returns the value an option stores for what the caller sent, ""
// for no value. An Image value is returned as it is: only the media library
// knows whether it names an image. It fails with a ValidationError.
func (t Theme) Normalize(key, value string) (string, error) {
	o, ok := t.Option(key)
	if !ok {
		return "", ValidationError{Msg: fmt.Sprintf("the theme %s has no option %q", t.Name, key), Field: key}
	}
	value = strings.TrimSpace(value)
	switch o.Type {
	case Color:
		return t.accent(o, strings.ToLower(value))
	case Text:
		value = strings.ReplaceAll(value, "\r\n", "\n")
		if !utf8.ValidString(value) || utf8.RuneCountInString(value) > o.MaxLength {
			return "", ValidationError{Msg: fmt.Sprintf("%s must be at most %d characters", o.Label, o.MaxLength), Field: key}
		}
		if strings.IndexFunc(value, func(r rune) bool { return unicode.IsControl(r) && r != '\n' }) >= 0 {
			return "", ValidationError{Msg: o.Label + " must not contain control characters other than line breaks", Field: key}
		}
	}
	return value, nil
}

func (t Theme) accent(o Option, value string) (string, error) {
	if value == "" {
		return "", nil
	}
	if !hexColor.MatchString(value) {
		return "", ValidationError{Msg: o.Label + " must be a hex colour such as #0057b8", Field: o.Key}
	}
	for _, pair := range []struct{ what, color string }{
		{"as text on the theme's background", t.Colors.Background},
		{"as text on the theme's cards and footer", t.Colors.Surface},
		{"behind the theme's button text", t.Colors.OnAccent},
	} {
		if ratio := contrast(value, pair.color); ratio < minContrast {
			// Rounded down, so a ratio just under the limit is not shown as the limit.
			return "", ValidationError{Msg: fmt.Sprintf("%s is hard to read %s (%s): the contrast is %.1f to 1 and needs at least %.1f to 1. Choose a darker colour.",
				value, pair.what, pair.color, math.Floor(ratio*10)/10, minContrast), Field: o.Key}
		}
	}
	return value, nil
}

// contrast is the WCAG 2 contrast ratio of two #rrggbb colours, as
// contrastRatio in web/src/lib/theme.ts computes it.
func contrast(a, b string) float64 {
	high, low := luminance(a), luminance(b)
	if high < low {
		high, low = low, high
	}
	return (high + 0.05) / (low + 0.05)
}

func luminance(hex string) float64 {
	rgb, _ := strconv.ParseUint(strings.TrimPrefix(hex, "#"), 16, 32)
	linear := func(shift uint) float64 {
		c := float64(rgb>>shift&0xff) / 255
		if c <= 0.04045 {
			return c / 12.92
		}
		return math.Pow((c+0.055)/1.055, 2.4)
	}
	return 0.2126*linear(16) + 0.7152*linear(8) + 0.0722*linear(0)
}
