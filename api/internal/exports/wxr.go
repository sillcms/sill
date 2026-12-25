package exports

import (
	"bytes"
	"encoding/json"
	"html"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"gocms/api/internal/content"
	"gocms/api/internal/media"
)

// wxrSite is what every item needs besides its own record: the public site
// URL for links and the site's time zone for WordPress's local dates.
type wxrSite struct {
	url string
	loc *time.Location
}

// wxrAuthor is a user named on exported entries. The login is the user id:
// Sill has no logins, and an export should not spread email addresses.
type wxrAuthor struct {
	ID   uuid.UUID
	Name string
}

type wxrTerm struct {
	ID          uuid.UUID
	ParentID    *uuid.UUID
	Taxonomy    string
	Slug        string
	Name        string
	Description string
}

// wpTaxonomy maps a Sill taxonomy to the WordPress one.
func (t wxrTerm) wpTaxonomy() string {
	if t.Taxonomy == "tag" {
		return "post_tag"
	}
	return t.Taxonomy
}

// orderTerms puts every parent before its children, since the WordPress
// importer looks a term's parent up by slug as it reads the file.
func orderTerms(terms []wxrTerm) []wxrTerm {
	present := map[uuid.UUID]bool{}
	for _, t := range terms {
		present[t.ID] = true
	}
	placed := map[uuid.UUID]bool{}
	out := make([]wxrTerm, 0, len(terms))
	for len(out) < len(terms) {
		before := len(out)
		for _, t := range terms {
			if placed[t.ID] || (t.ParentID != nil && present[*t.ParentID] && !placed[*t.ParentID]) {
				continue
			}
			placed[t.ID] = true
			out = append(out, t)
		}
		if len(out) == before {
			// A parent loop: place the rest as they come.
			for _, t := range terms {
				if !placed[t.ID] {
					placed[t.ID] = true
					out = append(out, t)
				}
			}
		}
	}
	return out
}

