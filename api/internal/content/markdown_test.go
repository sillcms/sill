package content

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"reflect"
	"runtime/debug"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
)

// blocksOf is a stored body as readMarkdown gives it back.
func blocksOf(t testing.TB, body json.RawMessage) []mdBlock {
	t.Helper()
	var stored []json.RawMessage
	if err := json.Unmarshal(body, &stored); err != nil {
		t.Fatal(err)
	}
	blocks, budget := make([]mdBlock, len(stored)), int64(MaxBodyBytes)
	for i, raw := range stored {
		blocks[i] = markdownBlock(raw, &budget)
		if blocks[i].kind == mdRaw {
			var v any
			if err := json.Unmarshal(raw, &v); err != nil {
				t.Fatal(err)
			}
			blocks[i].raw, _ = json.Marshal(v)
		}
	}
	return blocks
}

// readAsFile reads markdown as an import does, from a file with front matter.
func readAsFile(markdown string) (mdBody, error) {
	file, err := markdownFile(frontMatter{Title: "T"}, markdown)
	if err != nil {
		return mdBody{}, err
	}
	in, _, err := openMarkdownFile(file)
	if err != nil {
		return mdBody{}, err
	}
	return readMarkdown([]byte(in.text), in.textLine)
}

// writeAlone writes body as the only entry of an export.
func writeAlone(body json.RawMessage, limit int) (string, error) {
	work := newMDWork(mdMaxWork)
	return writeMarkdown(body, nil, limit, &work)
}

func checkMarkdownRoundTrip(t testing.TB, body json.RawMessage) string {
	t.Helper()
	markdown, err := writeAlone(body, math.MaxInt)
	if err != nil {
		t.Fatal(err)
	}
	read, err := readAsFile(markdown)
	if err != nil {
		t.Fatalf("read back: %v\n%s", err, markdown)
	}
	read.sizeImages(nil)
	again, err := read.JSON()
	if err != nil {
		t.Fatal(err)
	}
	want, got := blocksOf(t, body), blocksOf(t, again)
	for i := range max(len(want), len(got)) {
		if i >= len(want) || i >= len(got) || !reflect.DeepEqual(want[i], got[i]) {
			t.Fatalf("block %d differs\nbody:     %s\nmarkdown: %q\nread:     %s", i, body, markdown, again)
		}
	}
	return markdown
}

func p(children string) string {
	return `{"_type":"block","_key":"a","style":"normal","markDefs":[{"_type":"link","_key":"l","href":"https://example.com/a_(b)?x=1&copy;=2"}],"children":[` + children + `]}`
}

func span(text string, marks ...string) string {
	raw, _ := json.Marshal(map[string]any{"_type": "span", "_key": "s", "text": text, "marks": append([]string{}, marks...)})
	return string(raw)
}

func TestWriteMarkdown(t *testing.T) {
	style := func(style, text string) string {
		return fmt.Sprintf(`{"_type":"block","style":%q,"children":[%s]}`, style, span(text))
	}
	item := func(kind string, level int, text string) string {
		return fmt.Sprintf(`{"_type":"block","style":"normal","listItem":%q,"level":%d,"children":[%s]}`, kind, level, span(text))
	}
	for _, tt := range []struct{ name, body, want string }{
		{"headings", style("h2", "Two") + "," + style("h3", "Three") + "," + style("h4", "Four #"), "## Two\n\n### Three\n\n#### Four \\#\n"},
		{"heading with a line break", style("h2", "a\nb"), "## a<br>b\n"},
		{"marks", p(span("Plain ") + "," + span("bold", "strong") + "," + span(" and ") + "," + span("italic", "em") + "," + span(", ") + "," + span("both", "strong", "em") + "," + span(" ") + "," + span("under", "underline") + "," + span(" ") + "," + span("a`b", "code")),
			"Plain **bold** and *italic*, ***both*** <u>under</u> ``a`b``\n"},
		{"bold with a space at its end", p(span("bold ", "strong") + "," + span("text")), "**bold** text\n"},
		{"bold across a link", p(span("see ", "strong") + "," + span("this", "strong", "l") + "," + span(" page", "strong")),
			"**see [this](<https://example.com/a_(b)?x=1\\&copy;=2>) page**\n"},
		{"bold quote behind a Hebrew letter", p(span("ב") + "," + span(`"הארץ"`, "strong") + "," + span(" היום")), "ב<strong>\"הארץ\"</strong> היום\n"},
		{"exclamation mark before a link", p(span("Look!") + "," + span("here", "l")), "Look\\![here](<https://example.com/a_(b)?x=1\\&copy;=2>)\n"},
		{"line break", p(span("one\ntwo")), "one\\\ntwo\n"},
		{"quote", style("blockquote", "a\nb"), "> a\\\n> b\n"},
		{"text like Markdown", p(span("# no\n1. no\n- no\n*no* _no_ [no](x) <b>no</b> `no` &amp; \\")),
			"\\# no\\\n1\\. no\\\n\\- no\\\n\\*no\\* \\_no\\_ \\[no\\](x) \\<b\\>no\\</b\\> \\`no\\` \\&amp; \\\\\n"},
		{"spaces at the ends", p(span("  a ")), "&#32; a&#32;\n"},
		{"lists", item("bullet", 1, "a") + "," + item("bullet", 2, "b\nc") + "," + item("number", 1, "d") + "," + item("number", 1, "e") + "," + item("bullet", 2, "f"),
			"- a\n  - b\\\n    c\n1. d\n2. e\n   - f\n"},
		{"list item too deep", item("bullet", 1, "a") + "," + item("bullet", 3, "b"),
			"<!-- sill:block {\"_type\":\"block\",\"style\":\"normal\",\"listItem\":\"bullet\",\"level\":1,\"children\":[{\"_key\":\"s\",\"_type\":\"span\",\"marks\":[],\"text\":\"a\"}]} -->\n\n" +
				"<!-- sill:block {\"_type\":\"block\",\"style\":\"normal\",\"listItem\":\"bullet\",\"level\":3,\"children\":[{\"_key\":\"s\",\"_type\":\"span\",\"marks\":[],\"text\":\"b\"}]} -->\n"},
		{"code", `{"_type":"code","language":"go","code":"a\n` + "```" + `\n"},{"_type":"codeBlock","children":[{"_type":"span","text":"x"}]}`, "````go\na\n```\n\n````\n\n```\nx\n```\n"},
		{"code with a carriage return", `{"_type":"code","code":"a\rb"}`, `<!-- sill:block {"_type":"code","code":"a\rb"} -->` + "\n"},
		{"inline code with a carriage return", p(span("a\rb", "code")), "<code>a&#13;b</code>\n"},
		{"image", `{"_type":"image","src":"/media/a b.jpg","alt":"A [cat]","width":3,"height":2}`, "![A \\[cat\\]](</media/a b.jpg> \"3x2\")\n"},
		{"divider", `{"_type":"divider","_key":"d"}`, "---\n"},
		{"unknown block", `{"_type":"video","url":"https://v.example/1","title":"--> <script>"}`,
			`<!-- sill:block {"_type":"video","url":"https://v.example/1","title":"-\u002d\u003e \u003cscript\u003e"} -->` + "\n"},
		{"list item with a kind", `{"_type":"block","listItem":"bullet","itemKind":"check","children":[]}`, `<!-- sill:block {"_type":"block","listItem":"bullet","itemKind":"check","children":[]} -->` + "\n"},
		{"unsafe link stays JSON", `{"_type":"block","markDefs":[{"_type":"link","_key":"l","href":"javascript:x"}],"children":[]}`,
			`<!-- sill:block {"_type":"block","markDefs":[{"_type":"link","_key":"l","href":"javascript:x"}],"children":[]} -->` + "\n"},
		{"empty body", ``, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := checkMarkdownRoundTrip(t, json.RawMessage("["+tt.body+"]")); got != tt.want {
				t.Errorf("got  %q\nwant %q", got, tt.want)
			}
		})
	}
}

