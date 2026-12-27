package content

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// The kinds of mdBlock. A block of the kind mdRaw is stored JSON that Markdown
// cannot express.
const (
	mdText    = "text"
	mdCode    = "code"
	mdImage   = "image"
	mdDivider = "divider"
	mdRaw     = "raw"
)

// mdMarks is how a piece of text is formatted. href is "" outside a link.
type mdMarks struct {
	strong, em, underline, code bool
	href                        string
}

type mdSpan struct {
	text string
	mdMarks
}

type mdSize struct{ width, height int }

// mdBlock is a body block as Markdown sees it. Stored blocks that differ only
// in their keys, or in how their text is cut into spans, give equal mdBlocks.
type mdBlock struct {
	kind string
	// style, listItem, level and spans belong to mdText. level is 0 outside a list.
	style, listItem string
	level           int
	spans           []mdSpan
	code, language  string
	src, alt        string
	size            mdSize
	raw             json.RawMessage
}

// mdBody is what a Markdown text holds, with a count of what it lost.
type mdBody struct {
	blocks []mdBlock
	// lostLinks had an address the site does not link to, and lostImages were
	// left as a link or as their alt text.
	lostLinks, lostImages int
	// keptHTML counts the HTML blocks kept for review, lostTags the HTML tags
	// taken out of a text.
	keptHTML, lostTags int
}

const (
	// mdMaxDepth is the deepest nesting of quotes and lists that is read as
	// such: a list as deep as a body can have, in a quote. A list level counts
	// twice, once for the list and once for its item. Reading a line takes time
	// in proportion to it.
	mdMaxDepth = 2 * MaxListLevel
	// mdMaxMarkers is the most characters that can start or end formatting in
	// one paragraph. The parser may read the rest of the paragraph once for each
	// of them, so without a limit a file of 1 MB could take minutes. Formatting
	// inside other formatting can be as many levels deep, because inline calls
	// itself for each.
	mdMaxMarkers = 1000
	// mdRunMarker is how many characters of one run of *, _ or ` count as one
	// marker. A run opens a level of formatting for every two of them, and the
	// parser can go through all levels again for each link around them.
	mdRunMarker = 10
	// mdMaxLines is the most lines in one paragraph. For every line that a link's
	// text or title runs over, the parser goes through all lines after it.
	mdMaxLines = 5000
	// mdMaxWork bounds what the markers of a file can cost together, in steps of
	// about a nanosecond. For one marker the parser can read the paragraph twice,
	// or go through its lines once for each line, as for a link's title. In a
	// short paragraph a marker costs up to mdMarkerWork: a link's label can be
	// 999 bytes, and the levels of formatting around it are gone through again.
	mdMaxWork    = 1_000_000_000
	mdMarkerWork = 5000
	// mdMaxZipWork is mdMaxWork for all entries of one zip together.
	mdMaxZipWork = 10 * mdMaxWork
	// mdMaxRead is the most bytes that are read out of one file: every text, and
	// an address each time a link or image names it and again for each piece of
	// text in the link. The file itself can hold an address once for all of them.
	mdMaxRead = 2 * MaxBodyBytes

	mdCrowdedProblem = "the paragraph has too much formatting to read; split it"
	mdLongProblem    = "the paragraph has too many lines to read; split it"
	mdHeavyProblem   = "the file has too much formatting to read; split its long paragraphs or the file"
	mdLargeProblem   = "the file is too large to read with the address of every link and image written out; split it or use shorter addresses"
)

// mdOutline reads only the block structure of a text, in linear time, and
// mdParser all of it.
var (
	mdOutline = parser.NewParser(parser.WithBlockParsers(mdBlockParsers()...))
	mdParser  = parser.NewParser(parser.WithBlockParsers(mdBlockParsers()...),
		parser.WithInlineParsers(parser.DefaultInlineParsers()...),
		parser.WithParagraphTransformers(parser.DefaultParagraphTransformers()...))
)

