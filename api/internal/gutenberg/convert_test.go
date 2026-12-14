package gutenberg_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"gocms/api/internal/content"
	"gocms/api/internal/gutenberg"
)

// The samples are block markup as WordPress 5.x and 6.x save it.
func TestConvertCoreBlocks(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "paragraph with marks and a link",
			in: `<!-- wp:paragraph -->
<p>Hello <strong>bold</strong> and <em>it</em> <a href="https://example.com/x">link <u>here</u></a>.<br>Next line</p>
<!-- /wp:paragraph -->`,
			want: `[{"_type":"block","style":"normal","markDefs":[{"_type":"link","_key":"k1","href":"https://example.com/x"}],"children":[
				{"_type":"span","text":"Hello ","marks":[]},
				{"_type":"span","text":"bold","marks":["strong"]},
				{"_type":"span","text":" and ","marks":[]},
				{"_type":"span","text":"it","marks":["em"]},
				{"_type":"span","text":" ","marks":[]},
				{"_type":"span","text":"link ","marks":["k1"]},
				{"_type":"span","text":"here","marks":["k1","underline"]},
				{"_type":"span","text":".\nNext line","marks":[]}]}]`,
		},
		{
			name: "headings map to the styles Sill has",
			in: `<!-- wp:heading {"level":1} -->
<h1 class="wp-block-heading">Top</h1>
<!-- /wp:heading -->

<!-- wp:heading {"level":3} -->
<h3 class="wp-block-heading" id="section">Section</h3>
<!-- /wp:heading -->

<!-- wp:heading {"level":6} -->
<h6 class="wp-block-heading">Small</h6>
<!-- /wp:heading -->`,
			want: `[` + text("h2", "Top") + `,` + text("h3", "Section") + `,` + text("h4", "Small") + `]`,
		},
		{
			name: "list with list-item blocks and a nested list (6.1+)",
			in: `<!-- wp:list {"ordered":true} -->
<ol class="wp-block-list"><!-- wp:list-item -->
<li>One</li>
<!-- /wp:list-item -->

<!-- wp:list-item -->
<li>Two<!-- wp:list -->
<ul class="wp-block-list"><!-- wp:list-item -->
<li>Nested</li>
<!-- /wp:list-item --></ul>
<!-- /wp:list --></li>
<!-- /wp:list-item --></ol>
<!-- /wp:list -->`,
			want: `[` + item("number", 1, "One") + `,` + item("number", 1, "Two") + `,` + item("bullet", 2, "Nested") + `]`,
		},
		{
			name: "list saved before 6.1",
			in: `<!-- wp:list -->
<ul><li>a</li><li><strong>b</strong></li></ul>
<!-- /wp:list -->`,
			want: `[` + item("bullet", 1, "a") + `,{"_type":"block","style":"normal","listItem":"bullet","level":1,"markDefs":[],"children":[{"_type":"span","text":"b","marks":["strong"]}]}]`,
		},
		{
			name: "quote with inner paragraphs and a citation (6.2+)",
			in: `<!-- wp:quote -->
<blockquote class="wp-block-quote"><!-- wp:paragraph -->
<p>To be.</p>
<!-- /wp:paragraph --><cite>Hamlet</cite></blockquote>
<!-- /wp:quote -->`,
			want: `[` + text("blockquote", "To be.") + `,` + text("blockquote", "— Hamlet") + `]`,
		},
		{
			name: "quote saved before 6.2",
			in: `<!-- wp:quote -->
<blockquote class="wp-block-quote"><p>Old words</p><cite>Someone</cite></blockquote>
<!-- /wp:quote -->`,
			want: `[` + text("blockquote", "Old words") + `,` + text("blockquote", "— Someone") + `]`,
		},
		{
			name: "pullquote",
			in: `<!-- wp:pullquote -->
<figure class="wp-block-pullquote"><blockquote><p>Big words</p><cite>Me</cite></blockquote></figure>
<!-- /wp:pullquote -->`,
			want: `[` + text("blockquote", "Big words") + `,` + text("blockquote", "— Me") + `]`,
		},
		{
			name: "image with caption, linked to its own file",
			in: `<!-- wp:image {"id":42,"width":"300px","sizeSlug":"large","linkDestination":"media"} -->
<figure class="wp-block-image size-large is-resized"><a href="https://old.example/wp-content/uploads/2024/01/cat.jpg"><img src="https://old.example/wp-content/uploads/2024/01/cat-1024x768.jpg" alt="A cat" class="wp-image-42" width="1024" height="768"/></a><figcaption class="wp-element-caption">Our cat</figcaption></figure>
<!-- /wp:image -->`,
			want: `[{"_type":"image","src":"https://old.example/wp-content/uploads/2024/01/cat-1024x768.jpg","alt":"A cat","width":1024,"height":768,"caption":"Our cat"}]`,
		},
		{
			name: "gallery with inner image blocks (5.9+)",
			in: `<!-- wp:gallery {"linkTo":"none"} -->
<figure class="wp-block-gallery has-nested-images columns-default is-cropped"><!-- wp:image {"id":1,"sizeSlug":"large","linkDestination":"none"} -->
<figure class="wp-block-image size-large"><img src="https://old.example/a.jpg" alt="A" class="wp-image-1"/><figcaption class="wp-element-caption">First</figcaption></figure>
<!-- /wp:image -->

<!-- wp:image {"id":2,"sizeSlug":"large","linkDestination":"none"} -->
<figure class="wp-block-image size-large"><img src="https://old.example/b.jpg" alt="B" class="wp-image-2"/></figure>
<!-- /wp:image --><figcaption class="blocks-gallery-caption wp-element-caption">Trip</figcaption></figure>
<!-- /wp:gallery -->`,
			want: `[{"_type":"gallery","caption":"Trip","images":[
				{"_type":"image","src":"https://old.example/a.jpg","alt":"A","caption":"First"},
				{"_type":"image","src":"https://old.example/b.jpg","alt":"B"}]}]`,
		},
		{
			name: "gallery saved before 5.9",
			in: `<!-- wp:gallery {"ids":[3,4],"linkTo":"none"} -->
<figure class="wp-block-gallery columns-2 is-cropped"><ul class="blocks-gallery-grid"><li class="blocks-gallery-item"><figure><img src="https://old.example/c.jpg" alt="" data-id="3" class="wp-image-3"/><figcaption class="blocks-gallery-item__caption">C</figcaption></figure></li><li class="blocks-gallery-item"><figure><img src="https://old.example/d.jpg" alt="" data-id="4" class="wp-image-4"/></figure></li></ul></figure>
<!-- /wp:gallery -->`,
			want: `[{"_type":"gallery","images":[
				{"_type":"image","src":"https://old.example/c.jpg","alt":"","caption":"C"},
				{"_type":"image","src":"https://old.example/d.jpg","alt":""}]}]`,
		},
		{
			name: "YouTube embed becomes a video",
			in: `<!-- wp:embed {"url":"https://www.youtube.com/watch?v=abc","type":"video","providerNameSlug":"youtube","responsive":true,"className":"wp-embed-aspect-16-9 wp-has-aspect-ratio"} -->
<figure class="wp-block-embed is-type-video is-provider-youtube wp-block-embed-youtube wp-embed-aspect-16-9 wp-has-aspect-ratio"><div class="wp-block-embed__wrapper">
https://www.youtube.com/watch?v=abc
</div><figcaption class="wp-element-caption">Talk</figcaption></figure>
<!-- /wp:embed -->`,
			want: `[{"_type":"video","url":"https://www.youtube.com/watch?v=abc","caption":"Talk"}]`,
		},
		{
			name: "legacy core-embed block (before 5.6)",
			in: `<!-- wp:core-embed/vimeo {"url":"https://vimeo.com/1234","type":"video","providerNameSlug":"vimeo"} -->
<figure class="wp-block-embed-vimeo wp-block-embed is-type-video is-provider-vimeo"><div class="wp-block-embed__wrapper">
https://vimeo.com/1234
</div></figure>
<!-- /wp:core-embed/vimeo -->`,
			want: `[{"_type":"video","url":"https://vimeo.com/1234"}]`,
		},
		{
			name: "code keeps whitespace and entities decode",
			in: `<!-- wp:code -->
<pre class="wp-block-code"><code class="language-go">if a &lt; b {
	return
}</code></pre>
<!-- /wp:code -->`,
			want: `[{"_type":"code","language":"go","code":"if a < b {\n\treturn\n}"}]`,
		},
		{
			name: "preformatted becomes a code block",
			in: `<!-- wp:preformatted -->
<pre class="wp-block-preformatted">Line one
  Line two</pre>
<!-- /wp:preformatted -->`,
			want: `[{"_type":"code","code":"Line one\n  Line two"}]`,
		},
		{
			name: "verse keeps its line breaks and marks",
			in: `<!-- wp:verse -->
<pre class="wp-block-verse">Roses are red,
  <em>violets</em> blue</pre>
<!-- /wp:verse -->`,
			want: `[{"_type":"block","style":"normal","markDefs":[],"children":[
				{"_type":"span","text":"Roses are red,\n  ","marks":[]},
				{"_type":"span","text":"violets","marks":["em"]},
				{"_type":"span","text":" blue","marks":[]}]}]`,
		},
		{
			name: "table with header row and caption",
			in: `<!-- wp:table -->
<figure class="wp-block-table"><table><thead><tr><th>Name</th><th>Age</th></tr></thead><tbody><tr><td>Ann</td><td><strong>30</strong></td></tr></tbody><tfoot><tr><td>Total</td><td>1</td></tr></tfoot></table><figcaption class="wp-element-caption">People</figcaption></figure>
<!-- /wp:table -->`,
			want: `[{"_type":"table","headerRow":true,"rows":[{"cells":["Name","Age"]},{"cells":["Ann","30"]},{"cells":["Total","1"]}]},` + text("normal", "People") + `]`,
		},
		{
			name: "separator",
			in: `<!-- wp:separator -->
<hr class="wp-block-separator has-alpha-channel-opacity"/>
<!-- /wp:separator -->`,
			want: `[{"_type":"divider"}]`,
		},
		{
			name: "buttons",
			in: `<!-- wp:buttons -->
<div class="wp-block-buttons"><!-- wp:button -->
<div class="wp-block-button"><a class="wp-block-button__link wp-element-button" href="https://example.com/signup">Sign up</a></div>
<!-- /wp:button -->

<!-- wp:button {"className":"is-style-outline"} -->
<div class="wp-block-button is-style-outline"><a class="wp-block-button__link wp-element-button" href="/about">About us</a></div>
<!-- /wp:button --></div>
<!-- /wp:buttons -->`,
			want: `[{"_type":"button","text":"Sign up","href":"https://example.com/signup"},{"_type":"button","text":"About us","href":"/about"}]`,
		},
		{
			name: "columns and group are flattened",
			in: `<!-- wp:group {"layout":{"type":"constrained"}} -->
<div class="wp-block-group"><!-- wp:columns -->
<div class="wp-block-columns"><!-- wp:column -->
<div class="wp-block-column"><!-- wp:paragraph -->
<p>Left</p>
<!-- /wp:paragraph --></div>
<!-- /wp:column -->

<!-- wp:column -->
<div class="wp-block-column"><!-- wp:paragraph -->
<p>Right</p>
<!-- /wp:paragraph --></div>
<!-- /wp:column --></div>
<!-- /wp:columns --></div>
<!-- /wp:group -->`,
			want: `[` + text("normal", "Left") + `,` + text("normal", "Right") + `]`,
		},
		{
			name: "cover keeps the background image before its content",
			in: `<!-- wp:cover {"url":"https://old.example/hero.jpg","id":7,"alt":"Hills","dimRatio":50,"isDark":false} -->
<div class="wp-block-cover is-light"><span aria-hidden="true" class="wp-block-cover__background has-background-dim"></span><img class="wp-block-cover__image-background wp-image-7" alt="Hills" src="https://old.example/hero.jpg" data-object-fit="cover"/><div class="wp-block-cover__inner-container"><!-- wp:paragraph {"align":"center","placeholder":"Write title…","fontSize":"large"} -->
<p class="has-text-align-center has-large-font-size">Welcome</p>
<!-- /wp:paragraph --></div></div>
<!-- /wp:cover -->`,
			want: `[{"_type":"image","src":"https://old.example/hero.jpg","alt":"Hills"},` + text("normal", "Welcome") + `]`,
		},
		{
			name: "media and text",
			in: `<!-- wp:media-text {"mediaId":9,"mediaLink":"https://old.example/?attachment_id=9","mediaType":"image"} -->
<div class="wp-block-media-text is-stacked-on-mobile"><figure class="wp-block-media-text__media"><img src="https://old.example/side.jpg" alt="Side" class="wp-image-9 size-full"/></figure><div class="wp-block-media-text__content"><!-- wp:paragraph {"placeholder":"Content…"} -->
<p>Beside</p>
<!-- /wp:paragraph --></div></div>
<!-- /wp:media-text -->`,
			want: `[{"_type":"image","src":"https://old.example/side.jpg","alt":"Side"},` + text("normal", "Beside") + `]`,
		},
		{
			name: "media and text with the media on the right",
			in: `<!-- wp:media-text {"mediaPosition":"right","mediaId":9,"mediaType":"image"} -->
<div class="wp-block-media-text has-media-on-the-right is-stacked-on-mobile"><div class="wp-block-media-text__content"><!-- wp:paragraph -->
<p>Beside</p>
<!-- /wp:paragraph --></div><figure class="wp-block-media-text__media"><img src="https://old.example/side.jpg" alt="Side" class="wp-image-9 size-full"/></figure></div>
<!-- /wp:media-text -->`,
			want: `[` + text("normal", "Beside") + `,{"_type":"image","src":"https://old.example/side.jpg","alt":"Side"}]`,
		},
		{
			name: "classic HTML uses wpautop paragraphs",
			in:   "First line\nsecond line\n\nSecond <strong>para</strong>\n<h2>Head</h2>\n<ul><li>x</li></ul>\n<p>After</p>",
			want: `[` + text("normal", "First line\nsecond line") + `,{"_type":"block","style":"normal","markDefs":[],"children":[{"_type":"span","text":"Second ","marks":[]},{"_type":"span","text":"para","marks":["strong"]}]},` +
				text("h2", "Head") + `,` + item("bullet", 1, "x") + `,` + text("normal", "After") + `]`,
		},
		{
			name: "empty content",
			in:   "",
			want: `[]`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res := gutenberg.Convert(tt.in, gutenberg.Options{})
			assertBody(t, res.Body, tt.want)
			if res.NeedsReview() {
				t.Errorf("review list = %+v %+v %+v, want empty", res.Fallbacks, res.Unwrapped, res.Shortcodes)
			}
		})
	}
}