// randomBody makes a valid body out of text that Markdown could take for formatting.
func randomBody(rng *rand.Rand) json.RawMessage {
	words := []string{"a", "b c", " ", "  ", "\t", "\n", "*", "**", "_", "`", "``", "~~~", "#", "# ", "-", "- ", "---", "+ ", "1. ", "12) ", "=", "===", ">", "> ", "[", "]", "[a](b)", "![x](/media/x.png)", "![", "](", "(", ")", "<b>", "</b>", "<br>", "<!--", "-->", "<", "&", "&amp;", "&#32;", ";", "\\", "\\\\", "!", "|", ":", "\"", "'", "שלום", "\"עולם\"", "\u200f", "\u00a0", "é", "漢字", "😀", "https://a.example/_b_", "x@y.z", "\r", "\u007f", "\u000b", "\u2028", "sill:block", "0", "...", "[^1]", "[x]: /y"}
	pick := func(list ...string) string { return list[rng.IntN(len(list))] }
	text := func() string {
		var b strings.Builder
		for range rng.IntN(6) {
			b.WriteString(pick(words...))
		}
		return b.String()
	}
	textBlock := func() map[string]any {
		defs := []any{
			map[string]any{"_type": "link", "_key": "l1", "href": pick("/a/", "https://x.example/(a)?b=1&lt;2", "mailto:a@b.c", "tel:+123", "https://x.example/é_*")},
			map[string]any{"_type": "link", "_key": "l2", "href": "/b"},
		}
		if rng.IntN(20) == 0 {
			defs = append(defs, map[string]any{"_type": "note", "_key": "n", "text": text()})
		}
		var children []any
		for range rng.IntN(6) {
			marks := []string{}
			for _, m := range []string{"strong", "em", "underline", "code", "l1", "l2"} {
				if rng.IntN(4) == 0 && (m != "l2" || len(marks) == 0 || marks[len(marks)-1] != "l1") {
					marks = append(marks, m)
				}
			}
			children = append(children, map[string]any{"_type": "span", "text": text(), "marks": marks})
		}
		b := map[string]any{"_type": "block", "markDefs": defs, "children": children}
		if rng.IntN(20) == 0 {
			b["children"] = append(children, map[string]any{"_type": "global", "key": "phone"})
		}
		return b
	}
	blocks := []any{}
	for range rng.IntN(8) {
		var b map[string]any
		switch rng.IntN(10) {
		case 0:
			b = map[string]any{"_type": "code", "code": text() + text(), "language": pick("", "go", "c++", "a b", "a`b")}
		case 1:
			b = map[string]any{"_type": "image", "src": pick("/media/a.png", "/media/a (1).png", "/media/<é>.png", "/media/&amp;.png"), "alt": text(), "width": 1 + rng.IntN(5000), "height": 7}
		case 2:
			b = map[string]any{"_type": "divider"}
		case 3:
			b = map[string]any{"_type": "video", "_key": "m1", "url": "https://v.example/1", "caption": text()}
		case 4, 5, 6, 7:
			b = textBlock()
			b["listItem"], b["level"] = pick("bullet", "number"), 1+rng.IntN(3)
			if rng.IntN(20) == 0 {
				b["itemKind"] = "check"
			}
		default:
			b = textBlock()
			b["style"] = pick("normal", "normal", "blockquote", "h2", "h3", "h4", "lead")
		}
		blocks = append(blocks, b)
	}
	raw, err := json.Marshal(blocks)
	if err != nil {
		panic(err)
	}
	return raw
}