func mdBlockParsers() []util.PrioritizedValue {
	list := parser.DefaultBlockParsers()
	for i, p := range list {
		switch p.Value {
		case parser.NewListParser(), parser.NewBlockquoteParser():
			list[i].Value = mdShallowParser{p.Value.(parser.BlockParser)}
		case parser.NewHTMLBlockParser():
			list[i].Value = mdHTMLParser{p.Value.(parser.BlockParser)}
		}
	}
	return list
}

// mdHTMLParser starts no HTML block at a line that mdTagLine matches, as goldmark
// does. But goldmark matches a pattern against all of the line to find that out,
// which takes longer than the rest of reading a long paragraph.
type mdHTMLParser struct{ parser.BlockParser }

// mdTagLine matches a line that goes on after a tag of mdTag. Such a tag starts
// an HTML block only on a line of its own.
var mdTagLine = regexp.MustCompile(`(?i)^ {0,3}</?(strong|b|em|i|u|code|br) */?> *[^ \r\n]`)

func (p mdHTMLParser) Open(parent ast.Node, reader text.Reader, pc parser.Context) (ast.Node, parser.State) {
	if line, _ := reader.PeekLine(); mdTagLine.Match(line) {
		return nil, parser.NoChildren
	}
	return p.BlockParser.Open(parent, reader, pc)
}

// mdShallowParser leaves a quote or list nested deeper than mdMaxDepth as text.
type mdShallowParser struct{ parser.BlockParser }

func (p mdShallowParser) Open(parent ast.Node, reader text.Reader, pc parser.Context) (ast.Node, parser.State) {
	depth := 0
	for n := parent; n != nil; n = n.Parent() {
		depth++
	}
	if depth > mdMaxDepth {
		return nil, parser.NoChildren
	}
	return p.BlockParser.Open(parent, reader, pc)
}

// mdLineEnds ends every line with \n, which is the only line end readMarkdown
// and the front matter know.
var mdLineEnds = strings.NewReplacer("\r\n", "\n", "\r", "\n")

// readMarkdown reads the blocks in source, whose first line is line firstLine
// of the file it comes from. It stops soon after MaxBodyBlocks blocks, more
// than a save accepts.
func readMarkdown(source []byte, firstLine int) (mdBody, error) {
	work := int64(mdMaxWork)
	return readMarkdownWithin(source, firstLine, &work)
}

// readMarkdownWithin is readMarkdown for one of several texts that share work,
// what is left of mdMaxWork for them. A text that passes a limit before it is
// parsed takes nothing from it.
func readMarkdownWithin(source []byte, firstLine int, work *int64) (mdBody, error) {
	budget := mdMaxRead
	r := mdReader{source: source, firstLine: firstLine, budget: &budget}
	spent, at, problem := mdCrowded(mdOutline.Parse(text.NewReader(source)), source, *work)
	if problem != "" {
		return mdBody{}, r.refuse(at, problem)
	}
	*work -= spent
	r.blocks(mdParser.Parse(text.NewReader(source)).FirstChild(), "normal", 0)
	return r.body, r.err
}

// mdCrowded returns where the first text that passes mdMaxMarkers, mdMaxLines or,
// with the texts before it, maxWork starts, and which it is. problem is ""
// without one, and work what the markers of all texts can cost.
func mdCrowded(doc ast.Node, source []byte, maxWork int64) (work int64, at int, problem string) {
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering || n.Type() != ast.TypeBlock || n.IsRaw() {
			return ast.WalkContinue, nil
		}
		markers, size := 0, 0
		lines := n.Lines()
		for i := range lines.Len() {
			segment := lines.At(i)
			markers += mdMarkers(segment.Value(source))
			size += segment.Len()
		}
		work += int64(markers) * int64(max(lines.Len()*lines.Len(), 2*size, mdMarkerWork))
		switch {
		case markers > mdMaxMarkers:
			problem = mdCrowdedProblem
		case lines.Len() > mdMaxLines:
			problem = mdLongProblem
		case work > maxWork:
			problem = mdHeavyProblem
		default:
			return ast.WalkContinue, nil
		}
		at = lines.At(0).Start
		return ast.WalkStop, nil
	})
	return work, at, problem
}

