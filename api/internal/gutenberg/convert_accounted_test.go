package gutenberg_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"gocms/api/internal/gutenberg"
)

// A block converts only when its output accounts for everything in its
// markup. Each case is content a converter used to drop silently; the body
// must still hold every word, link and image source of the input, either
// converted or inside the block kept as imported HTML. fallback, when set,
// names the block that must be listed for review.
func TestConvertAccountsForAllMarkup(t *testing.T) {
	tests := []struct {
		name     string
		in       string
		fallback string
		// keep is extra text the body must hold, such as a dynamic block's
		// delimiter.
		keep string
	}{
		// Review round 2, finding 1: custom links that end in an image extension.
		{"custom image link to another image file", `<!-- wp:image {"linkDestination":"custom"} --><figure><a href="https://example.com/coupon.jpg"><img src="https://old.example/a.jpg" alt=""></a></figure><!-- /wp:image -->`, "core/image", ""},
		{"classic image linked to a different image", `<p><a href="https://example.com/coupon.jpg"><img src="https://old.example/a.jpg" alt=""></a></p>`, "core/freeform", ""},
		{"attachment link for another image", `<p><a href="https://old.example/?attachment_id=9"><img class="wp-image-4" src="https://old.example/a.jpg" alt=""></a></p>`, "core/freeform", ""},
		{"media-text custom link to an image file", `<!-- wp:media-text {"mediaId":3,"linkDestination":"custom"} --><div class="wp-block-media-text"><figure class="wp-block-media-text__media"><a href="https://example.com/coupon.png"><img src="https://old.example/m.jpg" alt=""/></a></figure><div class="wp-block-media-text__content"><!-- wp:paragraph --><p>Hi</p><!-- /wp:paragraph --></div></div><!-- /wp:media-text -->`, "core/media-text", ""},
		{"gallery image custom link to an image file", `<!-- wp:gallery --><figure class="wp-block-gallery"><!-- wp:image {"id":1,"linkDestination":"custom"} --><figure class="wp-block-image"><a href="https://example.com/coupon.jpg"><img src="https://old.example/a.jpg" alt="" class="wp-image-1"/></a></figure><!-- /wp:image --></figure><!-- /wp:gallery -->`, "core/gallery", ""},

		// Finding 2: an <img> with no usable src.
		{"classic image with only srcset", `<p><img srcset="https://old.example/a.jpg 1x" alt="A"></p>`, "core/freeform", "a.jpg"},
		{"image block with only srcset", `<!-- wp:image --><figure class="wp-block-image"><img srcset="https://old.example/a.jpg 1x" alt="A"/></figure><!-- /wp:image -->`, "core/image", "a.jpg"},
		{"lazy-loaded data-src image", `<!-- wp:image --><figure class="wp-block-image"><img data-src="https://old.example/a.jpg" alt="A"/></figure><!-- /wp:image -->`, "core/image", "a.jpg"},
		{"blank src", `<!-- wp:image --><figure class="wp-block-image"><img src=" " alt="A"/></figure><!-- /wp:image -->`, "core/image", ""},
		{"gallery image with only data-src", `<!-- wp:gallery --><figure class="wp-block-gallery"><!-- wp:image {"id":1} --><figure class="wp-block-image"><img data-src="https://old.example/a.jpg" alt="" class="wp-image-1"/></figure><!-- /wp:image --></figure><!-- /wp:gallery -->`, "core/gallery", "a.jpg"},
		{"media-text image with only srcset", `<!-- wp:media-text --><div class="wp-block-media-text"><figure class="wp-block-media-text__media"><img srcset="https://old.example/m.jpg 1x" alt=""/></figure><div class="wp-block-media-text__content"><!-- wp:paragraph --><p>Hi</p><!-- /wp:paragraph --></div></div><!-- /wp:media-text -->`, "core/media-text", "m.jpg"},

		// Finding 3: specialized converters and markup they did not read.
		{"quote citation with a link", `<!-- wp:quote --><blockquote class="wp-block-quote"><!-- wp:paragraph --><p>Words</p><!-- /wp:paragraph --><cite><a href="https://example.com/source">Source</a></cite></blockquote><!-- /wp:quote -->`, "", ""},
		{"quote with loose text beside its citation", `<!-- wp:quote --><blockquote class="wp-block-quote"><!-- wp:paragraph --><p>Words</p><!-- /wp:paragraph -->Loose<cite>Ann</cite></blockquote><!-- /wp:quote -->`, "core/quote", ""},
		{"old cover text with a link", `<!-- wp:cover {"url":"https://old.example/bg.jpg"} --><div class="wp-block-cover-image"><p class="wp-block-cover-image-text">Hello <a href="https://example.com">link</a></p></div><!-- /wp:cover -->`, "core/cover", ""},
		{"old cover with loose text outside its paragraph", `<!-- wp:cover --><div class="wp-block-cover-image">Loose<p>Hello</p></div><!-- /wp:cover -->`, "core/cover", ""},
		{"cover with loose text beside inner blocks", `<!-- wp:cover {"url":"https://old.example/bg.jpg"} --><div class="wp-block-cover"><img class="wp-block-cover__image-background" src="https://old.example/bg.jpg" alt=""/>Loose<div class="wp-block-cover__inner-container"><!-- wp:paragraph --><p>Hi</p><!-- /wp:paragraph --></div></div><!-- /wp:cover -->`, "core/cover", ""},
		{"gallery with loose text", `<!-- wp:gallery --><figure class="wp-block-gallery">Loose text<!-- wp:image {"id":1} --><figure class="wp-block-image"><img src="https://old.example/a.jpg" alt="" class="wp-image-1"/></figure><!-- /wp:image --></figure><!-- /wp:gallery -->`, "core/gallery", ""},
		{"gallery with an iframe", `<!-- wp:gallery --><figure class="wp-block-gallery"><!-- wp:image {"id":1} --><figure class="wp-block-image"><img src="https://old.example/a.jpg" alt="" class="wp-image-1"/></figure><!-- /wp:image --><iframe src="https://example.com/x"></iframe></figure><!-- /wp:gallery -->`, "core/gallery", "example.com/x"},
		{"gallery caption with a link", `<!-- wp:gallery --><figure class="wp-block-gallery"><!-- wp:image {"id":1} --><figure class="wp-block-image"><img src="https://old.example/a.jpg" alt="" class="wp-image-1"/></figure><!-- /wp:image --><figcaption class="blocks-gallery-caption">By <a href="https://example.com/ann">Ann</a></figcaption></figure><!-- /wp:gallery -->`, "core/gallery", ""},
		{"button with text around the link", `<!-- wp:button --><div class="wp-block-button">Before <a class="wp-block-button__link" href="/x">Go</a> after</div><!-- /wp:button -->`, "core/button", ""},
		{"button holding an image", `<!-- wp:button --><div class="wp-block-button"><a class="wp-block-button__link" href="/x"><img src="https://old.example/i.png" alt="">Go</a></div><!-- /wp:button -->`, "core/button", ""},
		{"media-text with loose text", `<!-- wp:media-text {"mediaId":3} --><div class="wp-block-media-text"><figure class="wp-block-media-text__media"><img src="https://old.example/m.jpg" alt=""/></figure>Loose<div class="wp-block-media-text__content"><!-- wp:paragraph --><p>Hi</p><!-- /wp:paragraph --></div></div><!-- /wp:media-text -->`, "core/media-text", ""},
		{"embed with markup beside the URL", `<!-- wp:embed {"url":"https://youtu.be/abc","type":"video","providerNameSlug":"youtube"} --><figure class="wp-block-embed"><div class="wp-block-embed__wrapper">https://youtu.be/abc</div><p>Loose</p></figure><!-- /wp:embed -->`, "core/embed", ""},
		{"paragraph with an iframe", `<!-- wp:paragraph --><p>Hi<iframe src="https://example.com/f"></iframe></p><!-- /wp:paragraph -->`, "core/paragraph", "example.com/f"},
		{"heading with a form field", `<!-- wp:heading --><h2>Hi <input value="x"></h2><!-- /wp:heading -->`, "core/heading", ""},
		{"list with a dynamic inner block", `<!-- wp:list --><ul><!-- wp:list-item --><li>A</li><!-- /wp:list-item --><!-- wp:acme/counter {"n":1} /--></ul><!-- /wp:list -->`, "core/list", `wp:acme/counter {"n":1}`},
		{"table with loose text beside it", `<!-- wp:table --><figure class="wp-block-table"><table><tbody><tr><td>A</td></tr></tbody></table>Loose</figure><!-- /wp:table -->`, "", ""},
		{"code with loose text", `<!-- wp:code --><pre class="wp-block-code"><code>x := 1</code></pre>Loose<!-- /wp:code -->`, "", ""},
		{"separator with loose text", `<!-- wp:separator --><hr class="wp-block-separator"/>Loose<!-- /wp:separator -->`, "", ""},
		{"verse with a link", `<!-- wp:verse --><pre class="wp-block-verse">Roses <a href="https://example.com/r">red</a></pre><!-- /wp:verse -->`, "", ""},
		{"pullquote with loose text", `<!-- wp:pullquote --><figure class="wp-block-pullquote"><blockquote><p>Q</p><cite>C</cite></blockquote>Loose</figure><!-- /wp:pullquote -->`, "", ""},
		{"image with a picture source", `<!-- wp:image --><figure class="wp-block-image"><picture><source srcset="https://old.example/a.webp"><img src="https://old.example/a.jpg" alt=""></picture></figure><!-- /wp:image -->`, "core/image", "a.webp"},
		{"classic paragraph with a video", `<p>Before <video src="https://old.example/v.mp4"></video> after</p>`, "core/freeform", "v.mp4"},

		// Finding 4: a fallback keeps nested dynamic blocks.
		{"group with loose text and a dynamic block", `<!-- wp:group --><div>Loose text<!-- wp:latest-posts {"postsToShow":3} /--></div><!-- /wp:group -->`, "core/group", `<!-- wp:latest-posts {"postsToShow":3} /-->`},
		{"columns fallback keeps nested delimiters", `<!-- wp:columns --><div class="wp-block-columns">Loose<!-- wp:column --><div class="wp-block-column"><!-- wp:archives /--></div><!-- /wp:column --></div><!-- /wp:columns -->`, "core/columns", `<!-- wp:column --><div class="wp-block-column"><!-- wp:archives /--></div><!-- /wp:column -->`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res := gutenberg.Convert(tt.in, gutenberg.Options{})
			body := bodyStrings(t, res.Body)
			for _, want := range sourceInventory(t, tt.in) {
				if !strings.Contains(body, want) {
					t.Errorf("body lost %q\nbody: %s", want, res.Body)
				}
			}
			if tt.keep != "" && !strings.Contains(body, tt.keep) {
				t.Errorf("body lost %q\nbody: %s", tt.keep, res.Body)
			}
			if tt.fallback != "" && !slices.ContainsFunc(res.Fallbacks, func(c gutenberg.Count) bool { return c.Name == tt.fallback }) {
				t.Errorf("Fallbacks = %+v, want %s listed\nbody: %s", res.Fallbacks, tt.fallback, res.Body)
			}
		})
	}
}