func FuzzMarkdownRoundTrip(f *testing.F) {
	for seed := range uint64(300) {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, seed uint64) {
		body := randomBody(rand.New(rand.NewPCG(seed, 1)))
		checkMarkdownRoundTrip(t, body)
	})
}

// FuzzReadMarkdown checks that any file gives a body a save accepts, without
// an unsafe link in what was read as Markdown, and that the body survives
// another trip.
func FuzzReadMarkdown(f *testing.F) {
	for _, seed := range []string{
		"# a\n\nb *c* **d** [e](/f) `g`\n\n- h\n  1. i\n\n     j\n\n> k\n> - l\n", "[a](javascript:alert(1)) <javascript:x> [b]\n\n[b]: data:text/html,x", "<div onclick=x>\n\n<script>x</script> <b>c</b> ![d](http://x/y.png)",
		"<!-- sill:block {\"_type\":\"divider\"} -->\n", "- ![a](/media/a.png \"1x2\") b\n\n      c\n", "a\n===\n\nb\n---\n***\n~~~x\ny", strings.Repeat("> - ", 40) + "a", "&#0; &amp; \\& \\\n a  \nb", "![](/media/a\x01b)",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, file string) {
		if !utf8.ValidString(file) {
			return
		}
		slow := time.AfterFunc(5*time.Second, func() { panic(fmt.Sprintf("still reading %q", file)) })
		defer slow.Stop()
		body, err := readAsFile(file)
		if err != nil {
			return
		}
		body.sizeImages(map[string]mdSize{"/media/a.png": {3, 4}})
		for _, b := range body.blocks {
			for _, s := range b.spans {
				if s.href != "" && !ValidLinkHref(s.href) {
					t.Fatalf("kept link %q", s.href)
				}
			}
		}
		raw, err := body.JSON()
		if err != nil {
			t.Fatal(err)
		}
		var blocks []map[string]any
		if err := json.Unmarshal(raw, &blocks); err != nil {
			t.Fatal(err)
		}
		if err := validateBody(blocks); err != nil && !strings.Contains(file, "sill:block") {
			t.Fatalf("a save refuses it: %v\n%s", err, raw)
		} else if err == nil {
			checkMarkdownRoundTrip(t, raw)
		}
	})
}

func TestReadMarkdownTakesLittleTime(t *testing.T) {
	const size = 1 << 20
	repeat := func(s string) string { return strings.Repeat(s, size/len(s)+1)[:size] }
	// spread puts count copies of s in one paragraph of length bytes, and fills
	// the file with such paragraphs.
	spread := func(s string, count, length int) string {
		one := strings.Repeat(s+strings.Repeat("x", max(0, length/count-len(s))), count) + "\n\n"
		return strings.Repeat(one, size/len(one))
	}
	files := map[string]string{"blank lines in lists": strings.Repeat("- ", 50) + "a\n" + repeat("\n"), "tags": spread("<b>", mdMaxMarkers, size/2)}
	for _, s := range []string{">", "> ", "- ", "1. ", "> - ", "- a\n", "[", "![", "[a](", "*a ", "*a_ ", "`", "<", "a<!--", "&", "\\", "[a]: u\n", "# ", "x", " ", "\n", "\\*", "&amp;", "a\n", "**a** ", "<b>", "\\``a "} {
		files[s] = repeat(s)
	}
	for _, s := range []string{"[a](", "[a](<", "*a_ ", "a<!-- ", "[a]((", "a<? ", "a<!A "} {
		for _, length := range []int{size - 2, 1 << 14} {
			files[fmt.Sprintf("%s in %d", s, length)] = spread(s, mdMaxMarkers/2, length)
		}
	}
	// A construct that runs over the lines of a paragraph, in paragraphs as long
	// as they may be and in one that is the whole file.
	for _, ends := range [][2]string{{"[a](b \"", "\")"}, {"[a](b (", "))"}, {"[", "](b)"}, {"![", "](b)"}, {"[a][", "]"}, {"[a]: b '", "'"}, {"[", "]: b"},
		{"`", "`"}, {"*", "*"}, {"<a b=\"", "\">"}, {"a<!--", "-->"}, {"*_[", "](b)_*"}} {
		for _, lines := range []int{mdMaxLines, size / 2} {
			one := ends[0] + strings.Repeat("a\n", lines-1) + ends[1] + "\n\n"
			files[fmt.Sprintf("%s%s over %d lines", ends[0], ends[1], lines)] = strings.Repeat(one, max(1, size/len(one)))
		}
	}
	// Formatting that never ends, over short lines.
	for _, s := range []string{"[", "[a](b \"", "[a](b '", "*", "_", "`", "<b", "<a b=\"", "a<!--"} {
		one := strings.Repeat(s+strings.Repeat("a\n", 5), mdMaxMarkers/2) + "\n"
		files[s+" on short lines"] = strings.Repeat(one, size/len(one))
	}
	// Many marks in front of many short lines, as often as the file has room.
	for _, s := range []string{"a<? ", "a<!-- ", "a<!A "} {
		for _, lines := range []int{mdMaxLines, 1000, 200} {
			one := strings.Repeat(s, mdMaxMarkers) + "\n" + strings.Repeat("a\n", lines-1) + "\n"
			files[fmt.Sprintf("%sbefore %d lines", s, lines)] = strings.Repeat(one, size/len(one))
		}
	}
	// Links that all end at one title, which runs over the lines of a paragraph.
	for name, file := range linkTitles() {
		files[name] = file
	}
	for name, file := range files {
		// Most take well under a second, but a slow GitHub machine needs almost
		// 4 seconds for one. The slow readers this caught took about 70. A busy
		// machine can take many times longer once, a slow reader every time.
		const limit = 8 * time.Second
		took := time.Duration(math.MaxInt64)
		for try := 0; try < 3 && took > limit; try++ {
			start := cpuTime(t)
			if body, err := readMarkdown([]byte(file), 1); err == nil {
				body.sizeImages(nil)
				if _, err := body.JSON(); err != nil {
					t.Fatal(err)
				}
			}
			took = min(took, cpuTime(t)-start)
		}
		if took > limit {
			t.Errorf("%q took %v", name[:min(len(name), 40)], took)
		} else if took > 500*time.Millisecond {
			t.Logf("%q took %v", name[:min(len(name), 40)], took)
		}
	}
}

