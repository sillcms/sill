package gutenberg

import (
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// accounted reports whether out, the blocks converted from src, carries
// everything src shows a reader. This is the one rule every block converter
// passes before its output is kept: each piece of text in src appears in the
// output, each link appears as a link, each <img> has a src and became an
// image (images lists the references recorded while converting), each <hr>
// became a divider, and src holds no element Sill has no reading for. A
// converter that reads only the fields it knows therefore cannot drop loose
// text, a link inside text it flattens, or an element it skipped: the block
// is kept as imported HTML instead.
//
// A link that wraps only images may be missing from the output when it leads
// to those images (see linksToImage), or when mediaLinks is set because the
// block says its images link to their files or attachment pages.
func accounted(src []*html.Node, out []ptBlock, images []ImageRef, mediaLinks bool) bool {
	texts, hrefs, dividers := inventory(out)
	srcs := map[string]int{}
	for _, r := range images {
		srcs[r.URL]++
	}
	var pieces []string
	ok := true
	visit := func(e *html.Node) bool {
		if !ok {
			return false
		}
		switch e.Type {
		case html.TextNode:
			if t := stripSpace(e.Data); t != "" {
				pieces = append(pieces, t)
			}
			return false
		case html.ElementNode:
		default:
			return false // comments carry nothing a reader sees
		}
		if isUnparsed(e) || !readable[e.DataAtom] {
			ok = false
			return false
		}
		switch e.DataAtom {
		case atom.A:
			href := strings.TrimSpace(attr(e, "href"))
			switch {
			case href == "":
			case hrefs[href] > 0:
				hrefs[href]--
			default:
				ok = imageOnlyLink(e, href, mediaLinks)
			}
		case atom.Img:
			s := strings.TrimSpace(attr(e, "src"))
			if s == "" || srcs[s] == 0 {
				ok = false
				break
			}
			srcs[s]--
		case atom.Hr:
			ok = dividers > 0
			dividers--
		}
		return ok
	}
	for _, n := range src {
		walkNodes(n, visit)
	}
	if !ok {
		return false
	}
	// Longer pieces first, so a short piece cannot take the only copy of
	// text a longer one needs.
	slices.SortStableFunc(pieces, func(a, b string) int { return len(b) - len(a) })
	for _, p := range pieces {
		found := false
		for i, t := range texts {
			if j := strings.Index(t, p); j >= 0 {
				texts[i] = t[:j] + strings.Repeat("\x00", len(p)) + t[j+len(p):]
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// readable holds the elements the converters know how to read. Anything else
// (an iframe, a form, an svg, a <picture> source) fails accounted.
var readable = func() map[atom.Atom]bool {
	m := map[atom.Atom]bool{}
	for a := range decorators {
		m[a] = true
	}
	for a := range plainInline {
		m[a] = true
	}
	for a := range containers {
		m[a] = true
	}
	for a := range headingStyles {
		m[a] = true
	}
	for _, a := range []atom.Atom{
		atom.A, atom.Img, atom.Br, atom.Blockquote, atom.Cite, atom.Ul, atom.Ol, atom.Li, atom.Pre,
		atom.Hr, atom.Figcaption, atom.Table, atom.Thead, atom.Tbody, atom.Tfoot, atom.Tr, atom.Td,
		atom.Th, atom.Caption, atom.Colgroup, atom.Col,
	} {
		m[a] = true
	}
	return m
}()

// inventory lists what converted blocks show a reader: their text, with
// whitespace removed, one string per field; their link targets; and their
// dividers.
func inventory(out []ptBlock) ([]string, map[string]int, int) {
	var texts []string
	hrefs := map[string]int{}
	dividers := 0
	add := func(v any) {
		if s, _ := v.(string); s != "" {
			texts = append(texts, stripSpace(s))
		}
	}
	for _, b := range out {
		switch b["_type"] {
		case "block":
			var sb strings.Builder
			for _, ch := range anySlice(b["children"]) {
				if s, ok := ch.(ptBlock); ok {
					t, _ := s["text"].(string)
					sb.WriteString(t)
				}
			}
			add(sb.String())
			for _, d := range anySlice(b["markDefs"]) {
				if def, ok := d.(ptBlock); ok {
					if h, _ := def["href"].(string); h != "" {
						hrefs[h]++
					}
				}
			}
		case "image", "video":
			add(b["caption"])
			add(b["url"])
		case "gallery":
			add(b["caption"])
			for _, img := range anySlice(b["images"]) {
				if m, ok := img.(ptBlock); ok {
					add(m["caption"])
				}
			}
		case "table":
			for _, r := range anySlice(b["rows"]) {
				if row, ok := r.(ptBlock); ok {
					for _, cell := range anySlice(row["cells"]) {
						add(cell)
					}
				}
			}
		case "code":
			add(b["code"])
		case "button":
			add(b["text"])
			if h, _ := b["href"].(string); h != "" {
				hrefs[h]++
			}
		case "divider":
			dividers++
		}
	}
	return texts, hrefs, dividers
}

func anySlice(v any) []any {
	s, _ := v.([]any)
	return s
}

func stripSpace(s string) string {
	return strings.Join(strings.FieldsFunc(s, unicode.IsSpace), "")
}

// imageOnlyLink reports whether a, a link the output does not carry, wraps
// images and nothing else, and leads to them, so a Sill image block can drop
// it without losing a destination.
func imageOnlyLink(a *html.Node, href string, mediaLinks bool) bool {
	images := 0
	ok := true
	walkNodes(a, func(e *html.Node) bool {
		switch {
		case !ok:
		case e.Type == html.TextNode:
			ok = strings.TrimSpace(e.Data) == ""
		case e.Type == html.ElementNode && e.DataAtom == atom.Img:
			images++
			ok = mediaLinks || linksToImage(href, e)
		}
		return ok
	})
	return ok && images > 0
}

// linksToImage reports whether href leads to img itself: its file in any
// size WordPress generated, or its attachment page by ID. Any other target,
// even one that ends in an image extension, is a destination of its own.
func linksToImage(href string, img *html.Node) bool {
	u, err := url.Parse(href)
	if err != nil {
		return false
	}
	if id := u.Query().Get("attachment_id"); id != "" {
		n := imageID(img)
		return n > 0 && id == strconv.Itoa(n)
	}
	s, err := url.Parse(strings.TrimSpace(attr(img, "src")))
	if err != nil || u.Path == "" {
		return false
	}
	return mediaFile(u.Path) == mediaFile(s.Path)
}

// sizeSuffix matches the suffix WordPress adds to a resized, scaled or
// rotated copy of an upload: a-300x200.jpg and a-scaled.jpg are both a.jpg.
var sizeSuffix = regexp.MustCompile(`-(\d+x\d+|scaled|rotated)$`)

func mediaFile(p string) string {
	ext := path.Ext(p)
	return sizeSuffix.ReplaceAllString(strings.TrimSuffix(p, ext), "") + strings.ToLower(ext)
}

// imageID reads the attachment ID WordPress writes on an <img>, or 0.
func imageID(e *html.Node) int {
	for _, cls := range strings.Fields(attr(e, "class")) {
		if id, ok := strings.CutPrefix(cls, "wp-image-"); ok {
			if n, err := strconv.Atoi(id); err == nil && n > 0 {
				return n
			}
		}
	}
	n, _ := strconv.Atoi(attr(e, "data-id"))
	return max(n, 0)
}