func mdMarkers(line []byte) int {
	n := 0
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case '\\':
			i++
		case '[', ']', '<':
			n++
		case '*', '_', '`':
			start := i
			for i+1 < len(line) && line[i+1] == line[i] {
				i++
			}
			n += 1 + (i-start)/mdRunMarker
		}
	}
	return n
}

// mdReader turns a parsed text into blocks.
type mdReader struct {
	source    []byte
	firstLine int
	body      mdBody
	err       error

	// The text block being read: spans are its pieces, and tags counts the open
	// HTML tags that stand for a mark. split says that an image cut it in two.
	block mdBlock
	spans []mdPiece
	tags  map[string]int
	split bool
	// depth is how many calls of inline are open.
	depth int
	// budget is what is left of mdMaxRead. Every reader made for a file shares it.
	budget *int
}

type mdPiece struct {
	text []byte
	mdMarks
}

func (r *mdReader) refuse(at int, problem string) error {
	line := r.firstLine + bytes.Count(r.source[:at], []byte("\n"))
	return ValidationError{Msg: fmt.Sprintf("line %d: %s", line, problem), Field: "body"}
}

// spend takes n bytes that are about to be read from the budget. ok is false
// when it has fewer left, which makes inline refuse the file.
func (r *mdReader) spend(n int) (ok bool) {
	*r.budget -= n
	return *r.budget >= 0
}

func (r *mdReader) add(b mdBlock) { r.body.blocks = append(r.body.blocks, b) }

// blocks reads n and the siblings after it. style is what a paragraph becomes,
// and level the list level they are in.
func (r *mdReader) blocks(n ast.Node, style string, level int) {
	for ; n != nil && r.err == nil && len(r.body.blocks) <= MaxBodyBlocks; n = n.NextSibling() {
		switch n := n.(type) {
		case *ast.Paragraph, *ast.TextBlock:
			r.begin(mdBlock{kind: mdText, style: style})
			r.inline(n, mdMarks{})
			r.end()
		case *ast.Heading:
			// The page title is the only h1, as in the editor.
			r.begin(mdBlock{kind: mdText, style: "h" + strconv.Itoa(max(2, min(n.Level, 4)))})
			r.inline(n, mdMarks{})
			r.end()
		case *ast.Blockquote:
			r.blocks(n.FirstChild(), "blockquote", 0)
		case *ast.List:
			r.list(n, level+1)
		case *ast.FencedCodeBlock:
			r.add(mdBlock{kind: mdCode, code: r.lines(n), language: string(n.Language(r.source))})
		case *ast.CodeBlock:
			r.add(mdBlock{kind: mdCode, code: r.lines(n)})
		case *ast.ThematicBreak:
			r.add(mdBlock{kind: mdDivider})
		case *ast.HTMLBlock:
			r.html(n)
		}
	}
}

// lines is the text of a code block without its last line break.
func (r *mdReader) lines(n ast.Node) string {
	return strings.TrimSuffix(string(n.Lines().Value(r.source)), "\n")
}

func (r *mdReader) list(list *ast.List, level int) {
	kind := "bullet"
	if list.IsOrdered() {
		kind = "number"
	}
	for item := list.FirstChild(); item != nil && r.err == nil && len(r.body.blocks) <= MaxBodyBlocks; item = item.NextSibling() {
		b := mdBlock{kind: mdText, style: "normal", listItem: kind, level: min(level, MaxListLevel)}
		child := item.FirstChild()
		if child == nil || child.Kind() == ast.KindList {
			r.add(b)
		} else if isMarkdownText(child) {
			// An item is one block, so its paragraphs become lines of it.
			r.begin(b)
			for first := true; child != nil && isMarkdownText(child); child = child.NextSibling() {
				if !first {
					r.text("\n", mdMarks{})
				}
				first = false
				r.inline(child, mdMarks{})
			}
			r.end()
		}
		r.blocks(child, "normal", level)
	}
}

