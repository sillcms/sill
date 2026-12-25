package exports

import (
	"net/url"
	"strings"
	"testing"
	"unicode"

	"golang.org/x/net/html"

	"gocms/api/internal/content"
)

func FuzzBodyHTMLSafeOutput(f *testing.F) {
	for _, seed := range []string{
		`[]`,
		`[{"_type":"block","children":[{"_type":"span","text":"<script>alert(1)</script>","marks":["l1"]}],"markDefs":[{"_key":"l1","_type":"link","href":"/docs/"}]}]`,
		`[{"_type":"button","text":"Go","href":"https://example.test/"}]`,
		`[{"_type":"button","text":"Call","href":"tel:+15550100"}]`,
		`[{"_type":"image","src":"/media/2026/01/a.jpg","alt":"alt\",\" width=\"10","width":10,"height":10}]`,
		`[{"_type":"gallery","images":[{"src":"/media/a.jpg","alt":"A","width":10,"height":10,"caption":"<b>cap</b>"}],"caption":"Gallery"}]`,
		`[{"_type":"video","url":"https://video.example/embed/1","caption":"<script>x</script>"}]`,
		`[{"_type":"table","rows":[{"cells":["<script>","x"]}],"headerRow":true}]`,
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		in := content.Input{
			Type:  "post",
			Slug:  "fuzz",
			Lang:  "en",
			Title: "Fuzz",
			Body:  append([]byte(nil), raw...),
		}
		if err := in.Validate(); err != nil {
			return
		}
		out := bodyHTML(in.Body, "https://site.example")
		if strings.Contains(strings.ToLower(out), "<script") {
			t.Fatalf("rendered HTML contains script markup: %q", out)
		}
		doc, err := html.Parse(strings.NewReader(out))
		if err != nil {
			t.Fatalf("rendered HTML does not parse: %v", err)
		}
		fuzzCheckRenderedNode(t, doc)
	})
}

func fuzzCheckRenderedNode(t *testing.T, n *html.Node) {
	t.Helper()
	if n.Type == html.ElementNode {
		switch n.Data {
		case "script", "iframe", "object", "embed", "form":
			t.Fatalf("rendered active element <%s>", n.Data)
		}
		for _, attr := range n.Attr {
			key := strings.ToLower(attr.Key)
			if strings.HasPrefix(key, "on") {
				t.Fatalf("rendered event handler attribute %s=%q", attr.Key, attr.Val)
			}
			switch key {
			case "href":
				if !fuzzRenderedSafeHref(attr.Val) {
					t.Fatalf("rendered unsafe href %q", attr.Val)
				}
			case "src":
				if !strings.HasPrefix(attr.Val, "https://site.example/media/") || strings.ContainsAny(attr.Val, "?#%\\") {
					t.Fatalf("rendered unsafe image src %q", attr.Val)
				}
			}
		}
	}
	for child := n.FirstChild; child != nil; child = child.NextSibling {
		fuzzCheckRenderedNode(t, child)
	}
}

func fuzzRenderedSafeHref(href string) bool {
	if href == "#" {
		return true
	}
	if strings.ContainsFunc(href, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) {
		return false
	}
	// Browsers read a backslash as a slash.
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
	if !strings.HasPrefix(lower, "http:") && !strings.HasPrefix(lower, "https:") {
		return false
	}
	_, err := url.Parse(href)
	return err == nil
}
