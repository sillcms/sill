package gutenberg

import (
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"gocms/api/internal/content"
	"gocms/api/internal/redirects"
)

// HTMLBlockType is the _type of a block kept as HTML, content's imported HTML
// block. Its html field holds the block's content as written, inner block
// delimiters included, or the block comment for a dynamic block that saves
// none; blockName and attrs hold the original block name and attributes.
const HTMLBlockType = content.ImportedHTMLType

// ImageRef is a WordPress image found in the content.
type ImageRef struct {
	URL string
	// ID is the WordPress attachment ID, or 0 when the markup does not say.
	ID     int
	Alt    string
	Width  int
	Height int
}

// Media is where an image lives once copied into Sill's media library.
type Media struct {
	Src    string // a /media/ path
	Width  int
	Height int
}

// Options adjusts a conversion.
type Options struct {
	// ResolveImage maps a WordPress image to Sill media. When it is nil, the
	// image block keeps the WordPress URL and the dimensions from the markup.
	// When it returns false, the image has no valid local representation and
	// its containing block is kept as HTML for review.
	ResolveImage func(ImageRef) (Media, bool)
}

// Count is a name and how often it occurred.
type Count struct {
	Name  string
	Count int
}

// Result is a converted body and the review list for it.
type Result struct {
	// Body is the Portable Text body, a JSON array of blocks.
	Body json.RawMessage
	// Fallbacks counts the blocks kept as HTML blocks, by block name. Classic
	// HTML that could not be converted is listed as "core/freeform".
	Fallbacks []Count
	// Unwrapped counts unknown container blocks whose wrapper was dropped and
	// whose inner blocks were converted on their own.
	Unwrapped []Count
	// Shortcodes counts shortcodes left in the text as written, by tag.
	Shortcodes []Count
	// Images lists every image the body references, in order.
	Images []ImageRef
}

// NeedsReview reports whether anything fell back or was left unconverted.
func (r Result) NeedsReview() bool {
	return len(r.Fallbacks) > 0 || len(r.Unwrapped) > 0 || len(r.Shortcodes) > 0
}

type ptBlock = map[string]any

// Convert turns WordPress post_content into a Portable Text body. Content
// without block comments is treated as classic HTML.
func Convert(content string, opts Options) Result {
	c := &converter{
		opts:       opts,
		fallbacks:  map[string]int{},
		unwrapped:  map[string]int{},
		shortcodes: map[string]int{},
	}
	for _, b := range parse(content) {
		c.block(b)
	}
	body := c.body
	if body == nil {
		body = []ptBlock{}
	}
	raw, err := json.Marshal(body)
	if err != nil {
		// Every value in the body is a string, number, bool, slice or map
		// built here, which always marshals.
		panic("gutenberg: marshal body: " + err.Error())
	}
	return Result{
		Body:       raw,
		Fallbacks:  counts(c.fallbacks),
		Unwrapped:  counts(c.unwrapped),
		Shortcodes: counts(c.shortcodes),
		Images:     c.images,
	}
}

func counts(m map[string]int) []Count {
	var out []Count
	for name, n := range m {
		out = append(out, Count{Name: name, Count: n})
	}
	slices.SortFunc(out, func(a, b Count) int { return strings.Compare(a.Name, b.Name) })
	return out
}

type converter struct {
	opts             Options
	body             []ptBlock
	keys             int
	fallbacks        map[string]int
	unwrapped        map[string]int
	shortcodes       map[string]int
	images           []ImageRef
	unresolvedImages int
}

func (c *converter) key() string {
	c.keys++
	return "k" + strconv.Itoa(c.keys)
}

// try runs a converter that reads a block's whole markup, inner blocks
// included, and keeps its output. It keeps the whole block as HTML instead
// when the converter met something it cannot represent, when the output does
// not account for all of the markup (see accounted), or when an inner block is
// not one the converter reads: a dynamic or plugin block may save nothing, an
// empty mount element or a comment, so reading the markup would skip it.
func (c *converter) try(b *rawBlock, linkTo string, convert func() ([]ptBlock, bool)) {
	if unexpectedInner(b) {
		c.fallback(b)
		return
	}
	if out, ok := c.convertMarkup(b, b.source(), linkTo, convert); ok {
		c.body = append(c.body, out...)
	}
}

