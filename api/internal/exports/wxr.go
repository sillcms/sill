package exports

import (
	"encoding/json"
	"html"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"gocms/api/internal/content"
	"gocms/api/internal/media"
)

// wxrHeader opens a WordPress eXtended RSS 1.2 file, the format the WordPress
// importer reads.
func wxrHeader(site string) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0" xmlns:excerpt="http://wordpress.org/export/1.2/excerpt/" xmlns:content="http://purl.org/rss/1.0/modules/content/" xmlns:wfw="http://wellformedweb.org/CommentAPI/" xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:wp="http://wordpress.org/export/1.2/">
<channel>
<title>Sill export</title>
`)
	tag(&b, "link", site)
	b.WriteString("<description></description>\n<wp:wxr_version>1.2</wp:wxr_version>\n")
	tag(&b, "wp:base_site_url", site)
	tag(&b, "wp:base_blog_url", site)
	return b.String()
}

const wxrFooter = "</channel>\n</rss>\n"

// WordPress has no languages, so the Sill id, language and translation group
// travel as post meta.
func wxrEntry(e content.Entry, postID int, mediaIDs map[uuid.UUID]int, site string) string {
	date := e.CreatedAt
	if e.PublishedAt != nil {
		date = *e.PublishedAt
	} else if e.PublishAt != nil {
		date = *e.PublishAt
	}
	var b strings.Builder
	b.WriteString("<item>\n")
	tag(&b, "title", e.Title)
	tag(&b, "pubDate", date.UTC().Format(time.RFC1123Z))
	b.WriteString("<dc:creator></dc:creator>\n")
	b.WriteString(`<guid isPermaLink="false">` + e.ID.String() + "</guid>\n<description></description>\n")
	cdata(&b, "content:encoded", bodyHTML(e.Body, site))
	cdata(&b, "excerpt:encoded", e.Excerpt)
	postFields(&b, postID, date, e.UpdatedAt, e.Slug, wxrStatus(e.Status), e.Type)
	meta(&b, "_sill_id", e.ID.String())
	meta(&b, "_sill_lang", e.Lang)
	meta(&b, "_sill_translation_group", e.TranslationGroup.String())
	if e.CoverMediaID != nil {
		if id, ok := mediaIDs[*e.CoverMediaID]; ok {
			meta(&b, "_thumbnail_id", strconv.Itoa(id))
		}
	}
	b.WriteString("</item>\n")
	return b.String()
}

func wxrAttachment(m media.Item, postID int, site string) string {
	var b strings.Builder
	b.WriteString("<item>\n")
	tag(&b, "title", m.Filename)
	tag(&b, "pubDate", m.CreatedAt.UTC().Format(time.RFC1123Z))
	b.WriteString("<dc:creator></dc:creator>\n")
	b.WriteString(`<guid isPermaLink="false">` + m.ID.String() + "</guid>\n<description></description>\n")
	cdata(&b, "content:encoded", "")
	cdata(&b, "excerpt:encoded", m.Caption)
	postFields(&b, postID, m.CreatedAt, m.CreatedAt, "", "inherit", "attachment")
	tag(&b, "wp:attachment_url", site+m.URL)
	meta(&b, "_wp_attachment_image_alt", m.Alt)
	meta(&b, "_sill_id", m.ID.String())
	b.WriteString("</item>\n")
	return b.String()
}

func postFields(b *strings.Builder, postID int, date, modified time.Time, slug, status, postType string) {
	const wpTime = "2006-01-02 15:04:05"
	tag(b, "wp:post_id", strconv.Itoa(postID))
	for _, f := range []struct {
		name string
		at   time.Time
	}{{"wp:post_date", date}, {"wp:post_date_gmt", date}, {"wp:post_modified", modified}, {"wp:post_modified_gmt", modified}} {
		tag(b, f.name, f.at.UTC().Format(wpTime))
	}
	tag(b, "wp:comment_status", "closed")
	tag(b, "wp:ping_status", "closed")
	tag(b, "wp:post_name", slug)
	tag(b, "wp:status", status)
	tag(b, "wp:post_parent", "0")
	tag(b, "wp:menu_order", "0")
	tag(b, "wp:post_type", postType)
	tag(b, "wp:post_password", "")
	tag(b, "wp:is_sticky", "0")
}

func wxrStatus(status string) string {
	switch status {
	case "published":
		return "publish"
	case "scheduled":
		return "future"
	default:
		return status
	}
}

func tag(b *strings.Builder, name, value string) {
	b.WriteString("<" + name + ">" + html.EscapeString(xmlChars(value)) + "</" + name + ">\n")
}

// cdata keeps the body readable in the file; a "]]>" in the text would end the
// section early, so it is split across two sections.
func cdata(b *strings.Builder, name, value string) {
	b.WriteString("<" + name + "><![CDATA[" + strings.ReplaceAll(xmlChars(value), "]]>", "]]]]><![CDATA[>") + "]]></" + name + ">\n")
}

// xmlChars drops the control characters XML 1.0 does not allow even when
// escaped, which would make the whole file unreadable to an XML parser.
func xmlChars(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 && r != '\t' && r != '\n' && r != '\r' || r == 0xFFFE || r == 0xFFFF {
			return -1
		}
		return r
	}, s)
}

func meta(b *strings.Builder, key, value string) {
	b.WriteString("<wp:postmeta>\n")
	tag(b, "wp:meta_key", key)
	cdata(b, "wp:meta_value", value)
	b.WriteString("</wp:postmeta>\n")
}

type ptSpan struct {
	Text  string   `json:"text"`
	Marks []string `json:"marks"`
}

type ptBlock struct {
	Type     string   `json:"_type"`
	Style    string   `json:"style"`
	ListItem string   `json:"listItem"`
	Children []ptSpan `json:"children"`
	MarkDefs []struct {
		Key  string `json:"_key"`
		Type string `json:"_type"`
		Href string `json:"href"`
	} `json:"markDefs"`
	ptImage
	Images    []ptImage `json:"images"`
	URL       string    `json:"url"`
	Title     string    `json:"title"`
	Text      string    `json:"text"`
	Href      string    `json:"href"`
	Code      *string   `json:"code"`
	HeaderRow bool      `json:"headerRow"`
	Rows      []struct {
		Cells []string `json:"cells"`
	} `json:"rows"`
}

type ptImage struct {
	Src     string `json:"src"`
	Alt     string `json:"alt"`
	Caption string `json:"caption"`
	Width   int    `json:"width"`
	Height  int    `json:"height"`
}

var (
	ptDecorators = map[string]string{"strong": "strong", "em": "em", "code": "code", "underline": "u"}
	ptStyles     = map[string]string{"normal": "p", "h2": "h2", "h3": "h3", "h4": "h4", "blockquote": "blockquote"}
)

// bodyHTML renders a Portable Text body the way the public site's renderer
// does, plus the block types the site draws with its own components. Image
// sources become absolute so an importer can fetch them from site.
func bodyHTML(raw json.RawMessage, site string) string {
	var blocks []ptBlock
	if err := json.Unmarshal(raw, &blocks); err != nil {
		return ""
	}
	var b strings.Builder
	openList := ""
	for _, bl := range blocks {
		listTag := map[string]string{"number": "ol", "bullet": "ul"}[bl.ListItem]
		if bl.Type != "block" {
			listTag = ""
		}
		if openList != "" && openList != listTag {
			b.WriteString("</" + openList + ">")
			openList = ""
		}
		switch bl.Type {
		case "block":
			if listTag != "" {
				if openList == "" {
					openList = listTag
					b.WriteString("<" + listTag + ">")
				}
				b.WriteString("<li>" + spansHTML(bl) + "</li>")
				continue
			}
			t, ok := ptStyles[bl.Style]
			if !ok {
				t = "p"
			}
			b.WriteString("<" + t + ">" + spansHTML(bl) + "</" + t + ">")
		case "image":
			figureHTML(&b, []ptImage{bl.ptImage}, bl.Caption, site)
		case "gallery":
			figureHTML(&b, bl.Images, bl.Caption, site)
		case "video":
			label := bl.Title
			if label == "" {
				label = bl.URL
			}
			b.WriteString(`<figure><a href="` + html.EscapeString(safeHref(bl.URL)) + `">` + html.EscapeString(label) + "</a>")
			if bl.Caption != "" {
				b.WriteString("<figcaption>" + html.EscapeString(bl.Caption) + "</figcaption>")
			}
			b.WriteString("</figure>")
		case "divider":
			b.WriteString("<hr>")
		case "button":
			b.WriteString(`<p><a href="` + html.EscapeString(safeHref(bl.Href)) + `">` + html.EscapeString(bl.Text) + "</a></p>")
		case "code", "codeBlock":
			code := ""
			if bl.Code != nil {
				code = *bl.Code
			} else {
				for _, s := range bl.Children {
					code += s.Text
				}
			}
			b.WriteString("<pre><code>" + html.EscapeString(code) + "</code></pre>")
		case "table":
			tableHTML(&b, bl)
		}
	}
	if openList != "" {
		b.WriteString("</" + openList + ">")
	}
	return b.String()
}

func spansHTML(bl ptBlock) string {
	var b strings.Builder
	for _, s := range bl.Children {
		out := strings.ReplaceAll(html.EscapeString(s.Text), "\n", "<br>")
		for _, mark := range s.Marks {
			if t, ok := ptDecorators[mark]; ok {
				out = "<" + t + ">" + out + "</" + t + ">"
				continue
			}
			for _, d := range bl.MarkDefs {
				if d.Key == mark && d.Type == "link" {
					out = `<a href="` + html.EscapeString(safeHref(d.Href)) + `">` + out + "</a>"
					break
				}
			}
		}
		b.WriteString(out)
	}
	return b.String()
}

func figureHTML(b *strings.Builder, images []ptImage, caption, site string) {
	b.WriteString("<figure>")
	for _, img := range images {
		src := img.Src
		if strings.HasPrefix(src, "/media/") {
			src = site + src
		}
		b.WriteString(`<img src="` + html.EscapeString(src) + `" alt="` + html.EscapeString(img.Alt) +
			`" width="` + strconv.Itoa(img.Width) + `" height="` + strconv.Itoa(img.Height) + `">`)
	}
	if caption != "" {
		b.WriteString("<figcaption>" + html.EscapeString(caption) + "</figcaption>")
	}
	b.WriteString("</figure>")
}