func isMarkdownText(n ast.Node) bool {
	return n.Kind() == ast.KindParagraph || n.Kind() == ast.KindTextBlock
}

// mdStoredBlock is the comment that carries the JSON of a block Markdown
// cannot express.
var mdStoredBlock = regexp.MustCompile(`(?s)^<!--\s*sill:block\s(.*)-->$`)

func (r *mdReader) html(n *ast.HTMLBlock) {
	markup := string(n.Lines().Value(r.source))
	if n.HasClosure() {
		markup += string(n.ClosureLine.Value(r.source))
	}
	markup = strings.TrimSpace(markup)
	if m := mdStoredBlock.FindStringSubmatch(markup); m != nil {
		var block map[string]any
		if err := json.Unmarshal([]byte(m[1]), &block); err != nil || block == nil {
			r.err = r.refuse(n.Pos(), "the sill:block comment does not hold a JSON object")
			return
		}
		r.add(mdBlock{kind: mdRaw, raw: json.RawMessage(m[1])})
		return
	}
	if isHTMLComment(markup) {
		return
	}
	raw, err := json.Marshal(map[string]string{"_type": ImportedHTMLType, "html": markup, "blockName": "markdown"})
	if err != nil {
		r.err = err
		return
	}
	r.body.keptHTML++
	r.add(mdBlock{kind: mdRaw, raw: raw})
}

func isHTMLComment(markup string) bool {
	return strings.HasPrefix(markup, "<!--") && strings.Index(markup, "-->") == len(markup)-len("-->")
}

func (r *mdReader) begin(b mdBlock) {
	r.block, r.spans, r.tags, r.split = b, nil, map[string]int{}, false
}

func (r *mdReader) end() {
	if r.split && len(r.spans) > 0 {
		r.spans[0].text = bytes.TrimLeft(r.spans[0].text, " \n")
	}
	r.block.spans = mdNormalSpans(r.spans)
	// Without text, a paragraph or the rest beside an image is nothing, while a
	// heading or a list item is an empty one.
	paragraph := r.block.listItem == "" && !strings.HasPrefix(r.block.style, "h")
	if len(r.block.spans) > 0 || !r.split && !paragraph {
		r.add(r.block)
	}
}

func (r *mdReader) text(s string, marks mdMarks) {
	for _, d := range mdDecorators {
		if r.tags[d.tag] > 0 {
			*d.flag(&marks) = true
		}
	}
	last := len(r.spans) - 1
	if last < 0 || r.spans[last].mdMarks != marks {
		if r.spend(len(marks.href) + len(s)) {
			r.spans = append(r.spans, mdPiece{[]byte(s), marks})
		}
	} else if r.spend(len(s)) {
		r.spans[last].text = append(r.spans[last].text, s...)
	}
}

// address resolves the address of a link or image.
func (r *mdReader) address(raw []byte) string {
	if !r.spend(len(raw)) {
		return ""
	}
	return mdUnescape(raw)
}