// own runs a converter that reads only a block's own markup, the caller then
// converting the inner blocks one by one. When the output does not account
// for that markup the whole block, inner blocks included, is kept as HTML
// and own returns false.
func (c *converter) own(b *rawBlock, linkTo string, convert func() ([]ptBlock, bool)) ([]ptBlock, bool) {
	return c.convertMarkup(b, b.ownHTML(), linkTo, convert)
}

func (c *converter) convertMarkup(b *rawBlock, markup string, linkTo string, convert func() ([]ptBlock, bool)) ([]ptBlock, bool) {
	images := len(c.images)
	unresolved := c.unresolvedImages
	out, ok := convert()
	if ok {
		ok = c.unresolvedImages == unresolved && accounted(parseFragment(markup), out, c.images[images:], linkTo)
	}
	if !ok {
		c.images = c.images[:images]
		c.fallback(b)
		return nil, false
	}
	c.countShortcodes(out)
	return out, true
}

// innerBlocks lists the inner blocks each converter that reads a block's
// whole markup knows how to read.
var innerBlocks = map[string][]string{
	"core/list":      {"core/list-item"},
	"core/list-item": {"core/list"},
	"core/gallery":   {"core/image"},
}

func unexpectedInner(b *rawBlock) bool {
	for _, in := range b.inner {
		if !slices.Contains(innerBlocks[b.name], in.name) || unexpectedInner(in) {
			return true
		}
	}
	return false
}

// savesNothing reports whether a block shows a reader nothing as saved: a
// dynamic block that renders on the server saves no HTML, and a plugin block
// that mounts in the browser may save only an empty element or a comment.
func savesNothing(b *rawBlock) bool {
	if strings.TrimSpace(b.html()) == "" {
		return true
	}
	if strings.HasPrefix(b.name, "core/") {
		return false
	}
	shows := false
	for _, n := range parseFragment(b.html()) {
		walkNodes(n, func(e *html.Node) bool {
			switch e.Type {
			case html.TextNode:
				shows = shows || strings.TrimSpace(e.Data) != ""
			case html.ElementNode:
				shows = shows || !containers[e.DataAtom] && !plainInline[e.DataAtom]
			}
			return !shows
		})
	}
	return !shows
}

// fallback keeps a block as HTML: its content as written, with inner block
// delimiters, so a dynamic inner block survives as its comment. Inner blocks
// that save nothing a reader sees are counted for review too.
func (c *converter) fallback(b *rawBlock) {
	markup := strings.TrimSpace(b.source())
	if markup == "" {
		markup = b.comment
	}
	c.body = append(c.body, c.htmlBlock(b.name, b.attrs, markup))
	c.fallbacks[b.name]++
	c.countDynamic(b)
}

func (c *converter) countDynamic(b *rawBlock) {
	for _, in := range b.inner {
		if savesNothing(in) {
			c.fallbacks[in.name]++
		}
		c.countDynamic(in)
	}
}

func (c *converter) htmlBlock(name string, attrs map[string]any, markup string) ptBlock {
	blk := ptBlock{"_type": HTMLBlockType, "_key": c.key(), "html": markup, "blockName": name}
	if len(attrs) > 0 {
		blk["attrs"] = attrs
	}
	return blk
}

