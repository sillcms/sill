package gutenberg_test

import (
	"encoding/json"
	"slices"
	"testing"

	"gocms/api/internal/gutenberg"
)

// Text that repeats inside a paragraph is matched in document order, so
// ordinary prose whose words overlap across formatting converts.
func TestConvertKeepsProseWithRepeatedText(t *testing.T) {
	tests := []struct{ name, in string }{
		{"linked word holding earlier words", `<!-- wp:paragraph --><p><strong>the</strong> <em>art</em> of <a href="https://example.com">heart</a></p><!-- /wp:paragraph -->`},
		{"emphasis holding earlier words", `<!-- wp:paragraph --><p><strong>the</strong> <em>art</em> of <em>heart</em></p><!-- /wp:paragraph -->`},
		{"short words overlapping", `<!-- wp:paragraph --><p><strong>be</strong> at <a href="https://example.com">eat</a></p><!-- /wp:paragraph -->`},
		{"quote citation", `<!-- wp:quote --><blockquote class="wp-block-quote"><!-- wp:paragraph --><p>Words</p><!-- /wp:paragraph --><cite><strong>the</strong> <em>art</em> of <a href="https://example.com">heart</a></cite></blockquote><!-- /wp:quote -->`},
		{"table caption before its rows", `<!-- wp:table --><figure class="wp-block-table"><table><caption>Cap</caption><tbody><tr><td>Capital</td></tr></tbody></table></figure><!-- /wp:table -->`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res := gutenberg.Convert(tt.in, gutenberg.Options{})
			if res.NeedsReview() {
				t.Errorf("Fallbacks = %+v, want none\nbody: %s", res.Fallbacks, res.Body)
			}
		})
	}
}

// A link around block elements carries on into every block it covers, each
// with the link's definition, so no block holds a mark it cannot resolve.
func TestConvertLinkAcrossBlocksKeepsDefinitions(t *testing.T) {
	tests := []struct {
		name, in string
		blocks   int
	}{
		{"link around paragraphs", `<div><a href="https://example.com/promo">intro<p>one</p><p>two</p></a></div>`, 3},
		{"link around a citation", `<!-- wp:quote --><blockquote><a href="https://example.com">Quote<cite>Ann</cite></a></blockquote><!-- /wp:quote -->`, 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res := gutenberg.Convert(tt.in, gutenberg.Options{})
			if res.NeedsReview() {
				t.Fatalf("Fallbacks = %+v, want none\nbody: %s", res.Fallbacks, res.Body)
			}
			var body []struct {
				MarkDefs []markDef `json:"markDefs"`
				Children []struct {
					Marks []string `json:"marks"`
				} `json:"children"`
			}
			if err := json.Unmarshal(res.Body, &body); err != nil {
				t.Fatalf("decode body: %v", err)
			}
			if len(body) != tt.blocks {
				t.Fatalf("got %d blocks, want %d: %s", len(body), tt.blocks, res.Body)
			}
			for i, b := range body {
				linked := false
				for _, ch := range b.Children {
					for _, m := range ch.Marks {
						linked = true
						if !slices.ContainsFunc(b.MarkDefs, func(d markDef) bool { return d.Key == m }) {
							t.Errorf("block %d marks %q with no definition: %s", i, m, res.Body)
						}
					}
				}
				if !linked {
					t.Errorf("block %d lost its link: %s", i, res.Body)
				}
			}
		})
	}
}

type markDef struct {
	Key string `json:"_key"`
}

// Inner blocks a converter cannot read keep the whole block as HTML, and
// those that save nothing a reader sees are listed for review.
func TestFallbackCountsPluginInnerBlocks(t *testing.T) {
	res := gutenberg.Convert(`<!-- wp:list --><ul><!-- wp:list-item --><li>A</li><!-- /wp:list-item --><!-- wp:acme/counter {"n":1} --><!-- placeholder --><!-- /wp:acme/counter --></ul><!-- /wp:list -->`, gutenberg.Options{})
	want := []gutenberg.Count{{Name: "acme/counter", Count: 1}, {Name: "core/list", Count: 1}}
	if !slices.Equal(res.Fallbacks, want) {
		t.Errorf("Fallbacks = %+v, want %+v", res.Fallbacks, want)
	}
}

// Shortcodes are listed only for text that was converted; a block kept as
// HTML is listed under Fallbacks alone.
func TestConvertListsShortcodesOnlyForConvertedBlocks(t *testing.T) {
	res := gutenberg.Convert(`<!-- wp:paragraph --><p>[myshort] <a href="https://example.com/coupon.jpg"><img src="https://old.example/a.jpg" alt=""></a></p><!-- /wp:paragraph -->`, gutenberg.Options{})
	if len(res.Shortcodes) != 0 {
		t.Errorf("Shortcodes = %+v, want none", res.Shortcodes)
	}
	if want := []gutenberg.Count{{Name: "core/paragraph", Count: 1}}; !slices.Equal(res.Fallbacks, want) {
		t.Errorf("Fallbacks = %+v, want %+v", res.Fallbacks, want)
	}
}

// Images lists images in the order the body shows them.
func TestConvertImagesFollowBodyOrder(t *testing.T) {
	tests := []struct {
		name, in string
		want     []string
	}{
		{"quote citation after inner blocks", `<!-- wp:quote --><blockquote class="wp-block-quote"><!-- wp:image --><figure class="wp-block-image"><img src="https://old.example/inner.jpg" alt=""/></figure><!-- /wp:image --><cite>Ann <img src="https://old.example/cite.jpg" alt=""></cite></blockquote><!-- /wp:quote -->`, []string{"https://old.example/inner.jpg", "https://old.example/cite.jpg"}},
		{"media on the right", `<!-- wp:media-text {"mediaPosition":"right"} --><div class="wp-block-media-text"><figure class="wp-block-media-text__media"><img src="https://old.example/media.jpg" alt=""/></figure><div class="wp-block-media-text__content"><!-- wp:image --><figure class="wp-block-image"><img src="https://old.example/inner.jpg" alt=""/></figure><!-- /wp:image --></div></div><!-- /wp:media-text -->`, []string{"https://old.example/inner.jpg", "https://old.example/media.jpg"}},
		{"blank cover URL", `<!-- wp:cover {"url":" "} --><div class="wp-block-cover"><div class="wp-block-cover__inner-container"><!-- wp:paragraph --><p>Hi</p><!-- /wp:paragraph --></div></div><!-- /wp:cover -->`, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res := gutenberg.Convert(tt.in, gutenberg.Options{})
			var got []string
			for _, r := range res.Images {
				got = append(got, r.URL)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("Images = %q, want %q\nbody: %s", got, tt.want, res.Body)
			}
			var srcs []string
			var body []map[string]any
			if err := json.Unmarshal(res.Body, &body); err != nil {
				t.Fatalf("decode body: %v", err)
			}
			for _, b := range body {
				if s, ok := b["src"].(string); ok {
					srcs = append(srcs, s)
				}
			}
			if !slices.Equal(srcs, tt.want) {
				t.Errorf("body image srcs = %q, want %q", srcs, tt.want)
			}
		})
	}
}