func tableHTML(b *strings.Builder, bl ptBlock) {
	b.WriteString("<table>")
	for i, row := range bl.Rows {
		cell := "td"
		if i == 0 && bl.HeaderRow {
			cell = "th"
			b.WriteString("<thead>")
		} else if i == 0 || (i == 1 && bl.HeaderRow) {
			b.WriteString("<tbody>")
		}
		b.WriteString("<tr>")
		for _, c := range row.Cells {
			b.WriteString("<" + cell + ">" + html.EscapeString(c) + "</" + cell + ">")
		}
		b.WriteString("</tr>")
		if i == 0 && bl.HeaderRow {
			b.WriteString("</thead>")
		}
	}
	if len(bl.Rows) > 1 || (len(bl.Rows) == 1 && !bl.HeaderRow) {
		b.WriteString("</tbody>")
	}
	b.WriteString("</table>")
}

// safeHref matches the site renderer: browsers read a backslash as a slash and
// drop tabs and newlines, so "/\evil" or "/\t/evil" would leave the site.
func safeHref(href string) string {
	lower := strings.ToLower(href)
	ok := strings.HasPrefix(lower, "http:") || strings.HasPrefix(lower, "https:") || strings.HasPrefix(lower, "mailto:") ||
		(strings.HasPrefix(href, "/") && !strings.HasPrefix(href, "//"))
	if !ok || strings.ContainsFunc(href, func(r rune) bool { return r == '\\' || r < 0x20 || r == 0x7f }) {
		return "#"
	}
	return href
}
