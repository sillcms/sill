package content

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"strings"
)

// writeMarkdown writes a stored body so that readMarkdown gives back its
// blocks. A block that Markdown has no form for, or that would read back as
// something else, becomes a comment with its JSON. So does one whose links would
// take the linkedBytes of the body over MaxBodyBytes, and one that would take the
// work of reading the blocks back over mdMaxWork or over what is left in work,
// which it takes the work from, as mdWork says. sizes holds the images the media
// library knows; only the size of another image is written beside it. A text over
// limit bytes gives ErrMarkdownZipTooLarge.
func writeMarkdown(body json.RawMessage, sizes map[string]mdSize, limit int, work *mdWork) (string, error) {
	var stored []json.RawMessage
	if err := json.Unmarshal(body, &stored); err != nil {
		return "", fmt.Errorf("decode stored body: %w", err)
	}
	blocks, budget := make([]mdBlock, len(stored)), int64(MaxBodyBytes)
	for i, raw := range stored {
		blocks[i] = markdownBlock(raw, &budget)
	}
	most := min(work.written, mdMaxWork)
	left := mdWork{most, work.rejected}
	defer func() { work.written, work.rejected = work.written-(most-left.written), left.rejected }()
	var out strings.Builder
	for i := 0; i < len(blocks); {
		end := i
		for end < len(blocks) && blocks[end].listItem != "" {
			end++
		}
		var parts []string
		if end > i {
			parts = writeListItems(blocks[i:end], stored[i:end], &left)
			i = end
		} else {
			part, ok := writeMarkdownBlock(blocks[i], sizes, &left)
			if !ok {
				part = storedBlockComment(stored[i])
			}
			parts = []string{part}
			i++
		}
		for _, part := range parts {
			if out.Len() > 0 {
				out.WriteString("\n")
			}
			if out.Len()+len(part)+1 > limit {
				return "", ErrMarkdownZipTooLarge
			}
			out.WriteString(part + "\n")
		}
	}
	return out.String(), nil
}

// storedBlockComment is an HTML comment that nothing in the block can end.
func storedBlockComment(raw json.RawMessage) string {
	var compact, escaped bytes.Buffer
	if json.Compact(&compact, raw) != nil {
		return ""
	}
	json.HTMLEscape(&escaped, compact.Bytes())
	return "<!-- sill:block " + strings.ReplaceAll(escaped.String(), "--", `-\u002d`) + " -->"
}

func readsBack(markdown string, sizes map[string]mdSize, work *int64, want ...mdBlock) bool {
	body, err := readMarkdownWithin([]byte(mdLineEnds.Replace(markdown)), 1, work)
	if err != nil {
		return false
	}
	body.sizeImages(sizes)
	return reflect.DeepEqual(body.blocks, want)
}

// mdWork is what is left for reading back what an export writes: written for the
// Markdown it writes, and rejected for tries that read back as something else.
type mdWork struct{ written, rejected int64 }

// newMDWork is the mdWork of an export that may write this much.
func newMDWork(written int64) mdWork { return mdWork{written, written} }

// try reports whether markdown reads back as b, with what is left of w.written
// beyond taken, and returns taken with the work of reading it added. The work of
// a try that does not read back comes out of w.rejected, and out of w.written
// once that is used up, which keeps the time an export takes in bounds.
func (w *mdWork) try(markdown string, sizes map[string]mdSize, taken int64, b mdBlock) (int64, bool) {
	left := w.written - taken
	rest := left
	if readsBack(markdown, sizes, &rest, b) {
		return taken + left - rest, true
	}
	w.reject(left - rest)
	return taken, false
}

func (w *mdWork) reject(work int64) {
	free := min(work, w.rejected)
	w.rejected -= free
	w.written -= work - free
}

// writeMarkdownBlock writes a block that is no list item. ok is false when
// Markdown cannot express it, or when reading it back takes more than work has.
func writeMarkdownBlock(b mdBlock, sizes map[string]mdSize, work *mdWork) (markdown string, ok bool) {
	written := func(markdown string) bool {
		taken, ok := work.try(markdown, sizes, 0, b)
		work.written -= taken
		return ok
	}
	switch b.kind {
	case mdDivider:
		return "---", true
	case mdCode:
		fence := strings.Repeat("`", max(3, longestRun(b.code, '`')+1))
		markdown = fence + b.language + "\n" + b.code + "\n" + fence
		return markdown, written(markdown)
	case mdImage:
		size := ""
		if sizes[b.src] != b.size {
			size = fmt.Sprintf(` "%dx%d"`, b.size.width, b.size.height)
		}
		alt := strings.ReplaceAll(escapeMarkdown(b.alt), "\n", "&#10;")
		markdown = "![" + alt + "](" + markdownAddress(b.src) + size + ")"
		return markdown, written(markdown)
	case mdText:
		// Tags stand in where ** and * cannot open or close, as beside a letter.
		for _, tags := range []bool{false, true} {
			markdown = writeTextBlock(b, tags)
			if written(markdown) {
				return markdown, true
			}
		}
	}
	return "", false
}

