package gutenberg_test

import (
	"reflect"
	"strings"
	"testing"

	"gocms/api/internal/content"
	"gocms/api/internal/gutenberg"
)

// Content the converter cannot represent without losing or exposing
// something stays as imported HTML: unsafe or unsupported link targets,
// linked images, captions with links, and markup a container holds outside
// its inner blocks.
func TestConvertKeepsLossyMarkupAsHTML(t *testing.T) {
	deep := strings.Repeat("<div>", 600) + "Deep text" + strings.Repeat("</div>", 600)
	tests := []struct {
		name     string
		in       string
		fallback string
	}{
		{"javascript link", `<!-- wp:paragraph --><p><a href="javascript:alert(1)">click</a></p><!-- /wp:paragraph -->`, "core/paragraph"},
		{"javascript link with spaces and case", `<!-- wp:paragraph --><p><a href=" JaVaScRiPt:alert(1)">click</a></p><!-- /wp:paragraph -->`, "core/paragraph"},
		{"data link", `<!-- wp:paragraph --><p><a href="data:text/html;base64,PHNjcmlwdD4=">x</a></p><!-- /wp:paragraph -->`, "core/paragraph"},
		{"vbscript link in a list", `<!-- wp:list --><ul><li><a href="vbscript:msgbox">x</a></li></ul><!-- /wp:list -->`, "core/list"},
		{"protocol-relative link", `<!-- wp:paragraph --><p><a href="//evil.example/">x</a></p><!-- /wp:paragraph -->`, "core/paragraph"},
		{"javascript link in classic HTML", `<p>Hi <a href="javascript:alert(1)">there</a></p>`, "core/freeform"},
		{"image with a custom link", `<!-- wp:image {"id":4,"linkDestination":"custom"} --><figure class="wp-block-image"><a href="https://example.com"><img src="https://old.example/a.jpg" alt=""/></a></figure><!-- /wp:image -->`, "core/image"},
		{"classic image with a custom link", `<p><a href="https://example.com/shop"><img src="https://old.example/a.jpg" alt=""></a></p>`, "core/freeform"},
		{"caption with a link", `<!-- wp:image --><figure class="wp-block-image"><img src="https://old.example/a.jpg" alt=""/><figcaption>Photo by <a href="https://example.com/credit">Ann</a> in <em>June</em></figcaption></figure><!-- /wp:image -->`, "core/image"},
		{"gallery image with a custom link", `<!-- wp:gallery {"linkTo":"none"} --><figure class="wp-block-gallery"><!-- wp:image {"id":1,"linkDestination":"custom"} --><figure class="wp-block-image"><a href="https://example.com"><img src="https://old.example/a.jpg" alt="" class="wp-image-1"/></a></figure><!-- /wp:image --></figure><!-- /wp:gallery -->`, "core/gallery"},
		{"gallery caption with a link", `<!-- wp:gallery --><figure class="wp-block-gallery"><!-- wp:image {"id":1} --><figure class="wp-block-image"><img src="https://old.example/a.jpg" alt="" class="wp-image-1"/></figure><!-- /wp:image --><figcaption class="blocks-gallery-caption">By <a href="https://example.com">Ann</a></figcaption></figure><!-- /wp:gallery -->`, "core/gallery"},
		{"embed caption with a link", `<!-- wp:embed {"url":"https://youtu.be/abc","type":"video","providerNameSlug":"youtube"} --><figure class="wp-block-embed"><div class="wp-block-embed__wrapper">https://youtu.be/abc</div><figcaption>See <a href="https://example.com">more</a></figcaption></figure><!-- /wp:embed -->`, "core/embed"},
		{"media and text with a custom image link", `<!-- wp:media-text {"mediaId":3,"mediaType":"image","linkDestination":"custom"} --><div class="wp-block-media-text"><figure class="wp-block-media-text__media"><a href="https://example.com"><img src="https://old.example/m.jpg" alt=""/></a></figure><div class="wp-block-media-text__content"><!-- wp:paragraph --><p>Hi</p><!-- /wp:paragraph --></div></div><!-- /wp:media-text -->`, "core/media-text"},
		{"group with loose text and no inner blocks", `<!-- wp:group --><div class="wp-block-group"><p>Loose text</p></div><!-- /wp:group -->`, "core/group"},
		{"columns with markup but no inner blocks", `<!-- wp:columns --><div class="wp-block-columns"><div class="wp-block-column"><p>Left</p></div></div><!-- /wp:columns -->`, "core/columns"},
		{"plugin container with static text around inner blocks", `<!-- wp:acme/box --><div>Important static text<!-- wp:paragraph --><p>Inside</p><!-- /wp:paragraph --> tail</div><!-- /wp:acme/box -->`, "acme/box"},
		{"quote with loose text beside inner blocks", `<!-- wp:quote --><blockquote class="wp-block-quote">Loose<!-- wp:paragraph --><p>Inner</p><!-- /wp:paragraph --></blockquote><!-- /wp:quote -->`, "core/quote"},
		{"markup nested past the parser's limit", deep, "core/freeform"},
		{"deep markup in a block", `<!-- wp:paragraph -->` + deep + `<!-- /wp:paragraph -->`, "core/paragraph"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res := gutenberg.Convert(tt.in, gutenberg.Options{})
			want := []gutenberg.Count{{Name: tt.fallback, Count: 1}}
			if !reflect.DeepEqual(res.Fallbacks, want) {
				t.Errorf("Fallbacks = %+v, want %+v\nbody: %s", res.Fallbacks, want, res.Body)
			}
			if n := content.ImportedHTMLCount(res.Body); n != 1 {
				t.Errorf("ImportedHTMLCount = %d, want 1\nbody: %s", n, res.Body)
			}
			if strings.Count(string(res.Body), `"_type":"`) != strings.Count(string(res.Body), `"_type":"importedHtml"`) {
				t.Errorf("body converted part of the block, want it all kept as HTML: %s", res.Body)
			}
		})
	}
}

