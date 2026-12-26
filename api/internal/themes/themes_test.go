package themes

import (
	"errors"
	"math"
	"strings"
	"testing"
)

func TestEveryThemeCanBeUsed(t *testing.T) {
	if _, ok := Find(Fallback); !ok {
		t.Fatalf("the fallback theme %q is not in themes.json", Fallback)
	}
	for _, theme := range All() {
		for name, color := range map[string]string{"background": theme.Colors.Background, "surface": theme.Colors.Surface, "on_accent": theme.Colors.OnAccent} {
			if !hexColor.MatchString(color) {
				t.Errorf("%s: %s = %q, want #rrggbb", theme.Key, name, color)
			}
		}
		for _, o := range theme.Options {
			if o.Type != Color && o.Type != Image && o.Type != Text {
				t.Errorf("%s: option %s has the unknown type %q", theme.Key, o.Key, o.Type)
			}
			if (o.Type == Text) != (o.MaxLength > 0) {
				t.Errorf("%s: option %s of type %s has max_length %d", theme.Key, o.Key, o.Type, o.MaxLength)
			}
		}
	}
}

func TestContrast(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want float64
	}{{"#000000", "#ffffff", 21}, {"#ffffff", "#000000", 21}, {"#777777", "#ffffff", 4.48}, {"#0057b8", "#0057b8", 1}} {
		if got := contrast(tc.a, tc.b); math.Abs(got-tc.want) > 0.01 {
			t.Errorf("contrast(%s, %s) = %.3f, want %.2f", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestNormalize(t *testing.T) {
	business, ok := Find("business")
	if !ok {
		t.Fatal("no business theme")
	}
	for _, tc := range []struct{ name, option, in, want, message string }{
		{"a readable accent", "accent", " #0B6E4F ", "#0b6e4f", ""},
		{"no accent", "accent", "", "", ""},
		{"a colour name", "accent", "red", "", "must be a hex colour"},
		{"a short hex colour", "accent", "#05b", "", "must be a hex colour"},
		{"CSS after the colour", "accent", "#0057b8;}", "", "must be a hex colour"},
		{"too light for the background", "accent", "#ffcc00", "", "as text on the theme's background (#ffffff): the contrast is 1.5 to 1 and needs at least 4.5 to 1"},
		{"readable on white but not on the cards", "accent", "#767676", "", "cards and footer (#eef3f8): the contrast is 4.0 to 1"},
		{"lines of text", "opening_hours", "Mon 9-17\r\nTue 9-17\n", "Mon 9-17\nTue 9-17", ""},
		{"text at the limit", "opening_hours", strings.Repeat("é", 300), strings.Repeat("é", 300), ""},
		{"text over the limit", "opening_hours", strings.Repeat("a", 301), "", "at most 300 characters"},
		{"a control character", "opening_hours", "a\x00b", "", "control characters"},
		{"an option the theme lacks", "sidebar", "x", "", "has no option"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := business.Normalize(tc.option, tc.in)
			if tc.message == "" {
				if err != nil || got != tc.want {
					t.Fatalf("got %q, %v, want %q", got, err, tc.want)
				}
				return
			}
			var invalid ValidationError
			if !errors.As(err, &invalid) || invalid.Field != tc.option || !strings.Contains(invalid.Msg, tc.message) {
				t.Fatalf("got %q, %v, want a message with %q for %s", got, err, tc.message, tc.option)
			}
		})
	}
}