func writeTextBlock(b mdBlock, tags bool) string {
	if level := map[string]string{"h2": "##", "h3": "###", "h4": "####"}[b.style]; level != "" {
		line := writeSpans(b.spans, tags, "<br>")
		line = mdClosingHashes.ReplaceAllString(guardSpaces(line), `$1\$2`)
		return strings.TrimSpace(level + " " + line)
	}
	lines := markdownLines(b, tags)
	if b.style == "blockquote" {
		return "> " + strings.Join(lines, "\n> ")
	}
	return strings.Join(lines, "\n")
}

// writeListItems writes consecutive list items as lists. An item that cannot
// be written becomes a comment between them, which leaves the items around it
// as they are because a stored list is flat.
func writeListItems(items []mdBlock, stored []json.RawMessage, work *mdWork) []string {
	var parts []string
	for i := 0; i < len(items); {
		// The items from i to end read back one by one. Their work is taken only
		// if they are written as a list.
		var texts [][]string
		taken, end := int64(0), i
		for ; end < len(items); end++ {
			lines, after, ok := writeListItem(items[end], taken, work)
			if !ok {
				break
			}
			texts, taken = append(texts, lines), after
		}
		// Every item of it has had its work counted already.
		listWork := int64(mdMaxWork)
		if list, ok := writeList(items[i:end], texts); ok && readsBack(list, nil, &listWork, items[i:end]...) {
			work.written -= taken
			parts = append(parts, list)
		} else {
			work.reject(taken)
			for _, raw := range stored[i:end] {
				parts = append(parts, storedBlockComment(raw))
			}
		}
		// The item at end, if there is one, does not read back.
		if end < len(items) {
			parts = append(parts, storedBlockComment(stored[end]))
		}
		i = end + 1
	}
	return parts
}

// writeListItem is the lines of one list item as text that reads back by itself.
// taken and after are as in mdWork.try.
func writeListItem(item mdBlock, taken int64, work *mdWork) (lines []string, after int64, ok bool) {
	item.level = 1
	for _, tags := range []bool{false, true} {
		lines = markdownLines(item, tags)
		list, ok := writeList([]mdBlock{item}, [][]string{lines})
		if !ok {
			continue
		}
		if after, ok = work.try(list, nil, taken, item); ok {
			return lines, after, true
		}
	}
	return nil, taken, false
}

// writeList writes items with these lines of text. ok is false when there are
// none, or an item is more than one level deeper than the one before it.
func writeList(items []mdBlock, texts [][]string) (list string, ok bool) {
	type open struct {
		kind    string
		count   int
		content string // the spaces before the text of its items
	}
	var levels []open
	var out strings.Builder
	for i, item := range items {
		if item.level > len(levels)+1 {
			return "", false
		}
		if item.level > len(levels) || levels[item.level-1].kind != item.listItem {
			levels = append(levels[:item.level-1], open{kind: item.listItem})
		}
		levels = levels[:item.level]
		level := &levels[item.level-1]
		level.count++
		marker := "-"
		if item.listItem == "number" {
			marker = fmt.Sprintf("%d.", level.count)
		}
		indent := ""
		if item.level > 1 {
			indent = levels[item.level-2].content
		}
		level.content = indent + strings.Repeat(" ", len(marker)+1)
		if i > 0 {
			out.WriteString("\n")
		}
		out.WriteString(strings.TrimRight(indent+marker+" "+strings.Join(texts[i], "\n"+level.content), " "))
	}
	return out.String(), len(items) > 0
}

var (
	mdSpecial       = regexp.MustCompile("[\\\\`*_\\[\\]<>]")
	mdReference     = regexp.MustCompile(`&(#?[A-Za-z0-9]+;)`)
	mdControl       = regexp.MustCompile(`[\x00-\x08\x0b-\x1f\x7f]`)
	mdBlockSign     = regexp.MustCompile(`^[#>+=~-]`)
	mdItemNumber    = regexp.MustCompile(`^(\d+)([.)])([ \t]|$)`)
	mdClosingHashes = regexp.MustCompile(`(^|[ \t])(#+)$`)
)

// escapeMarkdown escapes what would be formatting anywhere in a line.
func escapeMarkdown(s string) string {
	s = mdSpecial.ReplaceAllString(s, `\$0`)
	s = mdReference.ReplaceAllString(s, `\&$1`)
	return mdControl.ReplaceAllStringFunc(s, func(c string) string { return fmt.Sprintf("&#%d;", c[0]) })
}