// Links Sill can serve convert, and a link to an image's own file is dropped
// without a fallback because nothing is lost.
func TestConvertKeepsSafeLinks(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"https", `<!-- wp:paragraph --><p><a href="https://example.com/a">x</a></p><!-- /wp:paragraph -->`, `"href":"https://example.com/a"`},
		{"site path", `<!-- wp:paragraph --><p><a href="/about/">x</a></p><!-- /wp:paragraph -->`, `"href":"/about/"`},
		{"mailto", `<!-- wp:paragraph --><p><a href="mailto:ann@example.com">x</a></p><!-- /wp:paragraph -->`, `"href":"mailto:ann@example.com"`},
		{"tel", `<!-- wp:paragraph --><p><a href="tel:+15550100">x</a></p><!-- /wp:paragraph -->`, `"href":"tel:+15550100"`},
		{"phone button", `<!-- wp:button --><div class="wp-block-button"><a class="wp-block-button__link wp-element-button" href="tel:+15550100">Call us</a></div><!-- /wp:button -->`, `"href":"tel:+15550100"`},
		{"classic image linked to its file", `<p><a href="https://old.example/a.jpg"><img src="https://old.example/a-300x200.jpg" alt=""></a></p>`, `"_type":"image"`},
		{"gallery linked to media files", `<!-- wp:gallery {"linkTo":"media"} --><figure class="wp-block-gallery"><!-- wp:image {"id":1,"linkDestination":"media"} --><figure class="wp-block-image"><a href="https://old.example/a"><img src="https://old.example/a.jpg" alt="" class="wp-image-1"/></a></figure><!-- /wp:image --></figure><!-- /wp:gallery -->`, `"_type":"gallery"`},
		{"image linked to its attachment page by ID", `<p><a href="https://old.example/?attachment_id=4"><img class="wp-image-4" src="https://old.example/a.jpg" alt=""></a></p>`, `"_type":"image"`},
		{"image block linked to its scaled file", `<!-- wp:image {"id":4} --><figure class="wp-block-image"><a href="https://old.example/a-scaled.jpg"><img src="https://old.example/a-1024x768.jpg" alt="" class="wp-image-4"/></a></figure><!-- /wp:image -->`, `"_type":"image"`},
		{"quote citation with a link", `<!-- wp:quote --><blockquote class="wp-block-quote"><!-- wp:paragraph --><p>Words</p><!-- /wp:paragraph --><cite>By <a href="https://example.com/source">Source</a></cite></blockquote><!-- /wp:quote -->`, `"href":"https://example.com/source"`},
		{"modern cover", `<!-- wp:cover {"url":"https://old.example/bg.jpg","id":7} --><div class="wp-block-cover"><span aria-hidden="true" class="wp-block-cover__background has-background-dim"></span><img class="wp-block-cover__image-background wp-image-7" alt="" src="https://old.example/bg.jpg" data-object-fit="cover"/><div class="wp-block-cover__inner-container"><!-- wp:paragraph --><p>Hi</p><!-- /wp:paragraph --></div></div><!-- /wp:cover -->`, `"src":"https://old.example/bg.jpg"`},
		{"empty group", `<!-- wp:group --><div class="wp-block-group"></div><!-- /wp:group -->`, `[]`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res := gutenberg.Convert(tt.in, gutenberg.Options{})
			if res.NeedsReview() {
				t.Errorf("Fallbacks = %+v, want none\nbody: %s", res.Fallbacks, res.Body)
			}
			if !strings.Contains(string(res.Body), tt.want) {
				t.Errorf("body = %s, want it to hold %s", res.Body, tt.want)
			}
		})
	}
}
