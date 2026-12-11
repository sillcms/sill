package gutenberg

import (
	"net/url"
	"path"
	"slices"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"gocms/api/internal/content"
)

// walker turns HTML into Portable Text blocks. Inline content gathers into the
// current text block; a block element ends it. ok turns false on an element
// Sill has no block for, and the caller then keeps the markup as HTML.
type walker struct {
	c        *converter
	out      []ptBlock
	spans    []span
	defs     []any
	marks    []string
	style    string
	listItem string
	level    int
	preserve bool
	ok       bool
	// links holds the hrefs of the links being walked, innermost last.
	links []string
	// mediaLinks is set when the block says its image links to the image
	// file or attachment page, a link Sill can drop without losing content.
	mediaLinks bool
}

type span struct {
	text  string
	marks []string
}

var decorators = map[atom.Atom]string{
	atom.Strong: "strong", atom.B: "strong",
	atom.Em: "em", atom.I: "em",
	atom.Code: "code", atom.Kbd: "code", atom.Samp: "code", atom.Tt: "code",
	atom.U: "underline",
}

// Inline elements whose formatting Sill cannot show: their text is kept.
var plainInline = map[atom.Atom]bool{
	atom.Span: true, atom.S: true, atom.Del: true, atom.Strike: true, atom.Ins: true, atom.Mark: true,
	atom.Sup: true, atom.Sub: true, atom.Small: true, atom.Big: true, atom.Abbr: true, atom.Acronym: true,
	atom.Time: true, atom.Q: true, atom.Font: true, atom.Var: true, atom.Dfn: true, atom.Label: true,
	atom.Bdi: true, atom.Bdo: true, atom.Data: true, atom.Wbr: true,
}

// Block containers whose own box has no Sill equivalent but whose content does.
var containers = map[atom.Atom]bool{
	atom.P: true, atom.Div: true, atom.Section: true, atom.Article: true, atom.Header: true,
	atom.Footer: true, atom.Main: true, atom.Aside: true, atom.Figure: true, atom.Center: true,
	atom.Address: true, atom.Nav: true, atom.Dl: true, atom.Dt: true, atom.Dd: true, atom.Hgroup: true,
}

var headingStyles = map[atom.Atom]string{
	atom.H1: "h2", atom.H2: "h2", atom.H3: "h3", atom.H4: "h4", atom.H5: "h4", atom.H6: "h4",
}

// isBlockElement reports whether a top-level classic element ends a paragraph.
func isBlockElement(a atom.Atom) bool {
	if containers[a] || headingStyles[a] != "" {
		return true
	}
	switch a {
	case atom.Blockquote, atom.Ul, atom.Ol, atom.Li, atom.Pre, atom.Hr, atom.Table, atom.Figcaption,
		atom.Iframe, atom.Script, atom.Style, atom.Video, atom.Audio, atom.Object, atom.Embed,
		atom.Form, atom.Details, atom.Svg, atom.Canvas, atom.Noscript:
		return true
	}
	return false
}

func (w *walker) node(n *html.Node) {
	switch n.Type {
	case html.TextNode:
		w.text(n.Data)
		return
	case html.ElementNode:
	default:
		return // comments such as <!--more--> carry no text
	}
	a := n.DataAtom
	switch {
	case decorators[a] != "":
		w.withMark(decorators[a], n)
	case a == atom.A:
		w.link(n)
	case plainInline[a]:
		w.children(n)
	case a == atom.Br:
		w.spans = append(w.spans, span{text: "\n", marks: slices.Clone(w.marks)})
	case a == atom.Img:
		// An image block has no link, so a linked image would lose its
		// destination; only a link to the image itself may be dropped.
		if len(w.links) > 0 && !w.mediaLinks && !isMediaLink(w.links[len(w.links)-1]) {
			w.ok = false
			return
		}
		w.flush()
		if attr(n, "src") != "" {
			w.out = append(w.out, w.c.image(n, nil))
		}
	case headingStyles[a] != "":
		w.block(func() {
			saved := w.style
			w.style = headingStyles[a]
			w.children(n)
			w.flush()
			w.style = saved
		})
	case a == atom.Blockquote:
		w.block(func() {
			saved := w.style
			w.style = "blockquote"
			w.children(n)
			w.flush()
			w.style = saved
		})
	case a == atom.Cite && w.style == "blockquote":
		w.flush()
		w.text("— ")
		w.children(n)
		w.flush()
	case a == atom.Cite:
		w.children(n)
	case a == atom.Ul || a == atom.Ol:
		w.block(func() {
			savedItem, savedLevel := w.listItem, w.level
			w.listItem = "bullet"
			if a == atom.Ol {
				w.listItem = "number"
			}
			w.level++
			w.children(n)
			w.flush()
			w.listItem, w.level = savedItem, savedLevel
		})
	case a == atom.Li:
		w.block(func() {
			savedItem, savedLevel := w.listItem, w.level
			if w.listItem == "" {
				w.listItem, w.level = "bullet", 1
			}
			w.children(n)
			w.flush()
			w.listItem, w.level = savedItem, savedLevel
		})
	case a == atom.Pre:
		w.flush()
		w.code(n)
	case a == atom.Hr:
		w.flush()
		w.out = append(w.out, ptBlock{"_type": "divider", "_key": w.c.key()})
	case a == atom.Figcaption:
		w.flush()
		w.caption(n)
	case a == atom.Table:
		w.flush()
		w.table(n)
	case containers[a]:
		w.block(func() { w.children(n) })
	default:
		w.ok = false
	}
}