func (c *converter) block(b *rawBlock) {
	name := b.name
	if provider, ok := strings.CutPrefix(name, "core-embed/"); ok {
		c.try(b, "", func() ([]ptBlock, bool) { return c.embed(b, provider) })
		return
	}
	switch name {
	case "":
		c.classic(b.html())
	case "core/freeform":
		c.classic(b.html())
	case "core/paragraph", "core/heading", "core/list", "core/pullquote", "core/code",
		"core/preformatted", "core/table", "core/separator":
		c.try(b, "", func() ([]ptBlock, bool) { return c.fromHTML(b.html()) })
	case "core/image":
		c.try(b, stringAttr(b.attrs, "linkDestination"), func() ([]ptBlock, bool) { return c.fromHTML(b.html()) })
	case "core/verse":
		c.try(b, "", func() ([]ptBlock, bool) { return c.verse(b.html()) })
	case "core/quote":
		c.quote(b)
	case "core/gallery":
		c.try(b, stringAttr(b.attrs, "linkTo"), func() ([]ptBlock, bool) { return c.gallery(b) })
	case "core/embed":
		c.try(b, "", func() ([]ptBlock, bool) { return c.embed(b, "") })
	case "core/button":
		c.try(b, "", func() ([]ptBlock, bool) { return c.button(b.html()) })
	case "core/buttons", "core/columns", "core/column", "core/group":
		c.container(b, false)
	case "core/cover":
		c.cover(b)
	case "core/media-text":
		c.mediaText(b)
	default:
		if len(b.inner) > 0 {
			c.container(b, true)
			return
		}
		c.fallback(b)
	}
}

// container drops a layout block's wrapper and converts its inner blocks. A
// wrapper holding text or media of its own (malformed markup, or a plugin
// block that saves static content around its inner blocks) is kept whole as
// HTML instead, so that content is not lost.
func (c *converter) container(b *rawBlock, unknown bool) {
	if _, ok := c.own(b, "", func() ([]ptBlock, bool) { return nil, true }); !ok || len(b.inner) == 0 {
		return
	}
	if unknown {
		c.unwrapped[b.name]++
	}
	for _, inner := range b.inner {
		c.block(inner)
	}
}

func stringAttr(attrs map[string]any, key string) string {
	s, _ := attrs[key].(string)
	return s
}

// classic converts freeform HTML one top-level node at a time, so one
// unconvertible element (an iframe, say) does not take the whole post with it.
// Runs of text are split into paragraphs on blank lines, as wpautop does.
func (c *converter) classic(markup string) {
	nodes := parseFragment(markup)
	if len(nodes) == 1 && isUnparsed(nodes[0]) {
		if s := strings.TrimSpace(markup); s != "" {
			c.body = append(c.body, c.htmlBlock("core/freeform", nil, s))
			c.fallbacks["core/freeform"]++
		}
		return
	}
	var pending []*html.Node
	flushPending := func() {
		if len(pending) == 0 {
			return
		}
		var sb strings.Builder
		for _, n := range pending {
			if err := html.Render(&sb, n); err != nil {
				continue
			}
		}
		pending = nil
		if s := strings.TrimSpace(sb.String()); s != "" {
			c.body = append(c.body, c.htmlBlock("core/freeform", nil, s))
			c.fallbacks["core/freeform"]++
		}
	}
	// Inline runs between block elements become one paragraph each.
	var run []*html.Node
	flushRun := func() {
		if len(run) == 0 {
			return
		}
		nodes := run
		run = nil
		for _, para := range splitParagraphs(nodes) {
			out, ok := c.convertChunk(para)
			if !ok {
				pending = append(pending, para...)
				continue
			}
			flushPending()
			c.body = append(c.body, out...)
		}
	}
	for _, n := range nodes {
		if n.Type == html.ElementNode && isBlockElement(n.DataAtom) {
			flushRun()
			out, ok := c.convertChunk([]*html.Node{n})
			if !ok {
				pending = append(pending, n)
				continue
			}
			flushPending()
			c.body = append(c.body, out...)
			continue
		}
		run = append(run, n)
	}
	flushRun()
	flushPending()
}

// splitParagraphs splits inline nodes into paragraphs at blank lines in text.
func splitParagraphs(nodes []*html.Node) [][]*html.Node {
	var out [][]*html.Node
	var cur []*html.Node
	for _, n := range nodes {
		if n.Type != html.TextNode {
			cur = append(cur, n)
			continue
		}
		parts := blankLines.Split(n.Data, -1)
		for i, part := range parts {
			if i > 0 {
				out = append(out, cur)
				cur = nil
			}
			// wpautop turns a single newline inside a paragraph into <br>.
			for j, line := range strings.Split(part, "\n") {
				if j > 0 {
					cur = append(cur, &html.Node{Type: html.ElementNode, Data: "br", DataAtom: atom.Br})
				}
				if line != "" {
					cur = append(cur, &html.Node{Type: html.TextNode, Data: line})
				}
			}
		}
	}
	return append(out, cur)
}