func (r *mdReader) inline(parent ast.Node, marks mdMarks) {
	if r.depth > mdMaxMarkers {
		r.err = r.refuse(parent.Pos(), mdCrowdedProblem)
		return
	}
	r.depth++
	defer func() { r.depth-- }()
	for n := parent.FirstChild(); n != nil && r.err == nil; n = n.NextSibling() {
		switch n := n.(type) {
		case *ast.Text:
			r.text(mdUnescape(n.Segment.Value(r.source)), marks)
			if n.HardLineBreak() {
				r.text("\n", marks)
			} else if n.SoftLineBreak() {
				r.text(" ", marks)
			}
		case *ast.String:
			r.text(string(n.Value), marks)
		case *ast.CodeSpan:
			marks := marks
			marks.code = true
			for c := n.FirstChild(); c != nil; c = c.NextSibling() {
				if t, ok := c.(*ast.Text); ok {
					r.text(strings.ReplaceAll(string(t.Segment.Value(r.source)), "\n", " "), marks)
				}
			}
		case *ast.Emphasis:
			marks := marks
			marks.strong = marks.strong || n.Level == 2
			marks.em = marks.em || n.Level == 1
			r.inline(n, marks)
		case *ast.Link:
			r.inline(n, r.linked(marks, r.address(n.Destination)))
		case *ast.AutoLink:
			href := string(n.URL(r.source))
			if n.AutoLinkType == ast.AutoLinkEmail {
				href = "mailto:" + href
			}
			r.text(string(n.Label(r.source)), r.linked(marks, href))
		case *ast.Image:
			r.image(n, marks)
		case *ast.RawHTML:
			r.tag(string(n.Segments.Value(r.source)), marks)
		}
		if r.err == nil && *r.budget < 0 {
			r.err = r.refuse(parent.Pos(), mdLargeProblem)
		}
	}
}

func (r *mdReader) linked(marks mdMarks, href string) mdMarks {
	if ValidLinkHref(href) {
		marks.href = href
	} else {
		r.body.lostLinks++
	}
	return marks
}

// mdImageSize is the title of an image whose size the media library cannot tell.
var mdImageSize = regexp.MustCompile(`^([1-9][0-9]{0,5})x([1-9][0-9]{0,5})$`)

// image adds an image from the media library as a block of its own, which cuts
// the text around it in two. Any other image leaves a link to it.
func (r *mdReader) image(n *ast.Image, marks mdMarks) {
	src, alt := r.address(n.Destination), r.plain(n)
	if !r.spend(len(n.Title)) {
		return
	}
	if !ValidImageSrc(src) {
		r.body.lostImages++
		if marks.href == "" && ValidLinkHref(src) {
			marks.href = src
		}
		if alt == "" && marks.href != "" {
			alt = src
		}
		r.text(alt, marks)
		return
	}
	b := mdBlock{kind: mdImage, src: src, alt: alt}
	if m := mdImageSize.FindStringSubmatch(string(n.Title)); m != nil {
		b.size.width, _ = strconv.Atoi(m[1])
		b.size.height, _ = strconv.Atoi(m[2])
	}
	if last := len(r.spans) - 1; last >= 0 {
		r.spans[last].text = bytes.TrimRight(r.spans[last].text, " \n")
	}
	if len(mdNormalSpans(r.spans)) == 0 {
		r.split = true
	}
	r.end()
	r.add(b)
	r.block.listItem, r.block.level = "", 0
	r.spans, r.split = nil, true
}

// plain is the text in n without its formatting.
func (r *mdReader) plain(n ast.Node) string {
	inner := mdReader{source: r.source, firstLine: r.firstLine, depth: r.depth, budget: r.budget}
	inner.begin(mdBlock{})
	inner.inline(n, mdMarks{})
	r.err = inner.err
	var b strings.Builder
	for _, span := range inner.spans {
		b.Write(span.text)
	}
	return b.String()
}

var mdTag = regexp.MustCompile(`(?i)^<(/?)(strong|b|em|i|u|code|br)\s*/?>$`)

// tag reads an HTML tag inside a text: the ones that stand for a mark or a line
// break count as that, and any other tag is left out.
func (r *mdReader) tag(markup string, marks mdMarks) {
	m := mdTag.FindStringSubmatch(markup)
	if m == nil {
		if !isHTMLComment(markup) || strings.Contains(markup, "sill:block") {
			r.body.lostTags++
		}
		return
	}
	name := strings.ToLower(m[2])
	switch name {
	case "br":
		r.text("\n", marks)
		return
	case "b":
		name = "strong"
	case "i":
		name = "em"
	}
	if m[1] == "" {
		r.tags[name]++
	} else if r.tags[name] > 0 {
		r.tags[name]--
	}
}