// cpuTime is the processor time this process has used. Unlike the wall clock,
// it stands still while the test waits for a processor that the tests of other
// packages hold.
func cpuTime(t *testing.T) time.Duration {
	t.Helper()
	var used syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &used); err != nil {
		t.Fatal(err)
	}
	return time.Duration(used.Utime.Nano() + used.Stime.Nano())
}

// linkTitles are files of one and two paragraphs, each within the limits of
// markers and lines, that the limit of the file refuses.
func linkTitles() map[string]string {
	const links = mdMaxMarkers/2 - 5
	one := strings.Repeat("[", links) + "a" + strings.Repeat("](", links) + "b \"a\n" + strings.Repeat("a\n", mdMaxLines-10) + "\" x\n\n"
	return map[string]string{"one title for many links": one, "two titles for many links": one + one}
}

func TestReadMarkdownRefusesLongLinkTitles(t *testing.T) {
	for name, file := range linkTitles() {
		if _, err := readMarkdown([]byte(file), 1); err == nil || !strings.Contains(err.Error(), "line 1: the file has too much formatting to read") {
			t.Errorf("%s: error %v, want a refusal of the file", name, err)
		}
	}
}

// Every paragraph here is within the limits of one paragraph, and the file is
// full of them.
func TestReadMarkdownLongFormattedParagraphs(t *testing.T) {
	one := "b\n\n" + strings.Repeat("a<? ", mdMaxMarkers) + "\n" + strings.Repeat("a\n", mdMaxLines-1) + "\n"
	_, err := readMarkdown([]byte(strings.Repeat(one, MaxMarkdownFile/len(one))), 1)
	if err == nil || !strings.Contains(err.Error(), "the file has too much formatting to read") {
		t.Errorf("error %v, want a refusal of the file", err)
	}
}

// The files are small. What counts is how often they use one address.
func TestReadMarkdownCountsEveryUseOfAnAddress(t *testing.T) {
	address := "/media/" + strings.Repeat("a", 10<<10)
	const uses = 450
	for name, text := range map[string]string{
		"links":                    strings.Repeat("[b] c ", uses),
		"links without text":       strings.Repeat(strings.Repeat("[][b]", uses/2)+"\n\n", 2),
		"pieces of one link":       "[" + strings.Repeat("**c** d ", uses/2) + "][b]",
		"images in a link":         "[" + strings.Repeat("c ![d](/media/d.png) ", uses) + "][b]",
		"images":                   strings.Repeat("![b]", uses),
		"images of another site":   strings.Repeat("![e]", uses),
		"images in an image":       "![" + strings.Repeat("![b]", uses) + "](/media/c.png)",
		"titles of images":         strings.Repeat("![t]", uses),
		"links in several blocks":  strings.Repeat("- [b]\n", uses),
		"links that are left out":  strings.Repeat("[j] c ", uses),
		"text of images in images": strings.Repeat("![", uses) + address + strings.Repeat("](/c)", uses),
	} {
		file := "[b]: " + address + "\n[t]: /media/t.png '" + address + "'\n[j]: javascript:" + address + "\n[e]: https://e.example" + address + "\n\n" + text
		_, err := readMarkdown([]byte(file), 1)
		if err == nil || !strings.Contains(err.Error(), ": the file is too large to read") {
			t.Errorf("%s: error %v, want a refusal of the file", name, err)
		} else if name == "links" && !strings.Contains(err.Error(), "line 6:") {
			t.Errorf("%s: error %v, want the line of the links", name, err)
		}
	}
}