var blankLines = regexp.MustCompile(`\n[ \t\r\f]*\n\s*`)

// convertChunk converts a run of classic HTML, under the same rule as a
// block: the output must account for all of it.
func (c *converter) convertChunk(nodes []*html.Node) ([]ptBlock, bool) {
	images := len(c.images)
	unresolved := c.unresolvedImages
	out, ok := c.convertNodes(nodes)
	if ok {
		ok = c.unresolvedImages == unresolved && accounted(nodes, out, c.images[images:], "")
	}
	if !ok {
		c.images = c.images[:images]
		return nil, false
	}
	c.countShortcodes(out)
	return out, true
}

func (c *converter) fromHTML(markup string) ([]ptBlock, bool) {
	return c.convertNodes(parseFragment(markup))
}

func (c *converter) convertNodes(nodes []*html.Node) ([]ptBlock, bool) {
	w := &walker{c: c, style: "normal", ok: true}
	return w.convert(nodes)
}

func (w *walker) convert(nodes []*html.Node) ([]ptBlock, bool) {
	for _, n := range nodes {
		w.node(n)
	}
	w.flush()
	return w.out, w.ok
}

// verse keeps the poem's line breaks and spacing in one paragraph.
func (c *converter) verse(markup string) ([]ptBlock, bool) {
	w := &walker{c: c, style: "normal", ok: true, preserve: true}
	for _, n := range parseFragment(markup) {
		if n.Type == html.ElementNode && n.DataAtom == atom.Pre {
			for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
				w.node(ch)
			}
			continue
		}
		if n.Type == html.TextNode && strings.TrimSpace(n.Data) == "" {
			continue
		}
		w.node(n)
	}
	w.flush()
	return w.out, w.ok
}

// quote converts a quote's inner blocks (WordPress 6.2+) or its own markup
// (older posts), and gives every plain paragraph the blockquote style.
func (c *converter) quote(b *rawBlock) {
	if len(b.inner) == 0 {
		c.try(b, "", func() ([]ptBlock, bool) { return c.fromHTML(b.html()) })
		return
	}
	n := len(c.images)
	cite, ok := c.own(b, "", func() ([]ptBlock, bool) { return c.cite(b.ownHTML()) })
	if !ok {
		return
	}
	// The citation follows the inner blocks in the body, so its images follow
	// theirs in Images.
	citeImages := slices.Clone(c.images[n:])
	c.images = c.images[:n]
	start := len(c.body)
	for _, inner := range b.inner {
		c.block(inner)
	}
	for _, blk := range c.body[start:] {
		if blk["_type"] == "block" && blk["style"] == "normal" && blk["listItem"] == nil {
			blk["style"] = "blockquote"
		}
	}
	c.body = append(c.body, cite...)
	c.images = append(c.images, citeImages...)
}

// cite converts the citation in a quote's own markup, links and all.
func (c *converter) cite(markup string) ([]ptBlock, bool) {
	w := &walker{c: c, style: "blockquote", ok: true}
	for _, n := range parseFragment(markup) {
		walkElements(n, func(e *html.Node) bool {
			if e.DataAtom != atom.Cite {
				return true
			}
			if strings.TrimSpace(textContent(e)) != "" {
				w.node(e)
			}
			return false
		})
	}
	w.flush()
	return w.out, w.ok
}

func (c *converter) textBlock(style, text string) ptBlock {
	return ptBlock{
		"_type":    "block",
		"_key":     c.key(),
		"style":    style,
		"markDefs": []any{},
		"children": []any{ptBlock{"_type": "span", "_key": c.key(), "text": text, "marks": []any{}}},
	}
}