// wxrHeader opens a WordPress eXtended RSS 1.2 file, the format the WordPress
// importer reads, with the authors and terms the items use.
func wxrHeader(s wxrSite, authors []wxrAuthor, terms []wxrTerm) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0" xmlns:excerpt="http://wordpress.org/export/1.2/excerpt/" xmlns:content="http://purl.org/rss/1.0/modules/content/" xmlns:wfw="http://wellformedweb.org/CommentAPI/" xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:wp="http://wordpress.org/export/1.2/">
<channel>
<title>Sill export</title>
`)
	tag(&b, "link", s.url)
	b.WriteString("<description></description>\n<wp:wxr_version>1.2</wp:wxr_version>\n")
	tag(&b, "wp:base_site_url", s.url)
	tag(&b, "wp:base_blog_url", s.url)
	for i, a := range authors {
		b.WriteString("<wp:author>")
		tag(&b, "wp:author_id", strconv.Itoa(i+1))
		cdata(&b, "wp:author_login", a.ID.String())
		cdata(&b, "wp:author_email", "")
		cdata(&b, "wp:author_display_name", a.Name)
		cdata(&b, "wp:author_first_name", "")
		cdata(&b, "wp:author_last_name", "")
		b.WriteString("</wp:author>\n")
	}
	slugs := make(map[uuid.UUID]string, len(terms))
	for _, t := range terms {
		slugs[t.ID] = t.Slug
	}
	for i, t := range terms {
		parent := ""
		if t.ParentID != nil {
			parent = slugs[*t.ParentID]
		}
		b.WriteString("<wp:term>")
		tag(&b, "wp:term_id", strconv.Itoa(i+1))
		cdata(&b, "wp:term_taxonomy", t.wpTaxonomy())
		cdata(&b, "wp:term_slug", t.Slug)
		cdata(&b, "wp:term_parent", parent)
		cdata(&b, "wp:term_name", t.Name)
		cdata(&b, "wp:term_description", t.Description)
		b.WriteString("</wp:term>\n")
	}
	return b.String()
}

const wxrFooter = "</channel>\n</rss>\n"

// wxrEntry writes one entry as an item. WordPress has no languages, so the
// Sill id, language and translation group travel as post meta. thumbnailID
// is the post id of the cover's attachment, or 0.
func wxrEntry(s wxrSite, e content.Entry, postID int, terms []wxrTerm, thumbnailID int) string {
	date := e.CreatedAt
	if e.PublishedAt != nil {
		date = *e.PublishedAt
	} else if e.PublishAt != nil {
		date = *e.PublishAt
	}
	author := ""
	if e.AuthorID != nil {
		author = e.AuthorID.String()
	}
	var b strings.Builder
	b.WriteString("<item>\n")
	tag(&b, "title", e.Title)
	tag(&b, "pubDate", date.UTC().Format(time.RFC1123Z))
	cdata(&b, "dc:creator", author)
	b.WriteString(`<guid isPermaLink="false">` + html.EscapeString(s.url+"/?sill_id="+e.ID.String()) + "</guid>\n<description></description>\n")
	cdata(&b, "content:encoded", bodyHTML(e.Body, s.url))
	cdata(&b, "excerpt:encoded", e.Excerpt)
	postFields(&b, s, postID, date, e.UpdatedAt, e.Status == "draft", e.Slug, wxrStatus(e.Status), e.Type)
	for _, t := range terms {
		b.WriteString(`<category domain="` + t.wpTaxonomy() + `" nicename="` + html.EscapeString(t.Slug) + `">`)
		writeCDATA(&b, t.Name)
		b.WriteString("</category>\n")
	}
	meta(&b, "_sill_id", e.ID.String())
	meta(&b, "_sill_lang", e.Lang)
	meta(&b, "_sill_translation_group", e.TranslationGroup.String())
	if thumbnailID != 0 {
		meta(&b, "_thumbnail_id", strconv.Itoa(thumbnailID))
	}
	seoMeta(&b, e.SEO, s.url)
	b.WriteString("</item>\n")
	return b.String()
}

type seoFields struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	Robots      string `json:"robots"`
	Canonical   string `json:"canonical"`
	OGImage     string `json:"og_image"`
}

// seoMeta writes the entry's SEO fields under Yoast SEO's meta keys, which
// most WordPress SEO plugins can import, and the whole object as _sill_seo
// so a re-import into Sill loses nothing.
func seoMeta(b *strings.Builder, stored json.RawMessage, site string) {
	raw := content.CheckedSEO(stored)
	var s seoFields
	if err := json.Unmarshal(raw, &s); err != nil {
		return
	}
	for _, m := range []struct{ key, value string }{
		{"_yoast_wpseo_title", s.Title},
		{"_yoast_wpseo_metadesc", s.Description},
		{"_yoast_wpseo_canonical", absolute(s.Canonical, site)},
		{"_yoast_wpseo_opengraph-image", absolute(s.OGImage, site)},
	} {
		if m.value != "" {
			meta(b, m.key, m.value)
		}
	}
	robots := strings.ToLower(s.Robots)
	if strings.Contains(robots, "noindex") {
		meta(b, "_yoast_wpseo_meta-robots-noindex", "1")
	}
	if strings.Contains(robots, "nofollow") {
		meta(b, "_yoast_wpseo_meta-robots-nofollow", "1")
	}
	if s != (seoFields{}) {
		meta(b, "_sill_seo", string(raw))
	}
}

// absolute turns a site path into a URL on site; other values pass through.
func absolute(v, site string) string {
	if strings.HasPrefix(v, "/") && !strings.HasPrefix(v, "//") {
		return site + v
	}
	return v
}

// wxrAttachment writes a media item. _wp_attached_file is the file's path
// under media/ in the export zip, as it is under wp-content/uploads.
func wxrAttachment(s wxrSite, m media.Item, postID int) string {
	fileURL := s.url + m.URL
	var b strings.Builder
	b.WriteString("<item>\n")
	tag(&b, "title", m.Filename)
	tag(&b, "pubDate", m.CreatedAt.UTC().Format(time.RFC1123Z))
	cdata(&b, "dc:creator", "")
	b.WriteString(`<guid isPermaLink="false">` + html.EscapeString(fileURL) + "</guid>\n<description></description>\n")
	cdata(&b, "content:encoded", "")
	cdata(&b, "excerpt:encoded", m.Caption)
	postFields(&b, s, postID, m.CreatedAt, m.CreatedAt, false, "", "inherit", "attachment")
	tag(&b, "wp:attachment_url", fileURL)
	meta(&b, "_wp_attached_file", m.StorageKey)
	meta(&b, "_wp_attachment_image_alt", m.Alt)
	meta(&b, "_sill_id", m.ID.String())
	meta(&b, "_sill_sha256", m.SHA256)
	b.WriteString("</item>\n")
	return b.String()
}

// postFields writes post_date in the site's time zone and post_date_gmt in
// UTC, as WordPress stores them. A draft's GMT date is zero, as WordPress
// writes it, so the draft takes its date when it is published.
func postFields(b *strings.Builder, s wxrSite, postID int, date, modified time.Time, floating bool, slug, status, postType string) {
	const wpTime = "2006-01-02 15:04:05"
	gmt := date.UTC().Format(wpTime)
	if floating {
		gmt = "0000-00-00 00:00:00"
	}
	tag(b, "wp:post_id", strconv.Itoa(postID))
	tag(b, "wp:post_date", date.In(s.loc).Format(wpTime))
	tag(b, "wp:post_date_gmt", gmt)
	tag(b, "wp:post_modified", modified.In(s.loc).Format(wpTime))
	tag(b, "wp:post_modified_gmt", modified.UTC().Format(wpTime))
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

func cdata(b *strings.Builder, name, value string) {
	b.WriteString("<" + name + ">")
	writeCDATA(b, value)
	b.WriteString("</" + name + ">\n")
}

// writeCDATA keeps text readable in the file; a "]]>" in the text would end
// the section early, so it is split across two sections.
func writeCDATA(b *strings.Builder, value string) {
	b.WriteString("<![CDATA[" + strings.ReplaceAll(xmlChars(value), "]]>", "]]]]><![CDATA[>") + "]]>")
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

type ptMarkDef struct {
	Key  string `json:"_key"`
	Type string `json:"_type"`
	Href string `json:"href"`
}

type ptBlock struct {
	Type     string      `json:"_type"`
	Style    string      `json:"style"`
	ListItem string      `json:"listItem"`
	Children []ptSpan    `json:"children"`
	MarkDefs []ptMarkDef `json:"markDefs"`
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
	Src        string  `json:"src"`
	Alt        string  `json:"alt"`
	Caption    string  `json:"caption"`
	Width      float64 `json:"width"`
	Height     float64 `json:"height"`
	Decorative bool    `json:"decorative"`
}

// ptKeys are the keys ptBlock and the values inside it read.
var ptKeys = map[string]bool{
	"_type": true, "_key": true, "style": true, "listItem": true, "children": true, "marks": true,
	"markDefs": true, "images": true, "src": true, "alt": true, "caption": true, "width": true,
	"height": true, "decorative": true, "url": true, "title": true, "text": true, "href": true,
	"code": true, "headerRow": true, "rows": true, "cells": true,
}

// decodeBlocks decodes a body keeping only the exact keys in ptKeys.
// encoding/json alone also matches a key in any letter case, which the body
// rules do not check.
func decodeBlocks(raw json.RawMessage) ([]ptBlock, error) {
	// A number under a key that is dropped may be too large for a float64.
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var stored any
	if err := dec.Decode(&stored); err != nil {
		return nil, err
	}
	exact, err := json.Marshal(exactKeys(stored))
	if err != nil {
		return nil, err
	}
	var blocks []ptBlock
	err = json.Unmarshal(exact, &blocks)
	return blocks, err
}

// exactKeys deletes, at every depth of v, the object keys not in ptKeys.
func exactKeys(v any) any {
	switch v := v.(type) {
	case map[string]any:
		for key, value := range v {
			if ptKeys[key] {
				v[key] = exactKeys(value)
			} else {
				delete(v, key)
			}
		}
	case []any:
		for i := range v {
			v[i] = exactKeys(v[i])
		}
	}
	return v
}

var (
	ptDecorators = map[string]string{"strong": "strong", "em": "em", "code": "code", "underline": "u"}
	ptStyles     = map[string]string{"normal": "p", "h2": "h2", "h3": "h3", "h4": "h4", "blockquote": "blockquote"}
)

// bodyHTML renders a Portable Text body the way the public site's renderer
// does, plus the block types the site draws with its own components. Image
// sources become absolute so an importer can fetch them from site.
func bodyHTML(raw json.RawMessage, site string) string {
	blocks, err := decodeBlocks(raw)
	if err != nil {
		return ""
	}
	var b strings.Builder
	openList, linksLeft := "", content.MaxBodyBytes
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
				b.WriteString("<li>")
				spansHTML(&b, bl, &linksLeft)
				b.WriteString("</li>")
				continue
			}
			t, ok := ptStyles[bl.Style]
			if !ok {
				t = "p"
			}
			b.WriteString("<" + t + ">")
			spansHTML(&b, bl, &linksLeft)
			b.WriteString("</" + t + ">")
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
			b.WriteString("<pre><code>")
			if bl.Code != nil {
				b.WriteString(html.EscapeString(*bl.Code))
			} else {
				for _, s := range bl.Children {
					b.WriteString(html.EscapeString(s.Text))
				}
			}
			b.WriteString("</code></pre>")
		case "table":
			tableHTML(&b, bl)
		}
	}
	if openList != "" {
		b.WriteString("</" + openList + ">")
	}
	return b.String()
}

// spansHTML writes the text of bl. The first of two mark definitions with one
// key counts. linksLeft is the room for the addresses of links in the rest of
// the body: a text whose link does not fit is written without it, as
// content.DropLinksOver does.
func spansHTML(b *strings.Builder, bl ptBlock, linksLeft *int) {
	defs := make(map[string]ptMarkDef, len(bl.MarkDefs))
	for _, d := range bl.MarkDefs {
		if _, ok := defs[d.Key]; !ok {
			defs[d.Key] = d
		}
	}
	for _, s := range bl.Children {
		// The first mark is the innermost tag.
		var open, closed []string
		for _, mark := range s.Marks {
			if t, ok := ptDecorators[mark]; ok {
				open, closed = append(open, "<"+t+">"), append(closed, "</"+t+">")
			} else if d := defs[mark]; d.Type == "link" && len(d.Href) <= *linksLeft {
				*linksLeft -= len(d.Href)
				open, closed = append(open, `<a href="`+html.EscapeString(safeHref(d.Href))+`">`), append(closed, "</a>")
			}
		}
		for _, t := range slices.Backward(open) {
			b.WriteString(t)
		}
		b.WriteString(strings.ReplaceAll(html.EscapeString(s.Text), "\n", "<br>"))
		for _, t := range closed {
			b.WriteString(t)
		}
	}
}

func figureHTML(b *strings.Builder, images []ptImage, caption, site string) {
	itemCaptions := false
	for _, img := range images {
		if img.Caption != "" {
			itemCaptions = true
			break
		}
	}
	b.WriteString("<figure>")
	if itemCaptions && (len(images) > 1 || images[0].Caption != caption) {
		for _, img := range images {
			b.WriteString("<figure>")
			imageHTML(b, img, site)
			if img.Caption != "" {
				b.WriteString("<figcaption>" + html.EscapeString(img.Caption) + "</figcaption>")
			}
			b.WriteString("</figure>")
		}
	} else {
		for _, img := range images {
			imageHTML(b, img, site)
		}
	}
	if caption != "" {
		b.WriteString("<figcaption>" + html.EscapeString(caption) + "</figcaption>")
	}
	b.WriteString("</figure>")
}

func imageHTML(b *strings.Builder, img ptImage, site string) {
	// A body stored before the body rules may hold any address.
	if !content.ValidImageSrc(img.Src) {
		return
	}
	b.WriteString(`<img src="` + html.EscapeString(site+img.Src) + `" alt="` + html.EscapeString(img.Alt) +
		`" width="` + strconv.FormatFloat(img.Width, 'f', -1, 64) + `" height="` + strconv.FormatFloat(img.Height, 'f', -1, 64) + `">`)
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
