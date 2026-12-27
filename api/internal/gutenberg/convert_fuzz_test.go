package gutenberg

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"unicode"

	"gocms/api/internal/content"
)

func FuzzConvertProducesSafeBlocks(f *testing.F) {
	for _, seed := range []string{
		`<p>Hello <strong>world</strong></p>`,
		`<!-- wp:paragraph --><p>Hello</p><!-- /wp:paragraph -->`,
		`<p><a href="javascript:alert(1)">bad link</a></p>`,
		`<p><a href="https://example.test/">good link</a></p>`,
		`<img src="https://wp.example/image.jpg" alt="A" width="20" height="10">`,
		`<!-- wp:unknown/block {"x":1} --><div><script>alert(1)</script></div><!-- /wp:unknown/block -->`,
		`<!-- wp:list --><ul><li>one<ul><li>two</li></ul></li></ul><!-- /wp:list -->`,
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, input string) {
		if len(input) > 64<<10 {
			return
		}
		res := Convert(input, Options{ResolveImage: func(ref ImageRef) (Media, bool) {
			return Media{Src: "/media/fuzz.jpg", Width: max(ref.Width, 1), Height: max(ref.Height, 1)}, true
		}})
		var blocks []map[string]any
		if err := json.Unmarshal(res.Body, &blocks); err != nil {
			t.Fatalf("converted body is not a block array: %v", err)
		}
		for i, block := range blocks {
			fuzzCheckConvertedValue(t, block, fmt.Sprintf("body[%d]", i))
		}
		if len(blocks) > content.MaxBodyBlocks {
			return
		}
		in := content.Input{Type: "post", Slug: "fuzz", Lang: "en", Title: "Fuzz", Body: append([]byte(nil), res.Body...)}
		if err := in.Validate(); err != nil {
			t.Fatalf("converted body fails content validation: %v; body %s", err, res.Body)
		}
	})
}

func fuzzCheckConvertedValue(t *testing.T, value any, path string) {
	t.Helper()
	switch v := value.(type) {
	case map[string]any:
		if typ, _ := v["_type"].(string); typ == content.ImportedHTMLType {
			html, _ := v["html"].(string)
			if len(html) > content.MaxImportedHTML {
				t.Fatalf("%s imported HTML is %d bytes, cap %d", path, len(html), content.MaxImportedHTML)
			}
			return
		}
		for key, child := range v {
			at := path + "." + key
			switch key {
			case "href":
				if href, ok := child.(string); ok && !fuzzConvertedSafeHref(href) {
					t.Fatalf("%s converted unsafe href %q", at, href)
				}
			case "src":
				if src, ok := child.(string); ok && !fuzzConvertedMediaSrc(src) {
					t.Fatalf("%s converted unsafe image src %q", at, src)
				}
			case "url":
				if raw, ok := child.(string); ok {
					u, err := url.Parse(raw)
					if err != nil || u.Scheme != "https" || u.Host == "" {
						t.Fatalf("%s converted unsafe URL %q", at, raw)
					}
				}
			}
			fuzzCheckConvertedValue(t, child, at)
		}
	case []any:
		for i, child := range v {
			fuzzCheckConvertedValue(t, child, fmt.Sprintf("%s[%d]", path, i))
		}
	}
}

func fuzzConvertedMediaSrc(src string) bool {
	if !strings.HasPrefix(src, "/media/") || strings.ContainsAny(src, "?#%\\") {
		return false
	}
	for _, seg := range strings.Split(src, "/") {
		if seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

func fuzzConvertedSafeHref(href string) bool {
	if strings.ContainsFunc(href, func(r rune) bool { return r == '\\' || unicode.IsControl(r) || unicode.IsSpace(r) }) {
		return false
	}
	if strings.HasPrefix(href, "/") {
		return !strings.HasPrefix(href, "//") && !strings.HasPrefix(href, `/\`)
	}
	lower := strings.ToLower(href)
	if strings.HasPrefix(lower, "mailto:") {
		return len(href) > len("mailto:")
	}
	if strings.HasPrefix(lower, "tel:") {
		return len(href) > len("tel:")
	}
	u, err := url.Parse(href)
	return err == nil && u.Host != "" && (strings.EqualFold(u.Scheme, "http") || strings.EqualFold(u.Scheme, "https"))
}
