package terms

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"gocms/api/internal/content"
)

func TestTermSEOIsLimitedAsStored(t *testing.T) {
	sized := func(n int) string { return `{"x":"` + strings.Repeat("a", n-len(`{"x":""}`)) + `"}` }
	for name, tc := range map[string]struct {
		seo     string
		refused bool
	}{
		"at the limit":      {sized(64 << 10), false},
		"over the limit":    {sized(64<<10 + 1), true},
		"numbers that grow": {`{"x":[1e-16383,1e-16383,1e-16383,1e-16383,1e-16383]}`, true},
	} {
		t.Run(name, func(t *testing.T) {
			in := Input{Taxonomy: "tag", Slug: "a", Lang: "en", Name: "A", SEO: json.RawMessage(tc.seo)}
			err := in.validate(content.DeclaredModel())
			var invalid ValidationError
			if tc.refused && (!errors.As(err, &invalid) || invalid.Field != "seo" || !strings.Contains(invalid.Msg, "64 KiB")) {
				t.Fatalf("validate = %v, want the seo size refusal", err)
			}
			if !tc.refused && err != nil {
				t.Fatalf("validate = %v, want nil", err)
			}
		})
	}
}