func TestConvertFallbacks(t *testing.T) {
	tests := []struct {
		name          string
		in            string
		want          string
		wantFallbacks []gutenberg.Count
		wantUnwrapped []gutenberg.Count
	}{
		{
			name:          "dynamic block keeps its comment",
			in:            `<!-- wp:latest-posts {"postsToShow":3} /-->`,
			want:          `[{"_type":"importedHtml","html":"<!-- wp:latest-posts {\"postsToShow\":3} /-->","blockName":"core/latest-posts","attrs":{"postsToShow":3}}]`,
			wantFallbacks: []gutenberg.Count{{Name: "core/latest-posts", Count: 1}},
		},
		{
			name: "custom HTML and shortcode blocks",
			in: `<!-- wp:html -->
<div class="promo"><script>track()</script></div>
<!-- /wp:html -->

<!-- wp:shortcode -->
[contact-form-7 id="1"]
<!-- /wp:shortcode -->

<!-- wp:html -->
<marquee>hi</marquee>
<!-- /wp:html -->`,
			want: `[{"_type":"importedHtml","html":"<div class=\"promo\"><script>track()</script></div>","blockName":"core/html"},
				{"_type":"importedHtml","html":"[contact-form-7 id=\"1\"]","blockName":"core/shortcode"},
				{"_type":"importedHtml","html":"<marquee>hi</marquee>","blockName":"core/html"}]`,
			wantFallbacks: []gutenberg.Count{{Name: "core/html", Count: 2}, {Name: "core/shortcode", Count: 1}},
		},
		{
			name: "plugin block without inner blocks",
			in: `<!-- wp:acme/map {"lat":1.5} -->
<div class="wp-block-acme-map"></div>
<!-- /wp:acme/map -->`,
			want:          `[{"_type":"importedHtml","html":"<div class=\"wp-block-acme-map\"></div>","blockName":"acme/map","attrs":{"lat":1.5}}]`,
			wantFallbacks: []gutenberg.Count{{Name: "acme/map", Count: 1}},
		},
		{
			name: "plugin container is unwrapped and its inner blocks converted",
			in: `<!-- wp:acme/box -->
<div class="wp-block-acme-box"><!-- wp:paragraph -->
<p>Inside</p>
<!-- /wp:paragraph --></div>
<!-- /wp:acme/box -->`,
			want:          `[` + text("normal", "Inside") + `]`,
			wantUnwrapped: []gutenberg.Count{{Name: "acme/box", Count: 1}},
		},
		{
			name: "non-video embed",
			in: `<!-- wp:embed {"url":"https://twitter.com/x/status/1","type":"rich","providerNameSlug":"twitter"} -->
<figure class="wp-block-embed is-type-rich is-provider-twitter wp-block-embed-twitter"><div class="wp-block-embed__wrapper">
https://twitter.com/x/status/1
</div></figure>
<!-- /wp:embed -->`,
			want:          `[{"_type":"importedHtml","html":"<figure class=\"wp-block-embed is-type-rich is-provider-twitter wp-block-embed-twitter\"><div class=\"wp-block-embed__wrapper\">\nhttps://twitter.com/x/status/1\n</div></figure>","blockName":"core/embed","attrs":{"url":"https://twitter.com/x/status/1","type":"rich","providerNameSlug":"twitter"}}]`,
			wantFallbacks: []gutenberg.Count{{Name: "core/embed", Count: 1}},
		},
		{
			name: "table with merged cells would lose content",
			in: `<!-- wp:table -->
<figure class="wp-block-table"><table><tbody><tr><td colspan="2">Wide</td></tr></tbody></table></figure>
<!-- /wp:table -->`,
			want:          `[{"_type":"importedHtml","html":"<figure class=\"wp-block-table\"><table><tbody><tr><td colspan=\"2\">Wide</td></tr></tbody></table></figure>","blockName":"core/table"}]`,
			wantFallbacks: []gutenberg.Count{{Name: "core/table", Count: 1}},
		},
		{
			name: "table cell with a link",
			in: `<!-- wp:table -->
<figure class="wp-block-table"><table><tbody><tr><td><a href="/x">X</a></td></tr></tbody></table></figure>
<!-- /wp:table -->`,
			want:          `[{"_type":"importedHtml","html":"<figure class=\"wp-block-table\"><table><tbody><tr><td><a href=\"/x\">X</a></td></tr></tbody></table></figure>","blockName":"core/table"}]`,
			wantFallbacks: []gutenberg.Count{{Name: "core/table", Count: 1}},
		},
		{
			name: "button with a script link",
			in: `<!-- wp:button -->
<div class="wp-block-button"><a class="wp-block-button__link" href="javascript:alert(1)">Go</a></div>
<!-- /wp:button -->`,
			want:          `[{"_type":"importedHtml","html":"<div class=\"wp-block-button\"><a class=\"wp-block-button__link\" href=\"javascript:alert(1)\">Go</a></div>","blockName":"core/button"}]`,
			wantFallbacks: []gutenberg.Count{{Name: "core/button", Count: 1}},
		},
		{
			name: "cover with a video background",
			in: `<!-- wp:cover {"url":"https://old.example/bg.mp4","backgroundType":"video"} -->
<div class="wp-block-cover"><video class="wp-block-cover__video-background" autoplay muted loop playsinline src="https://old.example/bg.mp4"></video><div class="wp-block-cover__inner-container"><!-- wp:paragraph -->
<p>Hi</p>
<!-- /wp:paragraph --></div></div>
<!-- /wp:cover -->`,
			want:          `[{"_type":"importedHtml","html":"<div class=\"wp-block-cover\"><video class=\"wp-block-cover__video-background\" autoplay muted loop playsinline src=\"https://old.example/bg.mp4\"></video><div class=\"wp-block-cover__inner-container\"><!-- wp:paragraph -->\n<p>Hi</p>\n<!-- /wp:paragraph --></div></div>","blockName":"core/cover","attrs":{"url":"https://old.example/bg.mp4","backgroundType":"video"}}]`,
			wantFallbacks: []gutenberg.Count{{Name: "core/cover", Count: 1}},
		},
		{
			name:          "classic HTML keeps only the unconvertible element as HTML",
			in:            "<p>Before</p>\n<iframe src=\"https://maps.example/x\"></iframe>\n<p>After</p>",
			want:          `[` + text("normal", "Before") + `,{"_type":"importedHtml","html":"<iframe src=\"https://maps.example/x\"></iframe>","blockName":"core/freeform"},` + text("normal", "After") + `]`,
			wantFallbacks: []gutenberg.Count{{Name: "core/freeform", Count: 1}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res := gutenberg.Convert(tt.in, gutenberg.Options{})
			assertBody(t, res.Body, tt.want)
			if !reflect.DeepEqual(res.Fallbacks, tt.wantFallbacks) {
				t.Errorf("Fallbacks = %+v, want %+v", res.Fallbacks, tt.wantFallbacks)
			}
			if !reflect.DeepEqual(res.Unwrapped, tt.wantUnwrapped) {
				t.Errorf("Unwrapped = %+v, want %+v", res.Unwrapped, tt.wantUnwrapped)
			}
			if !res.NeedsReview() {
				t.Error("NeedsReview = false, want true")
			}
		})
	}
}