var mdEntity = regexp.MustCompile(`^&(?:#[0-9]{1,7}|#[xX][0-9a-fA-F]{1,6}|[A-Za-z][A-Za-z0-9]{0,31});`)

// mdUnescape resolves the backslash escapes and character references in raw,
// which goldmark leaves to its HTML renderer.
func mdUnescape(raw []byte) string {
	if !bytes.ContainsAny(raw, `\&`) {
		return string(raw)
	}
	out := make([]byte, 0, len(raw))
	for i := 0; i < len(raw); i++ {
		if raw[i] == '\\' && i+1 < len(raw) && util.IsPunct(raw[i+1]) {
			i++
		} else if raw[i] == '&' {
			if entity := mdEntity.Find(raw[i:min(len(raw), i+40)]); entity != nil {
				out = append(out, html.UnescapeString(string(entity))...)
				i += len(entity) - 1
				continue
			}
		}
		out = append(out, raw[i])
	}
	return string(out)
}

// mdNormalSpans merges the pieces of a text that are formatted alike, and
// takes bold and italic off the spaces at the ends of a run, where they show
// nothing and Markdown has no way to write them.
func mdNormalSpans(pieces []mdPiece) []mdSpan {
	var cut []mdSpan
	for _, p := range pieces {
		s := string(p.text)
		core := strings.TrimFunc(s, unicode.IsSpace)
		start := strings.Index(s, core)
		for _, part := range []string{s[:start], core, s[start+len(core):]} {
			if part != "" {
				cut = append(cut, mdSpan{part, p.mdMarks})
			}
		}
	}
	space := func(s mdSpan) bool { return strings.TrimFunc(s.text, unicode.IsSpace) == "" }
	// after[i] is the marks of the first piece behind i that is not a space.
	after := make([]mdMarks, len(cut))
	var next mdMarks
	for i := len(cut) - 1; i >= 0; i-- {
		after[i] = next
		if !space(cut[i]) {
			next = cut[i].mdMarks
		}
	}
	var before mdMarks
	var out []mdSpan
	var text []byte
	flush := func() {
		if len(out) > 0 {
			out[len(out)-1].text = string(text)
		}
	}
	for i, s := range cut {
		if space(s) {
			s.strong = s.strong && before.strong && after[i].strong
			s.em = s.em && before.em && after[i].em
		} else {
			before = s.mdMarks
		}
		if len(out) == 0 || out[len(out)-1].mdMarks != s.mdMarks {
			flush()
			text = text[:0]
			out = append(out, mdSpan{mdMarks: s.mdMarks})
		}
		text = append(text, s.text...)
	}
	flush()
	return out
}

// sizeImages gives each image without a size the one the media library has for
// its file, and leaves a link in place of an image it does not know.
func (b *mdBody) sizeImages(sizes map[string]mdSize) {
	for i, block := range b.blocks {
		if block.kind != mdImage || block.size != (mdSize{}) {
			continue
		}
		if size, ok := sizes[block.src]; ok {
			b.blocks[i].size = size
			continue
		}
		b.lostImages++
		name := block.alt
		if strings.TrimSpace(name) == "" {
			name = block.src
		}
		var marks mdMarks
		if ValidLinkHref(block.src) {
			marks.href = block.src
		}
		b.blocks[i] = mdBlock{kind: mdText, style: "normal", spans: []mdSpan{{name, marks}}}
	}
}

func (b *mdBody) images() []string {
	var list []string
	for _, block := range b.blocks {
		if block.kind == mdImage {
			list = append(list, block.src)
		}
	}
	return list
}

