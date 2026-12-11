package gutenberg

import (
	"net/url"
	"path"
	"regexp"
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
// An image block carries no link, so a link around an image must wrap only
// images and be one the block may drop (see imageOnlyLink). linkTo is the
// block's link setting (core/image's linkDestination, core/gallery's linkTo);
// src may hold inner block delimiters, and an inner block's own
// linkDestination then decides for the images inside it.
func accounted(src []*html.Node, out []ptBlock, images []ImageRef, linkTo string) bool {
	texts, hrefs, dividers := inventory(out)
	srcs := map[string]int{}
	for _, r := range images {
		srcs[r.URL]++
	}
	var pieces []string
	dests := []string{linkTo}
	ok := true
	var visit func(e *html.Node) bool
	visit = func(e *html.Node) bool {
		if !ok {
			return false
		}
		switch e.Type {
		case html.TextNode:
			if t := stripSpace(e.Data); t != "" {
				pieces = append(pieces, t)
			}
			return false
		case html.CommentNode:
			// Comments carry nothing a reader sees; a block delimiter sets the
			// link setting for the images up to its closer.
			if d, isDelim := readDelimiter("<!--"+e.Data+"-->", 0); isDelim && !d.void {
				if d.closer {
					dests = dests[:max(1, len(dests)-1)]
				} else {
					v, _ := d.attrs["linkDestination"].(string)
					dests = append(dests, v)
				}
			}
			return false
		case html.ElementNode:
		default:
			return false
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
			case holdsImage(e):
				ok = imageOnlyLink(e, href, dests[len(dests)-1])
			case hrefs[href] > 0:
				hrefs[href]--
			default:
				ok = false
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
		case atom.Table:
			// The converter writes a table's caption after its rows.
			for _, caption := range []bool{false, true} {
				for ch := e.FirstChild; ch != nil; ch = ch.NextSibling {
					if (ch.DataAtom == atom.Caption) == caption {
						walkNodes(ch, visit)
					}
				}
			}
			return false
		}
		return ok
	}
	for _, n := range src {
		walkNodes(n, visit)
	}
	return ok && placed(pieces, texts)
}

// placed reports whether every piece of source text, in document order, has a
// place of its own in the output fields. Within a field the pieces must come
// in order: each is matched at its first occurrence after the previous one,
// which finds a place for all of them whenever one exists. Fields are tried
// from the one the last piece matched, then onward, then from the start, so a
// field written out of document order can still take its pieces.
func placed(pieces []string, fields []field) bool {
	cur := 0
	for _, p := range pieces {
		found := false
		for k := range fields {
			i := (cur + k) % len(fields)
			f := &fields[i]
			if f.whole {
				if f.at == 0 && f.text == p {
					f.at, cur, found = len(p), i, true
					break
				}
				continue
			}
			if j := strings.Index(f.text[f.at:], p); j >= 0 {
				f.at += j + len(p)
				cur, found = i, true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// field is one text value of the output, whitespace removed. at is how much
// of it earlier pieces have used. A whole field comes from a single source
// string, such as a video URL, and only that string may use it, so loose text
// that happens to occur inside the URL is not taken as accounted for.
type field struct {
	text  string
	at    int
	whole bool
}

// holdsImage reports whether an element has an <img> inside it.
func holdsImage(n *html.Node) bool {
	found := false
	walkElements(n, func(e *html.Node) bool {
		found = found || e.DataAtom == atom.Img
		return !found
	})
	return found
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

// inventory lists what converted blocks show a reader: their text fields in
// document order, their link targets and their dividers.
func inventory(out []ptBlock) ([]field, map[string]int, int) {
	var texts []field
	hrefs := map[string]int{}
	dividers := 0
	add := func(v any) {
		if s, _ := v.(string); s != "" {
			texts = append(texts, field{text: stripSpace(s)})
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
		case "image":
			add(b["caption"])
		case "video":
			if u, _ := b["url"].(string); u != "" {
				texts = append(texts, field{text: stripSpace(u), whole: true})
			}
			add(b["caption"])
		case "gallery":
			for _, img := range anySlice(b["images"]) {
				if m, ok := img.(ptBlock); ok {
					add(m["caption"])
				}
			}
			add(b["caption"])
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

// imageOnlyLink reports whether a, a link around an image, wraps images and
// nothing else, and leads to them, so a Sill image block can drop it without
// losing a destination. linkTo is the link setting of the block holding the
// images: "media" or "attachment" says the link leads to the image's file or
// attachment page; "none" or no setting leaves it to linksToImage; anything
// else ("custom" above all) is a destination of its own.
func imageOnlyLink(a *html.Node, href string, linkTo string) bool {
	images := 0
	ok := true
	walkNodes(a, func(e *html.Node) bool {
		switch {
		case !ok:
		case e.Type == html.TextNode:
			ok = strings.TrimSpace(e.Data) == ""
		case e.Type == html.ElementNode && e.DataAtom == atom.Img:
			images++
			switch linkTo {
			case "media", "attachment", "file", "post":
			case "", "none":
				ok = linksToImage(href, e)
			default:
				ok = false
			}
		}
		return ok
	})
	return ok && images > 0
}

// linksToImage reports whether href leads to img itself: its file in any size
// WordPress generated, or its attachment page by ID, on the same site as the
// image. Anything that may lead elsewhere is a destination of its own: another
// host or scheme, a query or fragment on the file, an ID on another route.
func linksToImage(href string, img *html.Node) bool {
	u, err := url.Parse(href)
	if err != nil {
		return false
	}
	s, err := url.Parse(strings.TrimSpace(attr(img, "src")))
	if err != nil || !sameSite(u, s) || s.RawQuery != "" || s.ForceQuery || s.Fragment != "" {
		return false
	}
	if u.Fragment != "" || strings.Contains(href, "#") {
		return false
	}
	if u.RawQuery != "" || u.ForceQuery {
		return attachmentLink(u, s, img)
	}
	ext := path.Ext(u.Path)
	return ext != "" && ext != "." && mediaFile(u.Path) == mediaFile(s.Path)
}

// sameSite reports whether two absolute http(s) URLs share scheme and host.
func sameSite(u, s *url.URL) bool {
	web := func(x *url.URL) bool {
		return (x.Scheme == "http" || x.Scheme == "https") && x.Host != "" && x.User == nil && x.Opaque == ""
	}
	return web(u) && web(s) && u.Scheme == s.Scheme && strings.EqualFold(u.Host, s.Host)
}

// attachmentLink reports whether u is WordPress's attachment page for img:
// ?attachment_id=N alone, on the site root or the WordPress directory the
// image was uploaded under.
func attachmentLink(u, s *url.URL, img *html.Node) bool {
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil || len(q) != 1 || len(q["attachment_id"]) != 1 {
		return false
	}
	n := imageID(img)
	if n == 0 || q.Get("attachment_id") != strconv.Itoa(n) {
		return false
	}
	dir := strings.TrimSuffix(u.Path, "index.php")
	if dir == "" {
		dir = "/"
	}
	return strings.HasSuffix(dir, "/") && strings.HasPrefix(s.Path, dir)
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