func TestConvertListsShortcodesInText(t *testing.T) {
	in := `<!-- wp:paragraph -->
<p>[gallery ids="1,2"] then [caption id="a"]x[/caption] and [gallery] but not [1] or [ ].</p>
<!-- /wp:paragraph -->`
	res := gutenberg.Convert(in, gutenberg.Options{})
	want := []gutenberg.Count{{Name: "caption", Count: 1}, {Name: "gallery", Count: 2}}
	if !reflect.DeepEqual(res.Shortcodes, want) {
		t.Errorf("Shortcodes = %+v, want %+v", res.Shortcodes, want)
	}
}

// Blocks the converter keeps as imported HTML (a dynamic block, an unknown
// block, raw HTML and classic HTML it cannot convert) pass body validation too.
func TestFallbackBodyValidates(t *testing.T) {
	in := strings.Join([]string{
		`<!-- wp:latest-posts {"postsToShow":3} /-->`,
		`<!-- wp:acme/map {"lat":1.5} --><div class="wp-block-acme-map"></div><!-- /wp:acme/map -->`,
		`<!-- wp:html --><div class="promo"><script>track()</script></div><!-- /wp:html -->`,
		`<iframe src="https://maps.example/x"></iframe>`,
	}, "\n\n")
	res := gutenberg.Convert(in, gutenberg.Options{})
	if got := content.ImportedHTMLCount(res.Body); got != 4 {
		t.Fatalf("ImportedHTMLCount = %d, want 4\nbody: %s", got, res.Body)
	}
	entry := content.Input{Type: "post", Slug: "imported", Lang: "en", Title: "Imported", Body: res.Body}
	if err := entry.Validate(); err != nil {
		t.Fatalf("Validate() = %v\nbody: %s", err, res.Body)
	}
}

