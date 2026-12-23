package content

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestSEOIsLimitedAsStored(t *testing.T) {
	sized := func(n int) string { return `{"x":"` + strings.Repeat("a", n-len(`{"x":""}`)) + `"}` }
	for name, tc := range map[string]struct {
		seo     string
		refused bool
	}{
		"at the limit":         {sized(64 << 10), false},
		"over the limit":       {sized(64<<10 + 1), true},
		"numbers that grow":    {`{"x":[1e-16383,1e-16383,1e-16383,1e-16383,1e-16383]}`, true},
		"not an object, large": {`[` + sized(64<<10) + `]`, true},
	} {
		t.Run(name, func(t *testing.T) {
			in := Input{Type: "post", Slug: "a", Lang: "en", Title: "A", SEO: json.RawMessage(tc.seo)}
			err := in.Validate()
			var invalid ValidationError
			if tc.refused && (!errors.As(err, &invalid) || invalid.Field != "seo" || !strings.Contains(invalid.Msg, "64 KiB")) {
				t.Fatalf("Validate = %v, want the seo size refusal", err)
			}
			if !tc.refused && err != nil {
				t.Fatalf("Validate = %v, want nil", err)
			}
		})
	}
}

func TestCheckedSEOKeepsOtherValuesAsStored(t *testing.T) {
	got := string(CheckedSEO(json.RawMessage(`{"canonical":"//invalid.example","external_id":9007199254740993,"nested":{"n":1.10}}`)))
	if want := `{"external_id":9007199254740993,"nested":{"n":1.10}}`; got != want {
		t.Errorf("CheckedSEO = %s, want %s", got, want)
	}
}