func (w *walker) block(fn func()) {
	w.flush()
	fn()
	w.flush()
}

func (w *walker) children(n *html.Node) {
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		w.node(ch)
	}
}

func (w *walker) withMark(mark string, n *html.Node) {
	w.marks = append(w.marks, mark)
	w.children(n)
	w.marks = w.marks[:len(w.marks)-1]
}

func (w *walker) link(n *html.Node) {
	href := strings.TrimSpace(attr(n, "href"))
	if href == "" {
		w.children(n)
		return
	}
	// A target the public API would refuse (javascript:, data:, a relative
	// path) keeps the block as imported HTML for an editor to review.
	if !content.ValidLinkHref(href) {
		w.ok = false
		return
	}
	k := w.c.key()
	w.defs = append(w.defs, ptBlock{"_type": "link", "_key": k, "href": href})
	w.links = append(w.links, href)
	w.withMark(k, n)
	w.links = w.links[:len(w.links)-1]
}

func (w *walker) text(s string) {
	if !w.preserve {
		s = collapse(s)
	}
	if s == "" {
		return
	}
	w.spans = append(w.spans, span{text: s, marks: slices.Clone(w.marks)})
}

// flush ends the current text block, if it holds any text.
func (w *walker) flush() {
	spans := mergeSpans(w.spans)
	if !w.preserve {
		spans = trimSpans(spans)
	}
	if len(spans) > 0 && w.preserve {
		spans[0].text = strings.TrimLeft(spans[0].text, "\n")
		spans[len(spans)-1].text = strings.TrimRight(spans[len(spans)-1].text, "\n")
		spans = slices.DeleteFunc(spans, func(s span) bool { return s.text == "" })
	}
	w.spans = nil
	defs := w.defs
	w.defs = nil
	if len(spans) == 0 {
		return
	}
	children := make([]any, 0, len(spans))
	used := map[string]bool{}
	for _, s := range spans {
		w.c.countShortcodes(s.text)
		marks := make([]any, len(s.marks))
		for i, m := range s.marks {
			marks[i] = m
			used[m] = true
		}
		children = append(children, ptBlock{"_type": "span", "_key": w.c.key(), "text": s.text, "marks": marks})
	}
	markDefs := []any{}
	for _, d := range defs {
		if used[d.(ptBlock)["_key"].(string)] {
			markDefs = append(markDefs, d)
		}
	}
	blk := ptBlock{"_type": "block", "_key": w.c.key(), "style": w.style, "markDefs": markDefs, "children": children}
	if w.listItem != "" {
		blk["listItem"] = w.listItem
		blk["level"] = w.level
		blk["style"] = "normal"
	}
	w.out = append(w.out, blk)
}

func mergeSpans(spans []span) []span {
	var out []span
	for _, s := range spans {
		if n := len(out); n > 0 && slices.Equal(out[n-1].marks, s.marks) {
			out[n-1].text += s.text
			continue
		}
		out = append(out, s)
	}
	return out
}

// trimSpans drops the spaces collapsing left at the block's edges and around
// line breaks, then drops spans left empty.
func trimSpans(spans []span) []span {
	for i := range spans {
		t := spans[i].text
		t = strings.ReplaceAll(t, " \n", "\n")
		t = strings.ReplaceAll(t, "\n ", "\n")
		spans[i].text = t
	}
	for i := 1; i < len(spans); i++ {
		if strings.HasSuffix(spans[i-1].text, "\n") || strings.HasSuffix(spans[i-1].text, " ") {
			spans[i].text = strings.TrimLeft(spans[i].text, " ")
		}
		if strings.HasPrefix(spans[i].text, "\n") {
			spans[i-1].text = strings.TrimRight(spans[i-1].text, " ")
		}
	}
	if len(spans) > 0 {
		spans[0].text = strings.TrimLeft(spans[0].text, " \n")
		last := len(spans) - 1
		spans[last].text = strings.TrimRight(spans[last].text, " \n")
	}
	return slices.DeleteFunc(spans, func(s span) bool { return s.text == "" })
}

// collapse folds runs of HTML whitespace into one space.
func collapse(s string) string {
	var sb strings.Builder
	space := false
	for _, r := range s {
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '\f' {
			space = true
			continue
		}
		if space {
			sb.WriteByte(' ')
			space = false
		}
		sb.WriteRune(r)
	}
	if space {
		sb.WriteByte(' ')
	}
	return sb.String()
}