// JSON is the body to store. Its blocks and spans get keys that no block kept
// as JSON has.
func (b *mdBody) JSON() (json.RawMessage, error) {
	used := map[string]bool{}
	for _, block := range b.blocks {
		if block.kind == mdRaw {
			var v any
			if err := json.Unmarshal(block.raw, &v); err != nil {
				return nil, err
			}
			collectKeys(v, used)
		}
	}
	n := 0
	key := func() string {
		for {
			n++
			if k := "m" + strconv.Itoa(n); !used[k] {
				return k
			}
		}
	}
	stored := make([]any, len(b.blocks))
	for i, block := range b.blocks {
		stored[i] = block.stored(key)
	}
	return json.Marshal(stored)
}

func collectKeys(v any, used map[string]bool) {
	switch v := v.(type) {
	case map[string]any:
		if k, ok := v["_key"].(string); ok {
			used[k] = true
		}
		for _, child := range v {
			collectKeys(child, used)
		}
	case []any:
		for _, child := range v {
			collectKeys(child, used)
		}
	}
}

func (b mdBlock) stored(key func() string) any {
	switch b.kind {
	case mdRaw:
		var typed struct {
			Key  *string `json:"_key"`
			Type string  `json:"_type"`
		}
		if json.Unmarshal(b.raw, &typed) == nil && typed.Type == ImportedHTMLType && typed.Key == nil {
			var block map[string]any
			if json.Unmarshal(b.raw, &block) == nil {
				block["_key"] = key()
				return block
			}
		}
		return b.raw
	case mdDivider:
		return map[string]any{"_type": "divider", "_key": key()}
	case mdImage:
		return map[string]any{"_type": "image", "_key": key(), "src": b.src, "alt": b.alt, "width": b.size.width, "height": b.size.height}
	case mdCode:
		block := map[string]any{"_type": "code", "_key": key(), "code": b.code}
		if b.language != "" {
			block["language"] = b.language
		}
		return block
	}
	block := map[string]any{"_type": "block", "_key": key(), "style": b.style}
	if b.listItem != "" {
		block["listItem"], block["level"] = b.listItem, b.level
	}
	links := map[string]string{}
	defs, children := []any{}, []any{}
	for _, span := range b.spans {
		marks := []string{}
		for _, d := range mdDecorators {
			if *d.flag(&span.mdMarks) {
				marks = append(marks, d.name)
			}
		}
		if span.href != "" {
			if links[span.href] == "" {
				links[span.href] = key()
				defs = append(defs, map[string]any{"_type": "link", "_key": links[span.href], "href": span.href})
			}
			marks = append(marks, links[span.href])
		}
		children = append(children, map[string]any{"_type": "span", "_key": key(), "text": span.text, "marks": marks})
	}
	if len(children) == 0 {
		children = append(children, map[string]any{"_type": "span", "_key": key(), "text": "", "marks": []string{}})
	}
	block["markDefs"], block["children"] = defs, children
	return block
}

// mdDecorator is a mark other than a link: the name a span has it under, and
// how it is written, as Markdown (when there is a way) and as an HTML tag.
type mdDecorator struct {
	name, sign, tag string
	flag            func(*mdMarks) *bool
}

var mdDecorators = []mdDecorator{
	{"strong", "**", "strong", func(m *mdMarks) *bool { return &m.strong }},
	{"em", "*", "em", func(m *mdMarks) *bool { return &m.em }},
	{"underline", "", "u", func(m *mdMarks) *bool { return &m.underline }},
	{"code", "`", "code", func(m *mdMarks) *bool { return &m.code }},
}

