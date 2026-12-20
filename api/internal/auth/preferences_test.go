package auth

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestDecodePreferences(t *testing.T) {
	sections := func(n int) string {
		s := make([]HomeSection, n)
		for i := range s {
			s[i] = HomeSection{ID: fmt.Sprintf("s%d", i), Visible: true}
		}
		raw, err := json.Marshal(Preferences{HomeSections: s})
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	tests := []struct {
		name, body, field string
	}{
		{"empty object", `{}`, ""},
		{"locale with region", `{"admin_locale":"pt-BR"}`, ""},
		{"focus mode on", `{"editor_focus_mode":true}`, ""},
		{"fifty sections", sections(50), ""},
		{"fifty-one sections", sections(51), "home_sections"},
		{"locale too long", `{"admin_locale":"` + strings.Repeat("a", 36) + `"}`, "admin_locale"},
		{"upper-case language", `{"admin_locale":"HE"}`, "admin_locale"},
		{"empty section id", `{"home_sections":[{"id":"","visible":true}]}`, "home_sections"},
		{"unknown section key", `{"home_sections":[{"id":"drafts","hidden":true}]}`, "hidden"},
		{"trailing value", `{} {}`, "-"},
		{"null body", `null`, "-"},
		{"null locale", `{"admin_locale":null}`, "admin_locale"},
		{"null sections", `{"home_sections":null}`, "home_sections"},
		{"null focus mode", `{"editor_focus_mode":null}`, "editor_focus_mode"},
		{"missing visible", `{"home_sections":[{"id":"drafts"}]}`, "home_sections"},
		{"null visible", `{"home_sections":[{"id":"drafts","visible":null}]}`, "home_sections"},
		{"null id", `{"home_sections":[{"id":null,"visible":true}]}`, "home_sections"},
		{"null section", `{"home_sections":[null]}`, "home_sections"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, err := DecodePreferences(strings.NewReader(tt.body))
			if tt.field == "" {
				if err != nil {
					t.Fatalf("err = %v, want nil", err)
				}
				if p.HomeSections == nil {
					t.Fatal("HomeSections is nil, want an empty slice")
				}
				return
			}
			var ve ValidationError
			if !errors.As(err, &ve) {
				t.Fatalf("err = %v, want a ValidationError", err)
			}
			if tt.field != "-" && ve.Field != tt.field {
				t.Fatalf("field = %q, want %q", ve.Field, tt.field)
			}
		})
	}
}