// With media resolved, a body of every convertible core block passes Sill's
// own body validation, so the importer can save it as is.
func TestConvertedBodyValidates(t *testing.T) {
	in := strings.Join([]string{
		`<!-- wp:heading --><h2 class="wp-block-heading">Title</h2><!-- /wp:heading -->`,
		`<!-- wp:paragraph --><p>Text <a href="https://example.com">link</a></p><!-- /wp:paragraph -->`,
		`<!-- wp:list --><ul class="wp-block-list"><!-- wp:list-item --><li>Item</li><!-- /wp:list-item --></ul><!-- /wp:list -->`,
		`<!-- wp:image {"id":42} --><figure class="wp-block-image"><img src="https://old.example/cat.jpg" alt="Cat" class="wp-image-42"/></figure><!-- /wp:image -->`,
		`<!-- wp:gallery --><figure class="wp-block-gallery"><!-- wp:image {"id":1} --><figure class="wp-block-image"><img src="https://old.example/a.jpg" alt="" class="wp-image-1"/></figure><!-- /wp:image --></figure><!-- /wp:gallery -->`,
		`<!-- wp:embed {"url":"https://youtu.be/abc","type":"video","providerNameSlug":"youtube"} --><figure class="wp-block-embed"><div class="wp-block-embed__wrapper">https://youtu.be/abc</div></figure><!-- /wp:embed -->`,
		`<!-- wp:code --><pre class="wp-block-code"><code>x := 1</code></pre><!-- /wp:code -->`,
		`<!-- wp:table --><figure class="wp-block-table"><table><tbody><tr><td>a</td></tr></tbody></table></figure><!-- /wp:table -->`,
		`<!-- wp:separator --><hr class="wp-block-separator"/><!-- /wp:separator -->`,
		`<!-- wp:buttons --><div class="wp-block-buttons"><!-- wp:button --><div class="wp-block-button"><a class="wp-block-button__link" href="/go">Go</a></div><!-- /wp:button --></div><!-- /wp:buttons -->`,
		`<!-- wp:quote --><blockquote class="wp-block-quote"><!-- wp:paragraph --><p>Quoted</p><!-- /wp:paragraph --><cite>Ann</cite></blockquote><!-- /wp:quote -->`,
		`<!-- wp:pullquote --><figure class="wp-block-pullquote"><blockquote><p>Pulled</p><cite>Bo</cite></blockquote></figure><!-- /wp:pullquote -->`,
		`<!-- wp:preformatted --><pre class="wp-block-preformatted">  kept   as is</pre><!-- /wp:preformatted -->`,
		`<!-- wp:verse --><pre class="wp-block-verse">Roses
  are red</pre><!-- /wp:verse -->`,
		`<!-- wp:cover {"url":"https://old.example/bg.jpg","id":7} --><div class="wp-block-cover"><img class="wp-block-cover__image-background wp-image-7" src="https://old.example/bg.jpg" alt=""/><div class="wp-block-cover__inner-container"><!-- wp:paragraph --><p>On cover</p><!-- /wp:paragraph --></div></div><!-- /wp:cover -->`,
		`<!-- wp:media-text {"mediaId":8,"mediaType":"image"} --><div class="wp-block-media-text"><figure class="wp-block-media-text__media"><img src="https://old.example/m.jpg" alt="" class="wp-image-8"/></figure><div class="wp-block-media-text__content"><!-- wp:paragraph --><p>Beside</p><!-- /wp:paragraph --></div></div><!-- /wp:media-text -->`,
		`<!-- wp:group --><div class="wp-block-group"><!-- wp:columns --><div class="wp-block-columns"><!-- wp:column --><div class="wp-block-column"><!-- wp:paragraph --><p>In a column</p><!-- /wp:paragraph --></div><!-- /wp:column --></div><!-- /wp:columns --></div><!-- /wp:group -->`,
	}, "\n\n")
	var refs []gutenberg.ImageRef
	res := gutenberg.Convert(in, gutenberg.Options{ResolveImage: func(ref gutenberg.ImageRef) (gutenberg.Media, bool) {
		refs = append(refs, ref)
		return gutenberg.Media{Src: "/media/" + ref.URL[strings.LastIndex(ref.URL, "/")+1:], Width: 800, Height: 600}, true
	}})
	if res.NeedsReview() {
		t.Fatalf("review list = %+v, want empty", res.Fallbacks)
	}
	entry := content.Input{Type: "post", Slug: "imported", Lang: "en", Title: "Imported", Body: res.Body}
	if err := entry.Validate(); err != nil {
		t.Fatalf("Validate() = %v\nbody: %s", err, res.Body)
	}
	wantRefs := []gutenberg.ImageRef{{URL: "https://old.example/cat.jpg", ID: 42, Alt: "Cat"}, {URL: "https://old.example/a.jpg", ID: 1},
		{URL: "https://old.example/bg.jpg", ID: 7}, {URL: "https://old.example/m.jpg", ID: 8}}
	if !reflect.DeepEqual(refs, wantRefs) || !reflect.DeepEqual(res.Images, wantRefs) {
		t.Errorf("resolver saw %+v, Images = %+v, want %+v", refs, res.Images, wantRefs)
	}
}