// code keeps a <pre> exactly, with a language from a "language-x" class.
func (w *walker) code(pre *html.Node) {
	code := strings.TrimSuffix(strings.TrimPrefix(textContent(pre), "\n"), "\n")
	blk := ptBlock{"_type": "code", "_key": w.c.key(), "code": code}
	for _, n := range []*html.Node{pre, pre.FirstChild} {
		if n == nil || n.Type != html.ElementNode {
			continue
		}
		for _, cls := range strings.Fields(attr(n, "class")) {
			if lang, ok := strings.CutPrefix(cls, "language-"); ok && lang != "" {
				blk["language"] = lang
			}
		}
	}
	w.out = append(w.out, blk)
}

// caption sets the caption of the image just emitted, or else keeps the text
// as a paragraph so it is not lost. Captions are plain strings, so a caption
// holding a link or an image keeps the block as HTML.
func (w *walker) caption(n *html.Node) {
	if !plainCell(n) {
		w.ok = false
		return
	}
	text := strings.TrimSpace(collapse(textContent(n)))
	if text == "" {
		return
	}
	if k := len(w.out); k > 0 {
		last := w.out[k-1]
		if _, has := last["caption"]; !has && (last["_type"] == "image" || last["_type"] == "gallery") {
			last["caption"] = text
			return
		}
	}
	saved := w.style
	w.style = "normal"
	w.spans = append(w.spans, span{text: text})
	w.flush()
	w.style = saved
}

// table converts a table only when the cells are plain text: Sill table cells
// are strings, so merged cells, links, images or nested blocks would be lost.
func (w *walker) table(t *html.Node) {
	var rows []any
	headerRow := false
	var caption string
	var addRows func(n *html.Node, head bool)
	addRows = func(n *html.Node, head bool) {
		for ch := n.FirstChild; ch != nil && w.ok; ch = ch.NextSibling {
			if ch.Type != html.ElementNode {
				continue
			}
			switch ch.DataAtom {
			case atom.Thead:
				addRows(ch, len(rows) == 0)
			case atom.Tbody, atom.Tfoot:
				addRows(ch, false)
			case atom.Caption:
				if !plainCell(ch) {
					w.ok = false
					return
				}
				caption = strings.TrimSpace(collapse(textContent(ch)))
			case atom.Tr:
				cells, allTH, ok := tableCells(ch)
				if !ok {
					w.ok = false
					return
				}
				if len(rows) == 0 && (head || allTH) {
					headerRow = true
				}
				rows = append(rows, ptBlock{"_key": w.c.key(), "cells": cells})
			case atom.Colgroup:
			default:
				w.ok = false
				return
			}
		}
	}
	addRows(t, false)
	if !w.ok || len(rows) == 0 {
		w.ok = false
		return
	}
	blk := ptBlock{"_type": "table", "_key": w.c.key(), "rows": rows}
	if headerRow {
		blk["headerRow"] = true
	}
	w.out = append(w.out, blk)
	if caption != "" {
		w.spans = append(w.spans, span{text: caption})
		w.flush()
	}
}

func tableCells(tr *html.Node) ([]any, bool, bool) {
	var cells []any
	allTH := true
	for td := tr.FirstChild; td != nil; td = td.NextSibling {
		if td.Type != html.ElementNode {
			continue
		}
		if td.DataAtom != atom.Td && td.DataAtom != atom.Th {
			return nil, false, false
		}
		if merged(td) || !plainCell(td) {
			return nil, false, false
		}
		allTH = allTH && td.DataAtom == atom.Th
		cells = append(cells, strings.TrimSpace(collapse(strings.ReplaceAll(textContent(td), "\n", " "))))
	}
	return cells, allTH && len(cells) > 0, len(cells) > 0
}

func merged(td *html.Node) bool {
	for _, k := range []string{"colspan", "rowspan"} {
		if v := strings.TrimSpace(attr(td, k)); v != "" && v != "1" {
			return true
		}
	}
	return false
}

// isMediaLink reports whether href points at an image file or a WordPress
// attachment page: the "link to media file" and "link to attachment page"
// choices, which a Sill image block can drop without losing anything.
func isMediaLink(href string) bool {
	u, err := url.Parse(href)
	if err != nil {
		return false
	}
	if u.Query().Has("attachment_id") {
		return true
	}
	switch strings.ToLower(path.Ext(u.Path)) {
	case ".jpg", ".jpeg", ".png", ".gif", ".webp", ".avif", ".svg", ".bmp", ".tif", ".tiff", ".heic":
		return true
	}
	return false
}

// plainCell reports whether a cell's content survives as a plain string.
// Text formatting is dropped; links, images and blocks are not allowed.
func plainCell(td *html.Node) bool {
	ok := true
	for ch := td.FirstChild; ch != nil; ch = ch.NextSibling {
		walkElements(ch, func(e *html.Node) bool {
			if decorators[e.DataAtom] == "" && !plainInline[e.DataAtom] && e.DataAtom != atom.Br {
				ok = false
				return false
			}
			return true
		})
	}
	return ok
}