// A container kept as HTML lists the dynamic blocks inside it for review too.
func TestFallbackCountsNestedDynamicBlocks(t *testing.T) {
	res := gutenberg.Convert(`<!-- wp:group --><div>Loose text<!-- wp:latest-posts {"postsToShow":3} /--></div><!-- /wp:group -->`, gutenberg.Options{})
	want := []gutenberg.Count{{Name: "core/group", Count: 1}, {Name: "core/latest-posts", Count: 1}}
	if !slices.Equal(res.Fallbacks, want) {
		t.Errorf("Fallbacks = %+v, want %+v", res.Fallbacks, want)
	}
}

// sourceInventory lists the words, link targets and image sources in the
// markup, block delimiters aside.
func sourceInventory(t *testing.T, markup string) []string {
	t.Helper()
	nodes, err := html.ParseFragment(strings.NewReader(markup), &html.Node{Type: html.ElementNode, Data: "body", DataAtom: atom.Body})
	if err != nil {
		t.Fatalf("parse input: %v", err)
	}
	var out []string
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		switch n.Type {
		case html.TextNode:
			out = append(out, strings.Fields(n.Data)...)
		case html.ElementNode:
			for _, a := range n.Attr {
				if a.Key == "href" || (a.Key == "src" && strings.TrimSpace(a.Val) != "") {
					out = append(out, strings.TrimSpace(a.Val))
				}
			}
		}
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			walk(ch)
		}
	}
	for _, n := range nodes {
		walk(n)
	}
	return out
}

// bodyStrings joins every string value in a body, so a word can be found
// whether it was converted or kept inside imported HTML.
func bodyStrings(t *testing.T, body json.RawMessage) string {
	t.Helper()
	var v any
	if err := json.Unmarshal(body, &v); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	var sb strings.Builder
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case string:
			sb.WriteString(x)
			sb.WriteString("\n")
		case []any:
			for _, e := range x {
				walk(e)
			}
		case map[string]any:
			for _, e := range x {
				walk(e)
			}
		}
	}
	walk(v)
	return sb.String()
}