// gallery handles both the WordPress 5.9+ shape (inner image blocks) and the
// older one (a list of figures in the gallery's own markup).
func (c *converter) gallery(b *rawBlock) ([]ptBlock, bool) {
	// Gallery images and captions are plain strings: a caption holding a link
	// or an image fails here, and anything else the gallery holds is missing
	// from the output, so try keeps the gallery as HTML.
	var images []any
	captioned := map[*html.Node]bool{}
	ok := true
	for _, n := range parseFragment(b.html()) {
		walkElements(n, func(e *html.Node) bool {
			if e.DataAtom == atom.Figcaption && !plainCell(e) {
				ok = false
			}
			if !ok || e.DataAtom != atom.Img {
				return ok
			}
			img := c.image(e, nil)
			if fig := enclosingFigure(e); fig != nil && !hasClass(fig, "wp-block-gallery") && !captioned[fig] {
				captioned[fig] = true
				if cap := figcaptionOf(fig); cap != "" {
					img["caption"] = cap
				}
			}
			images = append(images, img)
			return false
		})
	}
	if !ok || len(images) == 0 {
		return nil, false
	}
	gal := ptBlock{"_type": "gallery", "_key": c.key(), "images": images}
	for _, n := range parseFragment(b.ownHTML()) {
		walkElements(n, func(e *html.Node) bool {
			if e.DataAtom == atom.Figcaption && (hasClass(e, "blocks-gallery-caption") || hasClass(e.Parent, "wp-block-gallery")) {
				if cap := collapse(textContent(e)); cap != "" {
					gal["caption"] = cap
				}
				return false
			}
			return true
		})
	}
	return []ptBlock{gal}, true
}

var videoProviders = map[string]bool{
	"youtube": true, "vimeo": true, "dailymotion": true, "videopress": true, "wordpress-tv": true, "tiktok": true, "ted": true,
}

// embed converts video embeds to video blocks. Sill has no block for other
// embeds (posts, players, maps), so those stay HTML.
func (c *converter) embed(b *rawBlock, provider string) ([]ptBlock, bool) {
	u, _ := b.attrs["url"].(string)
	if p, ok := b.attrs["providerNameSlug"].(string); ok && p != "" {
		provider = p
	}
	kind, _ := b.attrs["type"].(string)
	if kind != "video" && !videoProviders[provider] {
		return nil, false
	}
	if u == "" {
		for _, n := range parseFragment(b.html()) {
			walkElements(n, func(e *html.Node) bool {
				if hasClass(e, "wp-block-embed__wrapper") {
					u = strings.TrimSpace(textContent(e))
					return false
				}
				return true
			})
		}
	}
	if !strings.HasPrefix(u, "https://") || strings.ContainsFunc(u, isSpaceOrControl) {
		return nil, false
	}
	blk := ptBlock{"_type": "video", "_key": c.key(), "url": u}
	ok := true
	for _, n := range parseFragment(b.html()) {
		walkElements(n, func(e *html.Node) bool {
			if e.DataAtom == atom.Figcaption {
				ok = ok && plainCell(e)
				if cap := collapse(textContent(e)); cap != "" {
					blk["caption"] = cap
				}
				return false
			}
			return true
		})
	}
	return []ptBlock{blk}, ok
}

func (c *converter) button(markup string) ([]ptBlock, bool) {
	var out []ptBlock
	ok := false
	for _, n := range parseFragment(markup) {
		walkElements(n, func(e *html.Node) bool {
			if e.DataAtom != atom.A {
				return true
			}
			text := strings.TrimSpace(collapse(textContent(e)))
			href := strings.TrimSpace(attr(e, "href"))
			if text != "" && redirects.ValidTarget(href) {
				out = append(out, ptBlock{"_type": "button", "_key": c.key(), "text": text, "href": href})
				ok = true
			}
			return false
		})
	}
	return out, ok
}