// markdownLines is the text of b as Markdown, with what would start another
// kind of block escaped at the start of each line.
func markdownLines(b mdBlock, tags bool) []string {
	lineBreak := "\n"
	if tags {
		lineBreak = "<br>"
	}
	lines := strings.Split(writeSpans(b.spans, tags, lineBreak), "\n")
	for i, line := range lines {
		line = mdBlockSign.ReplaceAllString(guardSpaces(line), `\$0`)
		lines[i] = mdItemNumber.ReplaceAllString(line, `$1\$2$3`)
		if i < len(lines)-1 {
			lines[i] += `\`
		}
	}
	return lines
}

// guardSpaces writes a space or tab at either end of a line as a character
// reference, since Markdown drops it there.
func guardSpaces(line string) string {
	if line == "" {
		return ""
	}
	reference := func(c byte) string { return fmt.Sprintf("&#%d;", c) }
	if last := line[len(line)-1]; last == ' ' || last == '\t' {
		line = line[:len(line)-1] + reference(last)
	}
	if first := line[0]; first == ' ' || first == '\t' {
		line = reference(first) + line[1:]
	}
	return line
}

// writeSpans writes formatted text, with lineBreak for each line break in it.
// With tags, HTML tags mark bold, italic and code.
func writeSpans(spans []mdSpan, tags bool, lineBreak string) string {
	type mark struct {
		open, close string
		// ends[i] is the span after the run of this mark that span i is in.
		ends []int
	}
	runs := func(on func(mdSpan) bool, same func(a, b mdSpan) bool) []int {
		ends := make([]int, len(spans))
		for i := len(spans) - 1; i >= 0; i-- {
			if !on(spans[i]) {
				continue
			}
			ends[i] = i + 1
			if i+1 < len(spans) && ends[i+1] > 0 && same(spans[i], spans[i+1]) {
				ends[i] = ends[i+1]
			}
		}
		return ends
	}
	marks := []*mark{{open: "[", ends: runs(func(s mdSpan) bool { return s.href != "" }, func(a, b mdSpan) bool { return a.href == b.href })}}
	for _, d := range mdDecorators {
		if d.name == "code" {
			continue // written with the text of each span, inside every other mark
		}
		m := &mark{open: d.sign, close: d.sign, ends: runs(func(s mdSpan) bool { return *d.flag(&s.mdMarks) }, func(a, b mdSpan) bool { return true })}
		if tags || d.sign == "" {
			m.open, m.close = "<"+d.tag+">", "</"+d.tag+">"
		}
		marks = append(marks, m)
	}
	var out []byte
	type openMark struct {
		*mark
		end   int
		close string
	}
	var stack []openMark
	closeTo := func(n int) {
		for len(stack) > n {
			out = append(out, stack[len(stack)-1].close...)
			stack = stack[:len(stack)-1]
		}
	}
	for i, span := range spans {
		keep := 0
		for keep < len(stack) && stack[keep].end > i {
			keep++
		}
		closeTo(keep)
		// The mark that goes on longest is opened first, so that few marks have
		// to be closed only to be opened again.
		for {
			var next *mark
			for _, m := range marks {
				isOpen := false
				for _, o := range stack {
					isOpen = isOpen || o.mark == m
				}
				if m.ends[i] > i && !isOpen && (next == nil || m.ends[i] > next.ends[i]) {
					next = m
				}
			}
			if next == nil {
				break
			}
			end := next.close
			if next == marks[0] {
				end = "](" + markdownAddress(span.href) + ")"
				if bytes.HasSuffix(out, []byte("!")) {
					out = append(out[:len(out)-1], `\!`...)
				}
			}
			out = append(out, next.open...)
			stack = append(stack, openMark{next, next.ends[i], end})
		}
		switch text := escapeMarkdown(span.text); {
		case !span.code:
			out = append(out, strings.ReplaceAll(text, "\n", lineBreak)...)
		case tags || strings.Contains(span.text, "\n"):
			out = append(out, "<code>"+strings.ReplaceAll(text, "\n", lineBreak)+"</code>"...)
		default:
			ticks := strings.Repeat("`", longestRun(span.text, '`')+1)
			pad := ""
			if strings.Trim(span.text, " `") != span.text {
				pad = " "
			}
			out = append(out, ticks+pad+span.text+pad+ticks...)
		}
	}
	closeTo(0)
	return string(out)
}

// markdownAddress writes the target of a link or image.
func markdownAddress(href string) string {
	escaped := mdReference.ReplaceAllString(strings.NewReplacer(`\`, `\\`, "<", `\<`, ">", `\>`).Replace(href), `\&$1`)
	if strings.ContainsAny(escaped, "() ") {
		return "<" + escaped + ">"
	}
	return escaped
}

func longestRun(s string, c byte) int {
	longest, run := 0, 0
	for i := range len(s) {
		if s[i] == c {
			run++
		} else {
			run = 0
		}
		longest = max(longest, run)
	}
	return longest
}