func TestResolvedImageKeepsMarkupDimensionsWhenMediaHasNone(t *testing.T) {
	res := gutenberg.Convert(`<!-- wp:image --><figure class="wp-block-image"><img src="https://old.example/photo.avif" width="640" height="480" alt="Photo"/></figure><!-- /wp:image -->`, gutenberg.Options{
		ResolveImage: func(gutenberg.ImageRef) (gutenberg.Media, bool) {
			return gutenberg.Media{Src: "/media/photo.avif"}, true
		},
	})
	var blocks []struct {
		Src    string `json:"src"`
		Width  int    `json:"width"`
		Height int    `json:"height"`
	}
	if err := json.Unmarshal(res.Body, &blocks); err != nil {
		t.Fatalf("body is not JSON: %v", err)
	}
	if len(blocks) != 1 || blocks[0].Src != "/media/photo.avif" || blocks[0].Width != 640 || blocks[0].Height != 480 {
		t.Fatalf("blocks = %+v, want the local media with the markup dimensions", blocks)
	}
}

func TestUnresolvedImageStaysHTMLForReview(t *testing.T) {
	res := gutenberg.Convert(`<!-- wp:image --><figure class="wp-block-image"><img src="https://old.example/missing.jpg" alt="Missing"/></figure><!-- /wp:image -->`, gutenberg.Options{
		ResolveImage: func(gutenberg.ImageRef) (gutenberg.Media, bool) { return gutenberg.Media{}, false },
	})
	var blocks []struct {
		Type string `json:"_type"`
		HTML string `json:"html"`
	}
	if err := json.Unmarshal(res.Body, &blocks); err != nil {
		t.Fatalf("body is not JSON: %v", err)
	}
	if len(blocks) != 1 || blocks[0].Type != gutenberg.HTMLBlockType || !strings.Contains(blocks[0].HTML, "missing.jpg") {
		t.Fatalf("blocks = %+v, want the unresolved image block kept as HTML", blocks)
	}
	entry := content.Input{Type: "post", Slug: "imported", Lang: "en", Title: "Imported", Body: res.Body}
	if err := entry.Validate(); err != nil {
		t.Fatalf("Validate() = %v\nbody: %s", err, res.Body)
	}
}