// cover keeps the background image as an image block before the cover's
// content. A video background has no Sill equivalent, so it stays HTML.
func (c *converter) cover(b *rawBlock) {
	if bg, _ := b.attrs["backgroundType"].(string); bg == "video" {
		c.fallback(b)
		return
	}
	background := func() []ptBlock {
		u := strings.TrimSpace(stringAttr(b.attrs, "url"))
		if u == "" {
			return nil
		}
		alt, _ := b.attrs["alt"].(string)
		return []ptBlock{c.imageBlock(ImageRef{URL: u, ID: intAttr(b.attrs, "id"), Alt: alt}, "")}
	}
	if len(b.inner) == 0 {
		// Covers saved before WordPress 5.3 hold their text in the markup.
		c.try(b, "", func() ([]ptBlock, bool) {
			text, ok := c.coverText(b.html())
			return append(background(), text...), ok
		})
		return
	}
	bg, ok := c.own(b, "", func() ([]ptBlock, bool) { return background(), true })
	if !ok {
		return
	}
	c.body = append(c.body, bg...)
	for _, inner := range b.inner {
		c.block(inner)
	}
}

func (c *converter) coverText(markup string) ([]ptBlock, bool) {
	var out []ptBlock
	ok := true
	for _, n := range parseFragment(markup) {
		walkElements(n, func(e *html.Node) bool {
			ok = ok && !isUnparsed(e)
			if e.DataAtom == atom.P || e.DataAtom == atom.H2 {
				if t := collapse(textContent(e)); strings.TrimSpace(t) != "" {
					out = append(out, c.textBlock("normal", strings.TrimSpace(t)))
				}
				return false
			}
			return true
		})
	}
	return out, ok
}

// mediaText puts the image before the text unless the block shows it on the
// right. A video has no Sill equivalent, so it stays HTML.
func (c *converter) mediaText(b *rawBlock) {
	if mt, _ := b.attrs["mediaType"].(string); mt == "video" {
		c.fallback(b)
		return
	}
	n := len(c.images)
	media, ok := c.own(b, stringAttr(b.attrs, "linkDestination"), func() ([]ptBlock, bool) {
		var imgNode *html.Node
		for _, n := range parseFragment(b.ownHTML()) {
			walkElements(n, func(e *html.Node) bool {
				if imgNode == nil && e.DataAtom == atom.Img {
					imgNode = e
				}
				return imgNode == nil
			})
		}
		if imgNode != nil {
			return []ptBlock{c.image(imgNode, b.attrs)}, true
		}
		if u, _ := b.attrs["mediaUrl"].(string); u != "" {
			return []ptBlock{c.imageBlock(ImageRef{URL: u, ID: intAttr(b.attrs, "mediaId")}, "")}, true
		}
		return nil, true
	})
	if !ok {
		return
	}
	var img ptBlock
	if len(media) > 0 {
		img = media[0]
	}
	right, _ := b.attrs["mediaPosition"].(string)
	if img != nil && right != "right" {
		c.body = append(c.body, img)
	}
	mediaImages := slices.Clone(c.images[n:])
	if right == "right" {
		c.images = c.images[:n]
	}
	for _, inner := range b.inner {
		c.block(inner)
	}
	if img != nil && right == "right" {
		c.body = append(c.body, img)
		c.images = append(c.images, mediaImages...)
	}
}

// image builds an image block from an <img>. blockAttrs, when set, supplies
// the attachment ID the way core/image and core/media-text record it.
func (c *converter) image(e *html.Node, blockAttrs map[string]any) ptBlock {
	ref := ImageRef{
		URL:    strings.TrimSpace(attr(e, "src")),
		Alt:    attr(e, "alt"),
		Width:  atoiPx(attr(e, "width")),
		Height: atoiPx(attr(e, "height")),
	}
	ref.ID = imageID(e)
	if ref.ID == 0 {
		ref.ID = intAttr(blockAttrs, "id")
		if ref.ID == 0 {
			ref.ID = intAttr(blockAttrs, "mediaId")
		}
	}
	return c.imageBlock(ref, "")
}