// markdownBlock reads a stored block, as mdRaw when it holds anything Markdown
// has no form for. It takes the linkedBytes of the block from budget, and reads
// a block with more than that as mdRaw too.
func markdownBlock(raw json.RawMessage, budget *int64) mdBlock {
	kept := mdBlock{kind: mdRaw, raw: raw}
	var b map[string]any
	if err := json.Unmarshal(raw, &b); err != nil {
		return kept
	}
	linked := linkedBytes(b)
	if linked > *budget {
		return kept
	}
	*budget -= linked
	typ, _ := b["_type"].(string)
	if blockProblemOf(typ, b) != nil {
		return kept
	}
	only := func(obj map[string]any, keys ...string) bool {
		for k := range obj {
			if k != "_type" && k != "_key" && !slices.Contains(keys, k) {
				return false
			}
		}
		return true
	}
	str := func(key string) string { s, _ := b[key].(string); return s }
	switch typ {
	case "divider":
		if only(b) {
			return mdBlock{kind: mdDivider}
		}
	case "code", "codeBlock":
		if only(b, "code", "language") {
			return mdBlock{kind: mdCode, code: str("code"), language: str("language")}
		}
		if spans, ok := markdownSpans(b); ok && b["code"] == nil && only(b, "language", "children") {
			var code strings.Builder
			for _, span := range spans {
				if span.mdMarks != (mdMarks{}) {
					return kept
				}
				code.Write(span.text)
			}
			return mdBlock{kind: mdCode, code: code.String(), language: str("language")}
		}
	case "image":
		width, _ := b["width"].(float64)
		height, _ := b["height"].(float64)
		if only(b, "src", "alt", "decorative", "width", "height") && b["decorative"] != true {
			return mdBlock{kind: mdImage, src: str("src"), alt: str("alt"), size: mdSize{int(width), int(height)}}
		}
	case "block":
		if !only(b, "style", "listItem", "level", "markDefs", "children") {
			return kept
		}
		out := mdBlock{kind: mdText, style: str("style"), listItem: str("listItem")}
		if out.style == "" && b["style"] == nil {
			out.style = "normal"
		}
		level, hasLevel := b["level"].(float64)
		switch out.listItem {
		case "bullet", "number":
			if !hasLevel {
				level = 1
			}
			if level < 1 || out.style != "normal" {
				return kept
			}
			out.level = int(level)
		default:
			if b["listItem"] != nil || hasLevel || !slices.Contains([]string{"normal", "blockquote", "h2", "h3", "h4"}, out.style) {
				return kept
			}
		}
		spans, ok := markdownSpans(b)
		if !ok {
			return kept
		}
		out.spans = mdNormalSpans(spans)
		return out
	}
	return kept
}

// markdownSpans reads the text of a stored block; ok is false when it holds
// more than plain links, the marks in mdDecorators and text.
func markdownSpans(b map[string]any) (pieces []mdPiece, ok bool) {
	links := map[string]string{}
	defs, _ := b["markDefs"].([]any)
	for _, raw := range defs {
		def, _ := raw.(map[string]any)
		key, _ := def["_key"].(string)
		href, _ := def["href"].(string)
		if len(def) != 3 || def["_type"] != "link" || !ValidLinkHref(href) || mdDecoratorOf(key) != nil {
			return nil, false
		}
		links[key] = href
	}
	children, _ := b["children"].([]any)
	for _, raw := range children {
		child, _ := raw.(map[string]any)
		text, isText := child["text"].(string)
		if !isText || child["_type"] != nil && child["_type"] != "span" {
			return nil, false
		}
		for k := range child {
			if k != "_type" && k != "_key" && k != "text" && k != "marks" {
				return nil, false
			}
		}
		var marks mdMarks
		names, _ := child["marks"].([]any)
		for _, raw := range names {
			name, _ := raw.(string)
			if href, isLink := links[name]; isLink && marks.href == "" {
				marks.href = href
				continue
			}
			d := mdDecoratorOf(name)
			if d == nil {
				return nil, false
			}
			*d.flag(&marks) = true
		}
		pieces = append(pieces, mdPiece{[]byte(text), marks})
	}
	return pieces, true
}

func mdDecoratorOf(name string) *mdDecorator {
	i := slices.IndexFunc(mdDecorators, func(d mdDecorator) bool { return d.name == name })
	if i < 0 {
		return nil
	}
	return &mdDecorators[i]
}