func TestReadMarkdownOrdinaryLongFiles(t *testing.T) {
	// Lines wrapped at 80 characters, as many editors write them.
	const section = "## Setting up the *staging* site\n\n" +
		"Copy the [example file](https://example.com/env) to `.env` and fill in the\n" +
		"**database address**. The server reads it once, when it starts, so restart it\n" +
		"after a change. Keys that begin with `SITE_` also reach the renderer; see the\n" +
		"[configuration reference](/docs/configuration \"All settings\") for each one.\n\n" +
		"- Run `make migrate` before the first start.\n- Open <https://example.com/admin> and sign in.\n\n" +
		"> A *restore* replaces the database. Take a [backup](/docs/backups) first.\n\n" +
		"```sh\nmake migrate && make run\n```\n\n"
	// A transcript: one long paragraph after another, with little formatting.
	transcript := strings.Repeat("**Ann:** we ship it on Friday, after the [review](/r) is done.\n", 40) + "\n"
	for name, one := range map[string]string{
		"sections": section, "a transcript": transcript,
		"one line per paragraph": strings.Repeat("A [link](/a), some *emphasis* and `code` in a long line. ", 20) + "\n\n",
		"one long list":          "- see [the guide](/g) for `this`\n",
		"lines to fill in":       strings.Repeat("Name: "+strings.Repeat("_", 60)+"\n", 20) + "\n",
		"one address often":      strings.Repeat("Read [the guide][guide] before you start, and **again** after the first week.\n", 20) + "\n",
	} {
		file := strings.Repeat(one, MaxMarkdownFile/len(one)) + "\n[guide]: https://example.com/" + strings.Repeat("guide/", 12) + "\n"
		// A save takes far fewer blocks than some of these hold, which is
		// refused elsewhere, so only the reading has to succeed.
		if _, err := readMarkdown([]byte(file), 1); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// goldmark matches a pattern against the whole line to see whether it starts an
// HTML block, and allocates the match.
func TestATextThatStartsWithATagIsReadLikeAnyOther(t *testing.T) {
	outline := func(start string) float64 {
		source := []byte(start + strings.Repeat("a ", 1000))
		return testing.AllocsPerRun(100, func() { mdOutline.Parse(text.NewReader(source)) })
	}
	want := outline("a ")
	for _, start := range []string{"<u>", "</u>", "<strong>", "<em><strong>", "<code>", "<br>", "<br />", "<B> ", "   <i>"} {
		if got := outline(start); got != want {
			t.Errorf("reading a text that starts with %q allocates %v times, want %v as without it", start, got, want)
		}
	}
}

func TestLinesWithTagsStartTheBlocksOfGoldmark(t *testing.T) {
	blocks := mdBlockParsers()
	for i, p := range blocks {
		if own, ok := p.Value.(mdHTMLParser); ok {
			blocks[i].Value = own.BlockParser
		}
	}
	goldmark := parser.NewParser(parser.WithBlockParsers(blocks...))
	shape := func(p parser.Parser, source string) string {
		var b strings.Builder
		_ = ast.Walk(p.Parse(text.NewReader([]byte(source))), func(n ast.Node, entering bool) (ast.WalkStatus, error) {
			if entering && n.Type() == ast.TypeBlock {
				fmt.Fprintf(&b, "%s %q\n", n.Kind(), n.Lines().Value([]byte(source)))
			}
			return ast.WalkContinue, nil
		})
		return b.String()
	}
	lines, html := 0, 0
	for _, before := range []string{"", "a\n", "a\n\n", "- ", "> ", "1. a\n\n   ", "<div>\n"} {
		for _, start := range []string{"<", " <", "   <", "    <", "\t<", "</", "</ ", "< "} {
			for _, name := range []string{"u", "b", "BR", "strong", "em", "i", "code", "br", "ul", "p", "span", "strongs", "s", "script", "pre", "!--", "?", "\u017ftrong"} {
				for _, end := range []string{">", " >", "/>", " />", " a>", " a=\"b\">", "\t>", "", "->"} {
					for _, rest := range []string{"", " ", "  ", "\t", "a", " a", "  <b>", "\ta", "<", "\r", "\r a", "\u05e9", "\xff", "\na", "\n\na", "</u>\n<u>a"} {
						source := before + start + name + end + rest
						want := shape(goldmark, source)
						if got := shape(mdOutline, source); got != want {
							t.Fatalf("%q reads as\n%swant\n%s", source, got, want)
						}
						lines++
						if strings.Contains(want, "HTMLBlock") {
							html++
						}
					}
				}
			}
		}
	}
	if html < lines/10 || html > lines*9/10 {
		t.Errorf("%d of %d texts have an HTML block, want many of each", html, lines)
	}
}

// A small stack stands in for a large file: without a limit on the nesting, a
// file of 1 MB already overflows it.
func TestReadMarkdownNesting(t *testing.T) {
	defer debug.SetMaxStack(debug.SetMaxStack(16 << 20))
	nested := func(levels int) string { return strings.Repeat("**", levels) + "a" + strings.Repeat("**", levels) }
	for name, text := range map[string]string{"emphasis": nested(1 << 18), "in an image": "![" + nested(1<<18) + "](/media/a.png)"} {
		if _, err := readMarkdown([]byte("b\n\n"+text), 3); err == nil || !strings.Contains(err.Error(), "line 5: the paragraph has too much formatting") {
			t.Errorf("%s: error %v, want a refusal of line 5", name, err)
		}
	}
	body, err := readMarkdown([]byte(nested(mdMaxMarkers/2)), 1)
	if want := []mdSpan{{"a", mdMarks{strong: true}}}; err != nil || len(body.blocks) != 1 || !reflect.DeepEqual(body.blocks[0].spans, want) {
		t.Errorf("nested bold = %+v %v", body.blocks, err)
	}
	// Nesting that is fine by itself, inside as many brackets as there may be.
	const brackets = mdMaxMarkers/2 - 10
	inside := strings.Repeat("[", brackets) + "![" + nested(mdMaxMarkers-50) + "](/a)" + strings.Repeat("]", brackets)
	if _, err := readMarkdown([]byte(inside), 1); err == nil || !strings.Contains(err.Error(), "line 1: the paragraph has too much formatting") {
		t.Errorf("nested bold in brackets: error %v, want a refusal", err)
	}
}

// Random files, and random bodies, made of a few pieces that are cheap to
// write and may be dear to read.
func TestMarkdownStaysWithinBounds(t *testing.T) {
	long := strings.Repeat("a", 20<<10)
	pieces := []string{"[", "]", "![", "](", "](/a)", "[a]", "[b]", "![b]", "![c]", "[][a]", "[*a*][a]", "*", "**", "_", "*_", "`", "<b>", "</b>", "<!--", "&", "&amp;", "\\", "(", ")", "\"", " \"a\n", "\n", "\n\n", "- ", "> ", "a", "a ", "\t", " ", "\u0390", "A", long}
	took := func(what string, seed uint64, work func()) {
		t.Helper()
		start := time.Now()
		work()
		// As in TestReadMarkdownTakesLittleTime, most of this is room for a slow machine.
		if d := time.Since(start); d > 3*time.Second {
			t.Errorf("seed %d: %s took %v", seed, what, d)
		} else if d > 500*time.Millisecond {
			t.Logf("seed %d: %s took %v", seed, what, d)
		}
	}
	refused, read := 0, 0
	const seeds = 40
	for seed := range uint64(seeds) {
		rng := rand.New(rand.NewPCG(seed, 2))
		text := func(size int) string {
			var b strings.Builder
			for b.Len() < size {
				one := pieces[rng.IntN(len(pieces))]
				if rng.IntN(2) == 0 {
					one += pieces[rng.IntN(len(pieces))]
				}
				b.WriteString(strings.Repeat(one, 1+rng.IntN(min(400, 1+(size-b.Len())/len(one)))))
			}
			return b.String()
		}
		defs := "[a]: /" + long + strings.Repeat("&a;", rng.IntN(20000)) + "\n[b]: /media/" + long + "\n[c]: /c '" + long + "'\n\n"
		// Few of the large files are within the limits, so most are small. The
		// size is that of the text: the definitions alone are larger than most.
		body := ""
		for size := 1 << (10 + rng.IntN(10)); len(body) < size; {
			body += text(1+rng.IntN(size)) + "\n\n"
		}
		file := strings.ToValidUTF8((defs + body)[:min(len(defs)+len(body), MaxMarkdownFile)], "")
		if len(file) <= len(defs) {
			t.Errorf("seed %d: the file holds no text", seed)
		}
		took("reading", seed, func() {
			body, err := readMarkdown([]byte(file), 1)
			if err != nil {
				refused++
				return
			}
			read++
			size := 0
			for _, b := range body.blocks {
				size += len(b.src) + len(b.alt)
				for _, s := range b.spans {
					size += len(s.text) + len(s.href)
				}
			}
			// The spaces at the ends of a piece of text can become pieces of their own.
			if size > 3*mdMaxRead {
				t.Errorf("seed %d: read %d bytes from a file of %d", seed, size, len(file))
			}
			if _, err := body.JSON(); err != nil {
				t.Error(err)
			}
		})

		var blocks []any
		for range 1 + rng.IntN(8) {
			children := []any{}
			for range rng.IntN(600) {
				one := pieces[rng.IntN(len(pieces)-1)]
				marks := []string{}
				for _, mark := range []string{"strong", "em", "underline", "code", []string{"a", "b"}[rng.IntN(2)]} {
					if rng.IntN(3) == 0 {
						marks = append(marks, mark)
					}
				}
				children = append(children, map[string]any{"text": strings.Repeat(one, 1+rng.IntN(5)), "marks": marks})
			}
			b := map[string]any{"_type": "block", "children": children, "markDefs": []any{
				map[string]any{"_type": "link", "_key": "a", "href": "/" + strings.Repeat("a", rng.IntN(10000))},
				map[string]any{"_type": "link", "_key": "b", "href": "/" + strings.Repeat("<", rng.IntN(10000))},
			}}
			if rng.IntN(2) == 0 {
				b["listItem"], b["level"] = "bullet", 1+rng.IntN(3)
			}
			blocks = append(blocks, b)
		}
		raw, err := json.Marshal(blocks)
		if err != nil {
			t.Fatal(err)
		}
		took("writing", seed, func() {
			markdown, err := writeAlone(raw, math.MaxInt)
			if err != nil {
				t.Fatal(err)
			}
			// A < in an address is written as two characters and in a comment as six.
			if most := 6*len(raw) + 2*MaxBodyBytes; len(markdown) > most {
				t.Errorf("seed %d: wrote %d bytes for a body of %d", seed, len(markdown), len(raw))
			}
		})
	}
	if refused == 0 || refused == seeds {
		t.Errorf("%d of %d files were refused, want some of each", refused, seeds)
	}
	t.Logf("%d of %d files were refused, %d read", refused, seeds, read)
}

// linkedText is a stored text block with n pieces of text in links to one
// address, and as many beside them.
func linkedText(address string, n int, more string) string {
	pair := `{"_type":"span","text":"a","marks":["l"]},{"_type":"span","text":"b"},`
	return `{"_type":"block",` + more + `"markDefs":[{"_type":"link","_key":"l","href":"` + address + `"}],"children":[` + strings.TrimSuffix(strings.Repeat(pair, n), ",") + `]}`
}

func TestWriteMarkdownCountsEveryUseOfAnAddress(t *testing.T) {
	address := "/" + strings.Repeat("a", 10<<10-1)
	const half = MaxBodyBytes / (10 << 10) / 2
	for name, more := range map[string]string{"paragraphs": "", "list items": `"listItem":"bullet","level":1,`} {
		// The third block is over what the first two leave, and the last one is not.
		body := "[" + strings.Join([]string{linkedText(address, half, more), linkedText(address, half-2, more), linkedText(address, half, more), linkedText("/b", 1, more)}, ",") + "]"
		markdown, err := writeAlone(json.RawMessage(body), math.MaxInt)
		if err != nil {
			t.Fatal(err)
		}
		if comments := strings.Count(markdown, "<!-- sill:block"); comments != 1 || !strings.HasSuffix(markdown, "[a](/b)b\n") {
			t.Errorf("%s: %d blocks are comments, want the third of four", name, comments)
		}
		if size := strings.Count(markdown, address) * len(address); size > MaxBodyBytes+len(address) {
			t.Errorf("%s: wrote %d bytes of addresses, want at most %d", name, size, MaxBodyBytes)
		}
	}
}

func TestWriteMarkdownStopsAtItsLimit(t *testing.T) {
	body := json.RawMessage("[" + p(span("one")) + "," + p(span("two")) + "]")
	const want = "one\n\ntwo\n"
	if got, err := writeAlone(body, len(want)); err != nil || got != want {
		t.Errorf("at the limit: %q %v", got, err)
	}
	if _, err := writeAlone(body, len(want)-1); !errors.Is(err, ErrMarkdownZipTooLarge) {
		t.Errorf("over the limit: error %v, want %v", err, ErrMarkdownZipTooLarge)
	}
}

func TestWriteMarkdownSharesWorkBetweenBlocks(t *testing.T) {
	bold := func(more string) string {
		return `{"_type":"block",` + more + `"children":[{"_type":"span","text":"a","marks":["strong"]}]}`
	}
	// One of them costs as much as its markers cost in a short paragraph.
	one := int64(mdMarkers([]byte("**a**")) * mdMarkerWork)
	for name, more := range map[string]string{"paragraphs": "", "list items": `"listItem":"bullet","level":1,`} {
		body := json.RawMessage("[" + strings.Join([]string{bold(more), bold(more), bold(more), p(span("b"))}, ",") + "]")
		work := newMDWork(2*one + one/2)
		markdown, err := writeMarkdown(body, nil, math.MaxInt, &work)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Count(markdown, "**a**") != 2 || strings.Count(markdown, "<!-- sill:block") != 1 || !strings.HasSuffix(markdown, "\nb\n") {
			t.Errorf("%s: wrote %q, want the third of four blocks as a comment", name, markdown)
		}
		if work.written != one/2 {
			t.Errorf("%s: %d of the work is left, want %d", name, work.written, one/2)
		}
		// The next entry of the same zip gets only the rest.
		if markdown, err = writeMarkdown(body, nil, math.MaxInt, &work); err != nil || strings.Contains(markdown, "**a**") {
			t.Errorf("%s: the next entry is %q %v, want its bold texts as comments", name, markdown, err)
		}
	}
}

// An import has one limit on the formatting of a whole file.
func TestAnImportReadsWhatAnExportWrote(t *testing.T) {
	// 400 pieces of bold text, each on two lines.
	children := strings.TrimSuffix(strings.Repeat(`{"text":"a\nb","marks":["strong"]},{"text":" "},`, 400), ",")
	block := `{"_type":"block","children":[` + children + `]}`
	markdown := checkMarkdownRoundTrip(t, json.RawMessage("["+strings.TrimSuffix(strings.Repeat(block+",", 10), ",")+"]"))
	if kept := strings.Count(markdown, "<!-- sill:block"); kept == 0 || kept == 10 {
		t.Errorf("%d of 10 blocks are comments, want the ones after the limit", kept)
	}
}

func TestReadMarkdownLines(t *testing.T) {
	lines := func(n int) string { return strings.Repeat("a\n", n) }
	if _, err := readMarkdown([]byte("b\n\n"+lines(mdMaxLines+1)), 3); err == nil || !strings.Contains(err.Error(), "line 5: the paragraph has too many lines") {
		t.Errorf("a line too many: error %v, want a refusal of line 5", err)
	}
	for name, text := range map[string]string{"a paragraph": lines(mdMaxLines), "a list": strings.Repeat("- a\n", mdMaxLines+1), "code": "```\n" + lines(mdMaxLines+1) + "```\n"} {
		if _, err := readMarkdown([]byte(text), 1); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	// A stored text with more lines is kept as JSON.
	raw, err := json.Marshal([]any{map[string]any{"_type": "block", "_key": "a", "style": "normal", "markDefs": []any{},
		"children": []any{map[string]any{"_type": "span", "_key": "b", "text": lines(mdMaxLines) + "a", "marks": []any{}}}}})
	if err != nil {
		t.Fatal(err)
	}
	checkMarkdownRoundTrip(t, raw)
}

func TestReadMarkdownDeepLists(t *testing.T) {
	list, items := "> a\n\n", 0
	for level := range MaxListLevel {
		list += "> " + strings.Repeat("  ", level) + "- b\n"
	}
	body, err := readMarkdown([]byte(list), 1)
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range body.blocks {
		if b.listItem != "" {
			items++
			if b.level != items {
				t.Errorf("item %d has level %d", items, b.level)
			}
		}
	}
	if items != MaxListLevel {
		t.Errorf("read %d items, want %d", items, MaxListLevel)
	}
}

func TestMarkdownMarkers(t *testing.T) {
	for text, want := range map[string]int{"a*b**c_d": 3, `\**a`: 1, "\\``a": 1, `\*a\_`: 0, "*_*": 3, "[a](<b>)": 3, strings.Repeat("*", 10): 1, strings.Repeat("*", 11) + "_": 3} {
		if got := mdMarkers([]byte(text)); got != want {
			t.Errorf("%q has %d markers, want %d", text, got, want)
		}
	}
}

func TestReadFrontMatterTakesLittleTime(t *testing.T) {
	repeat := func(s string) string { return strings.Repeat(s, MaxMarkdownFile/len(s)) }
	numbered := func(format string) string {
		var b strings.Builder
		for i := 0; b.Len() < MaxMarkdownFile; i++ {
			fmt.Fprintf(&b, format, i)
		}
		return b.String()
	}
	for name, front := range map[string]string{
		"nested lists": "fields: " + repeat("["), "nested maps": "fields: " + repeat("{a: "), "dashes": "fields:\n  " + repeat("- "), "comments": repeat("# a\n"),
		"keys": numbered("k%d: 1\n"), "keys of a map": "fields: {" + numbered("k%d: 1, ") + "}", "anchors": numbered("k%d: &a%[1]d 1\n"), "question marks": repeat("? "),
		"quotes": "title: \"" + repeat("\\n"), "literal": "title: |\n" + repeat("  a\n"), "colons": repeat(": "), "tags": repeat("!a "), "bangs": repeat("!"), "indents": repeat("a:\n "), "tabs": repeat("\t"),
		"merges": "a: &a {b: 1}\n" + repeat("<<: *a\n"), "laughs": "a: &a [x, x]\nb: &b [*a, *a]\nfields: {c: *b}\n",
	} {
		start := time.Now()
		_, _, _ = readFrontMatter(front)
		if took := time.Since(start); took > 10*time.Second {
			t.Errorf("%s took %v", name, took)
		} else if took > 500*time.Millisecond {
			t.Logf("%s took %v", name, took)
		}
	}
}

func FuzzFrontMatter(f *testing.F) {
	for _, seed := range []string{"a", " a ", "no", "1.0", "2026-01-01", "a: b # c", "- a", "a\nb\n", "\n---\n", "\t", "~", "\"'", "\u2028\u0085\ufeff\x7f", "*a", "&a", "!!int 1", "<<", "\r\n", "\ta\n\tb", "שלום"} {
		f.Add(seed, seed, 1.5)
	}
	f.Fuzz(func(t *testing.T, title, key string, number float64) {
		if !utf8.ValidString(title) || !utf8.ValidString(key) || math.IsNaN(number) || math.IsInf(number, 0) {
			return
		}
		value := map[string]any{key: []any{title, number, true, nil, map[string]any{key: title}}, "a": title}
		fields, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		front := frontMatter{Title: yamlText(title), Slug: "a", Lang: "en", Type: "post", Excerpt: yamlText(key), SEO: markedSEO{Title: yamlText(key), Description: yamlText(title)}}
		if front.Fields, err = fieldsYAML(fields); err != nil {
			t.Fatal(err)
		}
		file, err := markdownFile(front, "body\n")
		if err != nil {
			t.Fatal(err)
		}
		in, notes, err := openMarkdownFile(file)
		if err != nil || len(notes) > 0 || in.text != "\nbody\n" {
			t.Fatalf("read %q: %v %q, body %q", file, err, notes, in.text)
		}
		var seo markedSEO
		if err := json.Unmarshal(in.SEO, &seo); in.SEO != nil && err != nil {
			t.Fatal(err)
		}
		if in.Title != title || *in.Excerpt != key || seo != front.SEO {
			t.Fatalf("read %q as %q %q %q", file, in.Title, *in.Excerpt, in.SEO)
		}
		var got, want any
		if json.Unmarshal(in.Fields, &got) != nil || json.Unmarshal(fields, &want) != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("fields %s read back as %s from\n%s", fields, in.Fields, file)
		}
	})
}

// writeWithin writes body with this much work left for what is written and for
// the tries that are not.
func writeWithin(t *testing.T, body string, written, rejected int64) (markdown string, left mdWork) {
	t.Helper()
	left = mdWork{written, rejected}
	markdown, err := writeMarkdown(json.RawMessage(body), nil, math.MaxInt, &left)
	if err != nil {
		t.Fatal(err)
	}
	return markdown, left
}

func TestWriteMarkdownTakesOnlyTheWorkOfWhatItWrites(t *testing.T) {
	// Bold beside a letter can only be written with tags, so the try with signs
	// is rejected.
	const tagged = `"children":[{"_type":"span","text":"a"},{"_type":"span","text":"(b)","marks":["strong"]}]}`
	cost := func(markdown string) int64 { return int64(mdMarkers([]byte(markdown)) * mdMarkerWork) }
	const item = `"listItem":"bullet","level":1,`
	for _, tt := range []struct {
		name, body, want string
		cost             int64
	}{
		{"a paragraph written with tags", `[{"_type":"block",` + tagged + `]`, "a<strong>(b)</strong>\n", cost("a<strong>(b)</strong>")},
		{"a list item written with tags", `[{"_type":"block",` + item + tagged + `]`, "- a<strong>(b)</strong>\n", cost("a<strong>(b)</strong>")},
		// A list cannot start two levels deep, so the first item is a comment.
		{"an item left out of its list", `[{"_type":"block","listItem":"bullet","level":2,"children":[{"text":"c","marks":["strong"]}]},{"_type":"block","children":[{"text":"d","marks":["em"]}]}]`,
			"*d*\n", cost("*d*")},
	} {
		markdown, left := writeWithin(t, tt.body, tt.cost, mdMaxWork)
		if !strings.HasSuffix(markdown, tt.want) || left.written != 0 || left.rejected >= mdMaxWork {
			t.Errorf("%s: wrote %q with %d and %d left, want it to end in %q, none left to write and less for rejected tries", tt.name, markdown, left.written, left.rejected, tt.want)
		}
		// With no work left for rejected tries, they come out of what is written,
		// which bounds the time an export takes.
		if markdown, _ = writeWithin(t, tt.body, tt.cost, 0); !strings.Contains(markdown, "<!-- sill:block") || strings.HasSuffix(markdown, tt.want) {
			t.Errorf("%s, no work for rejected tries: wrote %q, want a comment", tt.name, markdown)
		}
	}
}

func TestATextRefusedWhileItIsReadCountsAsARejectedTry(t *testing.T) {
	work := newMDWork(mdMaxWork)
	taken, ok := work.try("**a**\n\n<!-- sill:block [ -->\n", nil, 0, mdBlock{})
	if ok || taken != 0 || work.written != mdMaxWork || work.rejected == mdMaxWork {
		t.Errorf("try = %d, %v with %+v left, want a refusal that takes from rejected only", taken, ok, work)
	}
}

func BenchmarkWriteMarkdown(b *testing.B) {
	link := linkedText("/"+strings.Repeat("a", MaxBodyBytes/20-100), 20, "")
	for name, start := range map[string]string{"text": `{"_type":"span","text":"a"}`, "tag": `{"_type":"span","text":"a","marks":["underline"]}`} {
		b.Run(name, func(b *testing.B) {
			body := json.RawMessage("[" + strings.Replace(link, `"children":[`, `"children":[`+start+",", 1) + "]")
			for b.Loop() {
				if _, err := writeAlone(body, math.MaxInt); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