func (c *converter) imageBlock(ref ImageRef, caption string) ptBlock {
	c.images = append(c.images, ref)
	src, width, height := ref.URL, ref.Width, ref.Height
	if c.opts.ResolveImage != nil {
		if m, ok := c.opts.ResolveImage(ref); ok {
			src = m.Src
			if m.Width > 0 && m.Height > 0 {
				width, height = m.Width, m.Height
			}
		} else {
			c.unresolvedImages++
		}
	}
	blk := ptBlock{"_type": "image", "_key": c.key(), "src": src, "alt": ref.Alt}
	if width > 0 && height > 0 {
		blk["width"] = width
		blk["height"] = height
	}
	if caption != "" {
		blk["caption"] = caption
	}
	return blk
}

// countShortcodes records shortcodes in the text of kept blocks; they are not
// expanded. Blocks kept as HTML are listed under Fallbacks instead.
func (c *converter) countShortcodes(out []ptBlock) {
	for _, b := range out {
		if b["_type"] != "block" {
			continue
		}
		for _, ch := range anySlice(b["children"]) {
			s, _ := ch.(ptBlock)
			text, _ := s["text"].(string)
			for _, m := range shortcodeRe.FindAllStringSubmatch(text, -1) {
				c.shortcodes[m[1]]++
			}
		}
	}
}

var shortcodeRe = regexp.MustCompile(`\[([a-zA-Z][a-zA-Z0-9_-]*)(?:\s[^\[\]]*)?/?\]`)

func parseFragment(markup string) []*html.Node {
	body := &html.Node{Type: html.ElementNode, Data: "body", DataAtom: atom.Body}
	nodes, err := html.ParseFragment(strings.NewReader(markup), body)
	if err != nil {
		// The reader is a string, so this is markup the parser refuses, such
		// as elements nested more than 512 deep. The walker cannot convert the
		// marker node returned instead, so the block is kept as HTML.
		return []*html.Node{{Type: html.ElementNode, Data: unparsedData, Namespace: unparsedData}}
	}
	return nodes
}

const unparsedData = "sill-unparsed"

// isUnparsed reports whether n is the marker parseFragment returns for markup
// it could not parse.
func isUnparsed(n *html.Node) bool {
	return n.Type == html.ElementNode && n.Namespace == unparsedData
}

// walkNodes visits nodes of every type depth first; visit returns false to
// skip a node's children.
func walkNodes(n *html.Node, visit func(*html.Node) bool) {
	if !visit(n) {
		return
	}
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		walkNodes(ch, visit)
	}
}

// walkElements visits element nodes depth first; visit returns false to skip
// an element's children.
func walkElements(n *html.Node, visit func(*html.Node) bool) {
	if n.Type == html.ElementNode && !visit(n) {
		return
	}
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		walkElements(ch, visit)
	}
}

func textContent(n *html.Node) string {
	if n.Type == html.TextNode {
		return n.Data
	}
	var sb strings.Builder
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		if ch.Type == html.ElementNode && ch.DataAtom == atom.Br {
			sb.WriteString("\n")
			continue
		}
		sb.WriteString(textContent(ch))
	}
	return sb.String()
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Namespace == "" && a.Key == key {
			return a.Val
		}
	}
	return ""
}

func hasClass(n *html.Node, class string) bool {
	return n != nil && n.Type == html.ElementNode && slices.Contains(strings.Fields(attr(n, "class")), class)
}

func enclosingFigure(n *html.Node) *html.Node {
	for p := n.Parent; p != nil; p = p.Parent {
		if p.DataAtom == atom.Figure {
			return p
		}
	}
	return nil
}

func figcaptionOf(fig *html.Node) string {
	for ch := fig.FirstChild; ch != nil; ch = ch.NextSibling {
		if ch.DataAtom == atom.Figcaption {
			return strings.TrimSpace(collapse(textContent(ch)))
		}
	}
	return ""
}

func intAttr(attrs map[string]any, key string) int {
	if n, ok := attrs[key].(float64); ok && n > 0 && n == float64(int(n)) {
		return int(n)
	}
	return 0
}

// atoiPx reads "300" or "300px"; anything else is unknown (0).
func atoiPx(s string) int {
	n, err := strconv.Atoi(strings.TrimSuffix(strings.TrimSpace(s), "px"))
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

func isSpaceOrControl(r rune) bool {
	return r <= ' ' || r == 0x7f
}
