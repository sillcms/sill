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
// block. Its html field holds the block's saved markup, or the block comment
// for a dynamic block that saves none; blockName and attrs hold the original
// block name and attributes.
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
	// ResolveImage maps a WordPress image to Sill media. When it is nil or
	// returns false, the image block keeps the WordPress URL and the
	// dimensions from the markup, and the caller rewrites it later.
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
	opts       Options
	body       []ptBlock
	keys       int
	fallbacks  map[string]int
	unwrapped  map[string]int
	shortcodes map[string]int
	images     []ImageRef
}

func (c *converter) key() string {
	c.keys++
	return "k" + strconv.Itoa(c.keys)
}

// try runs a block converter and keeps its output, or keeps the whole block
// as HTML when the converter met something it cannot represent.
func (c *converter) try(b *rawBlock, convert func() ([]ptBlock, bool)) {
	images := len(c.images)
	out, ok := convert()
	if !ok {
		c.images = c.images[:images]
		c.fallback(b)
		return
	}
	c.body = append(c.body, out...)
}

func (c *converter) fallback(b *rawBlock) {
	markup := b.html()
	if strings.TrimSpace(markup) == "" {
		markup = b.comment
	}
	c.body = append(c.body, c.htmlBlock(b.name, b.attrs, strings.TrimSpace(markup)))
	c.fallbacks[b.name]++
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
		c.try(b, func() ([]ptBlock, bool) { return c.embed(b, provider) })
		return
	}
	switch name {
	case "":
		c.classic(b.html())
	case "core/freeform":
		c.classic(b.html())
	case "core/paragraph", "core/heading", "core/list", "core/pullquote", "core/code",
		"core/preformatted", "core/table", "core/separator":
		c.try(b, func() ([]ptBlock, bool) { return c.fromHTML(b.html()) })
	case "core/image":
		c.try(b, func() ([]ptBlock, bool) {
			w := &walker{c: c, style: "normal", ok: true, mediaLinks: mediaLinkTarget(b.attrs, "linkDestination")}
			return w.convert(parseFragment(b.html()))
		})
	case "core/verse":
		c.try(b, func() ([]ptBlock, bool) { return c.verse(b.html()) })
	case "core/quote":
		c.quote(b)
	case "core/gallery":
		c.try(b, func() ([]ptBlock, bool) { return c.gallery(b) })
	case "core/embed":
		c.try(b, func() ([]ptBlock, bool) { return c.embed(b, "") })
	case "core/button":
		c.try(b, func() ([]ptBlock, bool) { return c.button(b.html()) })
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
// HTML instead, so that content is not lost; so is a wrapper with no inner
// blocks that is not empty.
func (c *converter) container(b *rawBlock, unknown bool) {
	if hasOwnContent(b.ownHTML(), 0) {
		c.fallback(b)
		return
	}
	if len(b.inner) == 0 {
		return
	}
	if unknown {
		c.unwrapped[b.name]++
	}
	for _, inner := range b.inner {
		c.block(inner)
	}
}

// hasOwnContent reports whether markup holds text, or an element other than
// a plain wrapper, outside elements named skip.
func hasOwnContent(markup string, skip atom.Atom) bool {
	found := false
	for _, n := range parseFragment(markup) {
		walkNodes(n, func(e *html.Node) bool {
			switch {
			case found:
				return false
			case e.Type == html.TextNode:
				found = strings.TrimSpace(e.Data) != ""
			case e.Type != html.ElementNode:
			case skip != 0 && e.DataAtom == skip:
				return false
			case !containers[e.DataAtom] && e.DataAtom != atom.Span && e.DataAtom != atom.Br && e.DataAtom != atom.Blockquote:
				found = true
			}
			return !found
		})
	}
	return found
}

// mediaLinkTarget reports whether a block's link setting (core/image's
// linkDestination, core/gallery's linkTo) points at the image file or its
// attachment page rather than a custom URL.
func mediaLinkTarget(attrs map[string]any, key string) bool {
	switch v, _ := attrs[key].(string); v {
	case "media", "attachment", "file", "post":
		return true
	}
	return false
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
			images := len(c.images)
			out, ok := c.convertNodes(para)
			if !ok {
				c.images = c.images[:images]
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
			images := len(c.images)
			out, ok := c.convertNodes([]*html.Node{n})
			if !ok {
				c.images = c.images[:images]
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
		c.try(b, func() ([]ptBlock, bool) { return c.fromHTML(b.html()) })
		return
	}
	if hasOwnContent(b.ownHTML(), atom.Cite) {
		c.fallback(b)
		return
	}
	start := len(c.body)
	for _, inner := range b.inner {
		c.block(inner)
	}
	for _, blk := range c.body[start:] {
		if blk["_type"] == "block" && blk["style"] == "normal" && blk["listItem"] == nil {
			blk["style"] = "blockquote"
		}
	}
	if cite := citeText(b.ownHTML()); cite != "" {
		c.body = append(c.body, c.textBlock("blockquote", "— "+cite))
	}
}

func citeText(markup string) string {
	var found string
	for _, n := range parseFragment(markup) {
		walkElements(n, func(e *html.Node) bool {
			if e.DataAtom == atom.Cite {
				found = collapse(textContent(e))
				return false
			}
			return true
		})
	}
	return strings.TrimSpace(found)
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
	// Gallery images and captions have no links: a custom link on an image,
	// or a caption holding a link or image, keeps the gallery as HTML.
	for _, inner := range b.inner {
		if v, _ := inner.attrs["linkDestination"].(string); v != "" && v != "none" && !mediaLinkTarget(inner.attrs, "linkDestination") {
			return nil, false
		}
	}
	mediaLinks := mediaLinkTarget(b.attrs, "linkTo")
	var images []any
	ok := true
	for _, n := range parseFragment(b.html()) {
		walkElements(n, func(e *html.Node) bool {
			if !ok {
				return false
			}
			if isUnparsed(e) || (e.DataAtom == atom.Figcaption && !plainCell(e)) {
				ok = false
				return false
			}
			if e.DataAtom != atom.Img {
				return true
			}
			if a := enclosingLink(e); a != nil && !mediaLinks && !isMediaLink(strings.TrimSpace(attr(a, "href"))) {
				ok = false
				return false
			}
			img := c.image(e, nil)
			if fig := enclosingFigure(e); fig != nil && !hasClass(fig, "wp-block-gallery") {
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
	if u, _ := b.attrs["url"].(string); u != "" {
		alt, _ := b.attrs["alt"].(string)
		c.body = append(c.body, c.imageBlock(ImageRef{URL: u, ID: intAttr(b.attrs, "id"), Alt: alt}, ""))
	}
	if len(b.inner) == 0 {
		// Covers saved before WordPress 5.3 hold their text in the markup.
		c.try(b, func() ([]ptBlock, bool) { return c.coverText(b.html()) })
		return
	}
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
		if a := enclosingLink(imgNode); a != nil && !mediaLinkTarget(b.attrs, "linkDestination") && !isMediaLink(strings.TrimSpace(attr(a, "href"))) {
			c.fallback(b)
			return
		}
	}
	var img ptBlock
	if imgNode != nil {
		img = c.image(imgNode, b.attrs)
	}
	if img == nil {
		if u, _ := b.attrs["mediaUrl"].(string); u != "" {
			img = c.imageBlock(ImageRef{URL: u, ID: intAttr(b.attrs, "mediaId")}, "")
		}
	}
	right, _ := b.attrs["mediaPosition"].(string)
	if img != nil && right != "right" {
		c.body = append(c.body, img)
	}
	for _, inner := range b.inner {
		c.block(inner)
	}
	if img != nil && right == "right" {
		c.body = append(c.body, img)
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
	for _, cls := range strings.Fields(attr(e, "class")) {
		if id, ok := strings.CutPrefix(cls, "wp-image-"); ok {
			ref.ID, _ = strconv.Atoi(id)
		}
	}
	if ref.ID == 0 {
		ref.ID, _ = strconv.Atoi(attr(e, "data-id"))
	}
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
			src, width, height = m.Src, m.Width, m.Height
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

// countShortcodes records shortcodes in converted text; they are not expanded.
func (c *converter) countShortcodes(text string) {
	for _, m := range shortcodeRe.FindAllStringSubmatch(text, -1) {
		c.shortcodes[m[1]]++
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

func enclosingLink(n *html.Node) *html.Node {
	for p := n.Parent; p != nil; p = p.Parent {
		if p.Type == html.ElementNode && p.DataAtom == atom.A && strings.TrimSpace(attr(p, "href")) != "" {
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
