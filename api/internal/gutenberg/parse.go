// Package gutenberg converts WordPress post content (Gutenberg block markup or
// classic HTML) to Sill's Portable Text body. Blocks it cannot convert are kept
// as HTML blocks and reported, so an editor can review them after an import.
package gutenberg

import (
	"encoding/json"
	"strings"
)

// rawBlock is one parsed block, shaped like the output of WordPress's
// block-serialization-default-parser. An empty name is classic (freeform) HTML.
type rawBlock struct {
	name  string
	attrs map[string]any
	// content holds the block's own HTML chunks; a nil entry marks where the
	// next inner block sits.
	content []*string
	inner   []*rawBlock
	// comment is the opening delimiter as written, kept for dynamic blocks.
	comment string
	// closer is the closing delimiter as written, empty for a void block or
	// one the content never closed.
	closer string
}

// html returns the block's saved HTML with its inner blocks' HTML in place.
func (b *rawBlock) html() string {
	var sb strings.Builder
	i := 0
	for _, c := range b.content {
		if c != nil {
			sb.WriteString(*c)
			continue
		}
		if i < len(b.inner) {
			sb.WriteString(b.inner[i].html())
			i++
		}
	}
	return sb.String()
}

// source returns the block's content as written: its HTML with each inner
// block in place, delimiters included, so a dynamic inner block that saves
// no HTML is still there.
func (b *rawBlock) source() string {
	var sb strings.Builder
	i := 0
	for _, c := range b.content {
		if c != nil {
			sb.WriteString(*c)
			continue
		}
		if i < len(b.inner) {
			in := b.inner[i]
			sb.WriteString(in.comment)
			sb.WriteString(in.source())
			sb.WriteString(in.closer)
			i++
		}
	}
	return sb.String()
}

// ownHTML returns only the block's own chunks, without its inner blocks.
func (b *rawBlock) ownHTML() string {
	var sb strings.Builder
	for _, c := range b.content {
		if c != nil {
			sb.WriteString(*c)
		}
	}
	return sb.String()
}

func (b *rawBlock) addHTML(s string) {
	if s == "" {
		return
	}
	b.content = append(b.content, &s)
}

func (b *rawBlock) addInner(child *rawBlock) {
	b.inner = append(b.inner, child)
	b.content = append(b.content, nil)
}

type delimiter struct {
	start, end int
	name       string
	attrs      map[string]any
	closer     bool
	void       bool
}

// parse splits post content into top-level blocks. Like WordPress's parser it
// never fails: unclosed blocks are closed at the end, a stray closer is kept as
// HTML, and HTML between top-level blocks becomes a freeform block.
func parse(doc string) []*rawBlock {
	var out []*rawBlock
	var stack []*rawBlock
	addText := func(s string) {
		if len(stack) > 0 {
			stack[len(stack)-1].addHTML(s)
			return
		}
		if strings.TrimSpace(s) != "" {
			fb := &rawBlock{}
			fb.addHTML(s)
			out = append(out, fb)
		}
	}
	addBlock := func(b *rawBlock) {
		if len(stack) > 0 {
			stack[len(stack)-1].addInner(b)
			return
		}
		out = append(out, b)
	}

	pos := 0
	for {
		d, ok := nextDelimiter(doc, pos)
		if !ok {
			addText(doc[pos:])
			break
		}
		addText(doc[pos:d.start])
		comment := doc[d.start:d.end]
		pos = d.end
		switch {
		case d.void:
			addBlock(&rawBlock{name: d.name, attrs: d.attrs, comment: comment})
		case d.closer:
			if len(stack) == 0 {
				addText(comment)
				continue
			}
			b := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			b.closer = comment
			addBlock(b)
		default:
			stack = append(stack, &rawBlock{name: d.name, attrs: d.attrs, comment: comment})
		}
	}
	for len(stack) > 0 {
		b := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		addBlock(b)
	}
	return out
}

// nextDelimiter finds the next block comment at or after pos. It follows the
// WordPress grammar: <!-- [/]wp:[namespace/]name [{json} ][/]-->.
func nextDelimiter(doc string, pos int) (delimiter, bool) {
	for {
		i := strings.Index(doc[pos:], "<!--")
		if i < 0 {
			return delimiter{}, false
		}
		start := pos + i
		if d, ok := readDelimiter(doc, start); ok {
			return d, true
		}
		pos = start + len("<!--")
	}
}

func readDelimiter(doc string, start int) (delimiter, bool) {
	d := delimiter{start: start}
	p := start + len("<!--")
	q := skipSpace(doc, p)
	if q == p {
		return d, false
	}
	p = q
	if strings.HasPrefix(doc[p:], "/") {
		d.closer = true
		p++
	}
	if !strings.HasPrefix(doc[p:], "wp:") {
		return d, false
	}
	p += len("wp:")
	nameEnd := p
	for nameEnd < len(doc) && isNameByte(doc[nameEnd]) {
		nameEnd++
	}
	name := doc[p:nameEnd]
	if !validName(name) {
		return d, false
	}
	if !strings.Contains(name, "/") {
		name = "core/" + name
	}
	d.name = name
	p = nameEnd
	q = skipSpace(doc, p)
	if q == p {
		return d, false
	}
	p = q
	if !d.closer && strings.HasPrefix(doc[p:], "{") {
		end, attrs, ok := readAttrs(doc, p)
		if !ok {
			return d, false
		}
		d.attrs = attrs
		p = end
	}
	if strings.HasPrefix(doc[p:], "/-->") {
		if d.closer {
			return d, false
		}
		d.void = true
		d.end = p + len("/-->")
		return d, true
	}
	if strings.HasPrefix(doc[p:], "-->") {
		d.end = p + len("-->")
		return d, true
	}
	return d, false
}

// readAttrs reads the JSON attributes starting at p. Like the WordPress
// grammar, the object ends at the first "}" followed by whitespace and the
// comment end; it returns the position after that whitespace.
func readAttrs(doc string, p int) (int, map[string]any, bool) {
	for i := p + 1; i < len(doc); i++ {
		if doc[i] != '}' {
			continue
		}
		after := skipSpace(doc, i+1)
		if after == i+1 {
			continue
		}
		rest := doc[after:]
		if !strings.HasPrefix(rest, "-->") && !strings.HasPrefix(rest, "/-->") {
			continue
		}
		var attrs map[string]any
		if err := json.Unmarshal([]byte(doc[p:i+1]), &attrs); err != nil {
			return 0, nil, false
		}
		return after, attrs, true
	}
	return 0, nil, false
}

func skipSpace(doc string, p int) int {
	for p < len(doc) && strings.IndexByte(" \t\n\r\f", doc[p]) >= 0 {
		p++
	}
	return p
}

func isNameByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '/'
}

// validName accepts "name" or "namespace/name", each starting with a letter.
func validName(name string) bool {
	parts := strings.Split(name, "/")
	if len(parts) > 2 {
		return false
	}
	for _, part := range parts {
		if part == "" || part[0] < 'a' || part[0] > 'z' {
			return false
		}
	}
	return true
}