func TestParserEdgeCases(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "attributes holding a brace and an escaped comment end",
			in:   `<!-- wp:acme/note {"text":"a } b \u002d\u002d\u003e"} /-->`,
			want: `[{"_type":"importedHtml","html":"<!-- wp:acme/note {\"text\":\"a } b \\u002d\\u002d\\u003e\"} /-->","blockName":"acme/note","attrs":{"text":"a } b -->"}}]`,
		},
		{
			name: "unclosed block is closed at the end",
			in:   "<!-- wp:paragraph -->\n<p>Open</p>",
			want: `[` + text("normal", "Open") + `]`,
		},
		{
			name: "stray closer and plain comments are kept as classic HTML",
			in:   "<!-- /wp:paragraph -->\n<p>Text<!-- more --></p>",
			want: `[` + text("normal", "Text") + `]`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertBody(t, gutenberg.Convert(tt.in, gutenberg.Options{}).Body, tt.want)
		})
	}
}

func text(style, s string) string {
	b, _ := json.Marshal(s)
	return `{"_type":"block","style":"` + style + `","markDefs":[],"children":[{"_type":"span","text":` + string(b) + `,"marks":[]}]}`
}

func item(kind string, level int, s string) string {
	b, _ := json.Marshal(s)
	lv, _ := json.Marshal(level)
	return `{"_type":"block","style":"normal","listItem":"` + kind + `","level":` + string(lv) + `,"markDefs":[],"children":[{"_type":"span","text":` + string(b) + `,"marks":[]}]}`
}

// assertBody compares bodies as JSON, ignoring generated _key values except
// on markDefs, which marks refer to.
func assertBody(t *testing.T, got json.RawMessage, want string) {
	t.Helper()
	var g, w any
	if err := json.Unmarshal(got, &g); err != nil {
		t.Fatalf("body is not JSON: %v\n%s", err, got)
	}
	if err := json.Unmarshal([]byte(want), &w); err != nil {
		t.Fatalf("want is not JSON: %v\n%s", err, want)
	}
	stripKeys(g, false)
	if !reflect.DeepEqual(g, w) {
		gb, _ := json.Marshal(g)
		t.Errorf("body =\n%s\nwant\n%s", gb, mustCompact(t, want))
	}
}

func stripKeys(v any, keep bool) {
	switch v := v.(type) {
	case map[string]any:
		if !keep {
			delete(v, "_key")
		}
		for k, child := range v {
			stripKeys(child, k == "markDefs")
		}
	case []any:
		for _, child := range v {
			stripKeys(child, keep)
		}
	}
}

func mustCompact(t *testing.T, s string) string {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
