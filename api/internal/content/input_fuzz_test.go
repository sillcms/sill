package content

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func FuzzEntryInputValidate(f *testing.F) {
	for _, seed := range []string{
		`{"type":"post","slug":"hello-world","lang":"en","title":"Hello","body":[],"seo":{}}`,
		`{"type":"page","slug":"home","lang":"en","title":"Home","body":[{"_type":"divider"}],"seo":{"canonical":"/","og_image":"https://example.test/image.png"}}`,
		`{"type":"post","slug":"../x","lang":"en","title":"Bad","body":"not json","seo":{"canonical":"javascript:alert(1)"}}`,
		`{"type":"post","slug":"x","lang":"","title":"","body":null,"seo":null}`,
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		var in Input
		if err := json.Unmarshal([]byte(raw), &in); err != nil {
			return
		}
		if err := in.Validate(); err != nil {
			return
		}

		body := append(json.RawMessage(nil), in.Body...)
		seo := append(json.RawMessage(nil), in.SEO...)
		if err := in.Validate(); err != nil {
			t.Fatalf("accepted input failed validation again: %v", err)
		}
		if !bytes.Equal(in.Body, body) || !bytes.Equal(in.SEO, seo) {
			t.Fatalf("validation is not stable: body %s then %s, seo %s then %s", body, in.Body, seo, in.SEO)
		}
		if !fuzzValidSlug(in.Slug) {
			t.Fatalf("accepted invalid slug %q", in.Slug)
		}

		var seoFields map[string]json.RawMessage
		if err := json.Unmarshal(in.SEO, &seoFields); err != nil {
			t.Fatalf("accepted SEO does not decode: %v", err)
		}
		for key, raw := range seoFields {
			if !strings.EqualFold(key, "canonical") && !strings.EqualFold(key, "og_image") {
				continue
			}
			var value any
			if err := json.Unmarshal(raw, &value); err != nil {
				t.Fatalf("accepted SEO %q does not decode: %v", key, err)
			}
			target, ok := value.(string)
			if !ok {
				t.Fatalf("accepted non-string SEO %q: %v", key, value)
			}
			if !fuzzBrowserSafeTarget(target) {
				t.Fatalf("accepted unsafe SEO %q target %q", key, target)
			}
		}
	})
}

func fuzzValidSlug(slug string) bool {
	if len(slug) == 0 || len(slug) > 200 || slug[0] == '-' || slug[len(slug)-1] == '-' {
		return false
	}
	dash := false
	for i := 0; i < len(slug); i++ {
		c := slug[i]
		switch {
		case c >= 'a' && c <= 'z' || c >= '0' && c <= '9':
			dash = false
		case c == '-' && !dash:
			dash = true
		default:
			return false
		}
	}
	return true
}
