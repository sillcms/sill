package content

import (
	"bytes"
	"encoding/json"
	"testing"

	"gocms/api/internal/redirects"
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
		if !slugRe.MatchString(in.Slug) || len(in.Slug) > 200 {
			t.Fatalf("accepted invalid slug %q", in.Slug)
		}

		var seoFields struct {
			Canonical string `json:"canonical"`
			OGImage   string `json:"og_image"`
		}
		if err := json.Unmarshal(in.SEO, &seoFields); err != nil {
			t.Fatalf("accepted SEO does not decode: %v", err)
		}
		if seoFields.Canonical != "" && !redirects.ValidTarget(seoFields.Canonical) {
			t.Fatalf("accepted unsafe canonical %q", seoFields.Canonical)
		}
		if seoFields.OGImage != "" && !redirects.ValidTarget(seoFields.OGImage) {
			t.Fatalf("accepted unsafe og_image %q", seoFields.OGImage)
		}
	})
}
