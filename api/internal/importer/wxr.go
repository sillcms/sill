package importer

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// SourceInfo is the channel metadata the upload validation reads. Ref is
// computed by the store because it falls back to the file hash, which is not
// finished while validation still reads the stream.
type SourceInfo struct {
	SiteURL     string
	ChannelLink string
	Title       string
	WXRVersion  string
}

func invalidWXR() ValidationError {
	return ValidationError{Msg: "file is not a valid WordPress export (WXR)", Field: "file"}
}

func tooComplexWXR() ValidationError {
	return ValidationError{Msg: "file is too large or complex to scan", Field: "file"}
}

// capReader fails the read once more than n bytes were consumed. Validation
// reads the upload exactly once, so the cap is what stops an unbounded stream.
type capReader struct {
	r io.Reader
	n int64
}

func (c *capReader) Read(p []byte) (int, error) {
	if c.n <= 0 {
		return 0, ErrTooLarge
	}
	if int64(len(p)) > c.n {
		p = p[:c.n]
	}
	n, err := c.r.Read(p)
	c.n -= int64(n)
	return n, err
}

// ValidateWXR parses the whole stream and reports whether it is a WordPress
// export: an rss document with one channel and a wxr_version. The full parse
// is what lets the upload endpoint reject a malformed file instead of
// accepting a run that can only fail inside the worker. Memory stays bounded
// because only the few channel metadata values are kept.
func ValidateWXR(r io.Reader, maxBytes int64) (SourceInfo, error) {
	var info SourceInfo
	if maxBytes <= 0 {
		maxBytes = MaxWXRBytes
	}
	dec := xml.NewDecoder(&capReader{r: r, n: maxBytes})
	depth := 0
	elements := 0
	items := 0
	var seenRoot, seenChannel bool
	var version string
	var capture string
	var buf strings.Builder
	for {
		tok, err := dec.Token()
		if errors.Is(err, ErrTooLarge) {
			return info, ErrTooLarge
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return info, invalidWXR()
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			elements++
			if depth > maxWXRDepth || elements > maxWXRElements {
				return info, tooComplexWXR()
			}
			switch depth {
			case 1:
				if t.Name.Local != "rss" || seenRoot {
					return info, invalidWXR()
				}
				seenRoot = true
			case 2:
				if t.Name.Local != "channel" || seenChannel {
					return info, invalidWXR()
				}
				seenChannel = true
			case 3:
				if t.Name.Local == "item" {
					items++
					if items > maxWXRItems {
						return info, tooComplexWXR()
					}
				}
				capture = ""
				switch t.Name.Local {
				case "title", "link", "base_site_url", "wxr_version":
					capture = t.Name.Local
					buf.Reset()
				}
			}
		case xml.CharData:
			if capture != "" && depth == 3 {
				buf.Write(t)
			}
		case xml.EndElement:
			if depth == 3 && capture != "" {
				value := strings.TrimSpace(buf.String())
				switch capture {
				case "wxr_version":
					version = value
				case "base_site_url":
					if info.SiteURL == "" {
						info.SiteURL = value
					}
				case "link":
					if info.ChannelLink == "" {
						info.ChannelLink = value
					}
				case "title":
					if info.Title == "" {
						info.Title = value
					}
				}
				capture = ""
			}
			depth--
		}
	}
	if !seenRoot || !seenChannel || version == "" {
		return info, invalidWXR()
	}
	info.WXRVersion = version
	return info, nil
}

// sourceRefFor is the stable key every object identity from one export file
// is stored under. The export's own site URL is canonical because the same
// site exported again must map onto the same objects; a file without a usable
// URL falls back to its content hash.
func sourceRefFor(info SourceInfo, sha256hex string) string {
	for _, raw := range []string{info.SiteURL, info.ChannelLink} {
		u, err := url.Parse(strings.TrimSpace(raw))
		if err != nil || u.Host == "" || u.User != nil ||
			(u.Scheme != "http" && u.Scheme != "https") {
			continue
		}
		u.Scheme = strings.ToLower(u.Scheme)
		u.Host = strings.ToLower(u.Host)
		u.RawQuery = ""
		u.Fragment = ""
		u.Path = strings.TrimRight(u.Path, "/")
		return u.String()
	}
	return "wxr-sha256:" + sha256hex
}

func isWP(ns string) bool { return strings.HasPrefix(ns, "http://wordpress.org/export/") }

// scanState is the checkpointed scan position. It is stored as JSON in the
// checkpoint row, so every field must round-trip through encoding/json.
type scanState struct {
	Elements             int               `json:"elements"`
	Items                int               `json:"items"`
	Posts                int               `json:"posts"`
	Pages                int               `json:"pages"`
	Media                int               `json:"media"`
	Comments             int               `json:"comments"`
	Authors              map[string]bool   `json:"authors"`
	Categories           map[string]bool   `json:"categories"`
	Tags                 map[string]bool   `json:"tags"`
	Menus                map[string]bool   `json:"menus"`
	UnsupportedPostTypes map[string]int    `json:"unsupported_post_types"`
	UnsupportedContent   int               `json:"unsupported_content"`
	Unsupported          []UnsupportedItem `json:"unsupported"`
	PageBuilders         map[string]int    `json:"page_builders"`
	PermalinksKept       int               `json:"permalinks_kept"`
	PermalinksRedirect   int               `json:"permalinks_redirect"`
}

func (s *scanState) authors() map[string]bool {
	if s.Authors == nil {
		s.Authors = map[string]bool{}
	}
	return s.Authors
}

func (s *scanState) categories() map[string]bool {
	if s.Categories == nil {
		s.Categories = map[string]bool{}
	}
	return s.Categories
}

func (s *scanState) tags() map[string]bool {
	if s.Tags == nil {
		s.Tags = map[string]bool{}
	}
	return s.Tags
}

func (s *scanState) menus() map[string]bool {
	if s.Menus == nil {
		s.Menus = map[string]bool{}
	}
	return s.Menus
}

func (s *scanState) unsupportedPostTypes() map[string]int {
	if s.UnsupportedPostTypes == nil {
		s.UnsupportedPostTypes = map[string]int{}
	}
	return s.UnsupportedPostTypes
}

func (s *scanState) pageBuilders() map[string]int {
	if s.PageBuilders == nil {
		s.PageBuilders = map[string]int{}
	}
	return s.PageBuilders
}

// maxUnsupportedListed caps the per-object unsupported entries kept in the
// checkpoint JSON; UnsupportedContent still counts every one.
const maxUnsupportedListed = 100

func (s *scanState) report() Report {
	report := Report{
		Posts:                s.Posts,
		Pages:                s.Pages,
		Categories:           len(s.Categories),
		Tags:                 len(s.Tags),
		Authors:              len(s.Authors),
		Media:                s.Media,
		Menus:                len(s.Menus),
		Comments:             s.Comments,
		UnsupportedPostTypes: maps.Clone(s.UnsupportedPostTypes),
		UnsupportedContent:   s.UnsupportedContent,
		Unsupported:          slices.Clone(s.Unsupported),
		PageBuilders:         slices.Sorted(maps.Keys(s.PageBuilders)),
		Permalinks: PermalinkReport{
			Kept:         s.PermalinksKept,
			NeedRedirect: s.PermalinksRedirect,
		},
	}
	// Empty scan results still answer objects and arrays, never null.
	if report.UnsupportedPostTypes == nil {
		report.UnsupportedPostTypes = map[string]int{}
	}
	if report.Unsupported == nil {
		report.Unsupported = []UnsupportedItem{}
	}
	if report.PageBuilders == nil {
		report.PageBuilders = []string{}
	}
	return report
}

// wxrParser wraps the XML decoder with depth and element guards and tracks
// the byte offset checkpoints are written from. base is the file offset the
// decoder's stream starts at, synthetic the length of the wrapper element
// prepended on a resume so inner elements keep their well-formed context.
type wxrParser struct {
	dec       *xml.Decoder
	base      int64
	synthetic int64
	depth     int
	elements  int64
	fullText  bool
}

func (p *wxrParser) token() (xml.Token, error) {
	tok, err := p.dec.Token()
	if err != nil {
		return tok, err
	}
	switch tok.(type) {
	case xml.StartElement:
		p.depth++
		p.elements++
		if p.depth > maxWXRDepth || p.elements > maxWXRElements {
			return nil, errScanTooComplex
		}
	case xml.EndElement:
		p.depth--
	}
	return tok, nil
}

var errScanTooComplex = errors.New("wxr exceeds scan limits")

// offset is the file position of the end of the token most recently returned:
// a safe resume point because everything before it is fully parsed.
func (p *wxrParser) offset() int64 {
	return p.base + p.dec.InputOffset() - p.synthetic
}

// syntheticChannelOpen re-opens the channel element for a resumed scan, so
// the decoder sees well-formed XML although the stream starts mid-document.
const syntheticChannelOpen = "<channel>"

// scanWXR scans the channel children of one validated WXR stream, updating
// state and calling progress after each child with the objects the child
// carries and the file offset a resume can restart from. When resumeOffset is
// non-zero the stream is positioned there inside a synthetic channel wrapper;
// the state must be the checkpointed one. progress errors stop the scan, which
// is how the worker's checkpoint writer propagates database failures.
func scanWXR(ctx context.Context, r io.Reader, resumeOffset int64, state *scanState,
	progress func(objects []ObjectIdentity, offset int64) error) error {
	input := r
	var synthetic int64
	if resumeOffset > 0 {
		if seeker, ok := r.(io.Seeker); ok {
			if _, err := seeker.Seek(resumeOffset, io.SeekStart); err != nil {
				return fmt.Errorf("resume scan: %w", err)
			}
		} else if _, err := io.CopyN(io.Discard, r, resumeOffset); err != nil {
			return fmt.Errorf("resume scan: %w", err)
		}
		input = io.MultiReader(strings.NewReader(syntheticChannelOpen), r)
		synthetic = int64(len(syntheticChannelOpen))
	}
	p := &wxrParser{dec: xml.NewDecoder(input), base: resumeOffset, synthetic: synthetic}
	if resumeOffset == 0 {
		if err := p.enterChannel(); err != nil {
			return err
		}
	} else if _, err := p.token(); err != nil {
		// The first token is the synthetic <channel> start; consuming it is
		// what places the decoder inside the channel like a fresh scan.
		return fmt.Errorf("resume scan: %w", err)
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		tok, err := p.token()
		if err != nil {
			return fmt.Errorf("scan wxr: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			objects, err := p.readChild(state, t)
			if err != nil {
				return err
			}
			state.Elements++
			if progress != nil {
				if err := progress(objects, p.offset()); err != nil {
					return err
				}
			}
		case xml.EndElement:
			if t.Name.Local == "channel" {
				return nil
			}
		}
	}
}

func (p *wxrParser) enterChannel() error {
	for {
		tok, err := p.token()
		if err != nil {
			return fmt.Errorf("scan wxr prolog: %w", err)
		}
		if se, ok := tok.(xml.StartElement); ok && se.Name.Local == "channel" {
			return nil
		}
	}
}

func (p *wxrParser) readChild(state *scanState, se xml.StartElement) ([]ObjectIdentity, error) {
	switch {
	case se.Name.Local == "item":
		item, err := p.readWXRItem()
		if err != nil {
			return nil, err
		}
		return state.processItem(item), nil
	case se.Name.Local == "author" && isWP(se.Name.Space):
		flat, err := p.readFlat()
		if err != nil {
			return nil, err
		}
		return state.processAuthor(flat), nil
	case se.Name.Local == "category" && isWP(se.Name.Space):
		flat, err := p.readFlat()
		if err != nil {
			return nil, err
		}
		return state.processTermDef(flat, "category", "category_nicename"), nil
	case se.Name.Local == "tag" && isWP(se.Name.Space):
		flat, err := p.readFlat()
		if err != nil {
			return nil, err
		}
		return state.processTermDef(flat, "post_tag", "tag_slug"), nil
	case se.Name.Local == "term" && isWP(se.Name.Space):
		flat, err := p.readFlat()
		if err != nil {
			return nil, err
		}
		return state.processWXRTerm(flat), nil
	default:
		// Channel metadata (title, link, base URLs, wxr_version) was already
		// read by the validation pass; the scan only needs to consume it.
		return nil, p.skipElement()
	}
}

// readFlat consumes a started container element whose children are simple
// text elements, returning first child values by local name. WXR authors,
// terms, postmeta and comments all have that shape.
func (p *wxrParser) readFlat() (map[string]string, error) {
	out := map[string]string{}
	for {
		tok, err := p.token()
		if err != nil {
			return out, err
		}
		switch t := tok.(type) {
		case xml.EndElement:
			return out, nil
		case xml.StartElement:
			text, err := p.readText()
			if err != nil {
				return out, err
			}
			if _, dup := out[t.Name.Local]; !dup {
				out[t.Name.Local] = strings.TrimSpace(text)
			}
		}
	}
}

// readText consumes the rest of a started element and returns its top-level
// character data, capped so one huge post body cannot dominate scan memory.
// The importing parser sets fullText because the upload's byte cap already
// bounds the file and truncation would lose content. Nested markup is consumed
// but not captured: content:encoded carries HTML as character data, and
// anything genuinely nested is not needed for counting.
func (p *wxrParser) readText() (string, error) {
	var b strings.Builder
	depth := 1
	for depth > 0 {
		tok, err := p.token()
		if err != nil {
			return b.String(), err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
		case xml.EndElement:
			depth--
		case xml.CharData:
			if depth == 1 && (p.fullText || b.Len() < maxFieldBytes) {
				if p.fullText {
					b.Write(t)
				} else {
					remain := maxFieldBytes - b.Len()
					if len(t) > remain {
						b.Write(t[:remain])
					} else {
						b.Write(t)
					}
				}
			}
		}
	}
	return b.String(), nil
}

func (p *wxrParser) skipElement() error {
	depth := 1
	for depth > 0 {
		tok, err := p.token()
		if err != nil {
			return err
		}
		switch tok.(type) {
		case xml.StartElement:
			depth++
		case xml.EndElement:
			depth--
		}
	}
	return nil
}

type wxrTermRef struct {
	Domain   string
	Nicename string
	Name     string
}

type wxrItem struct {
	fields   map[string]string
	content  string
	excerpt  string
	meta     map[string]string
	terms    []wxrTermRef
	comments []map[string]string
}

// readWXRItem consumes one started item element. Children are keyed by local
// name because their namespaces are fixed by the WXR format; content:encoded
// is the one collision-prone name and is matched by its namespace instead.
func (p *wxrParser) readWXRItem() (wxrItem, error) {
	item := wxrItem{fields: map[string]string{}, meta: map[string]string{}}
	for {
		tok, err := p.token()
		if err != nil {
			return item, err
		}
		switch t := tok.(type) {
		case xml.EndElement:
			return item, nil
		case xml.StartElement:
			switch {
			case t.Name.Local == "postmeta" && isWP(t.Name.Space):
				flat, err := p.readFlat()
				if err != nil {
					return item, err
				}
				if key := flat["meta_key"]; key != "" {
					if _, dup := item.meta[key]; !dup {
						item.meta[key] = flat["meta_value"]
					}
				}
			case t.Name.Local == "comment" && isWP(t.Name.Space):
				flat, err := p.readFlat()
				if err != nil {
					return item, err
				}
				item.comments = append(item.comments, flat)
			case t.Name.Local == "category":
				text, err := p.readText()
				if err != nil {
					return item, err
				}
				ref := wxrTermRef{Name: strings.TrimSpace(text)}
				for _, a := range t.Attr {
					switch a.Name.Local {
					case "domain":
						ref.Domain = a.Value
					case "nicename":
						ref.Nicename = a.Value
					}
				}
				item.terms = append(item.terms, ref)
			case t.Name.Local == "encoded" && strings.Contains(t.Name.Space, "content"):
				text, err := p.readText()
				if err != nil {
					return item, err
				}
				item.content = text
			case t.Name.Local == "encoded" && strings.Contains(t.Name.Space, "excerpt"):
				text, err := p.readText()
				if err != nil {
					return item, err
				}
				item.excerpt = text
			default:
				text, err := p.readText()
				if err != nil {
					return item, err
				}
				if _, dup := item.fields[t.Name.Local]; !dup {
					item.fields[t.Name.Local] = strings.TrimSpace(text)
				}
			}
		}
	}
}

func (s *scanState) processAuthor(flat map[string]string) []ObjectIdentity {
	login := flat["author_login"]
	id := flat["author_id"]
	key := login
	if key == "" {
		key = id
	}
	if key != "" {
		s.authors()[key] = true
	}
	sourceID := id
	if sourceID == "" {
		sourceID = login
	}
	if sourceID == "" {
		return nil
	}
	return []ObjectIdentity{{Kind: "author", SourceID: sourceID}}
}

func termIdentity(taxonomy, id, slug string) []ObjectIdentity {
	sourceID := id
	if sourceID == "" {
		sourceID = slug
	}
	if sourceID == "" {
		return nil
	}
	return []ObjectIdentity{{Kind: "term", SourceID: taxonomy + ":" + sourceID}}
}

func (s *scanState) processTermDef(flat map[string]string, taxonomy, slugField string) []ObjectIdentity {
	slug := flat[slugField]
	switch taxonomy {
	case "category":
		if slug != "" {
			s.categories()[slug] = true
		}
	case "post_tag":
		if slug != "" {
			s.tags()[slug] = true
		}
	}
	return termIdentity(taxonomy, flat["term_id"], slug)
}

func (s *scanState) processWXRTerm(flat map[string]string) []ObjectIdentity {
	taxonomy := flat["term_taxonomy"]
	slug := flat["term_slug"]
	id := flat["term_id"]
	switch taxonomy {
	case "category":
		if slug != "" {
			s.categories()[slug] = true
		}
	case "post_tag":
		if slug != "" {
			s.tags()[slug] = true
		}
	case "nav_menu":
		if slug != "" {
			s.menus()[slug] = true
		}
		sourceID := id
		if sourceID == "" {
			sourceID = slug
		}
		if sourceID == "" {
			return nil
		}
		return []ObjectIdentity{{Kind: "menu", SourceID: sourceID}}
	case "":
		return nil
	}
	return termIdentity(taxonomy, id, slug)
}

// skippedPostTypes are WordPress-internal post types that are neither content
// nor a custom type a site owner created: counting them as custom post types
// would overstate what needs migration support.
var skippedPostTypes = map[string]bool{
	"revision":            true,
	"customize_changeset": true,
	"oembed_cache":        true,
	"user_request":        true,
	"wp_global_styles":    true,
	"wp_template":         true,
	"wp_template_part":    true,
	"wp_navigation":       true,
	"wp_font_family":      true,
	"wp_font_face":        true,
	"custom_css":          true,
}

func (s *scanState) processItem(item wxrItem) []ObjectIdentity {
	s.Items++
	typ := item.fields["post_type"]
	status := item.fields["status"]
	if creator := item.fields["creator"]; creator != "" {
		s.authors()[creator] = true
	}
	var navSlug string
	for _, ref := range item.terms {
		switch ref.Domain {
		case "category":
			if ref.Nicename != "" {
				s.categories()[ref.Nicename] = true
			}
		case "post_tag":
			if ref.Nicename != "" {
				s.tags()[ref.Nicename] = true
			}
		case "nav_menu":
			if navSlug == "" {
				navSlug = ref.Nicename
			}
		}
	}
	if typ == "revision" || status == "auto-draft" || status == "trash" {
		return nil
	}
	postID := item.fields["post_id"]
	var kind string
	switch typ {
	case "post":
		s.Posts++
		kind = "post"
	case "page":
		s.Pages++
		kind = "page"
	case "attachment":
		if item.fields["attachment_url"] != "" {
			s.Media++
		}
		kind = "media"
	case "nav_menu_item":
		kind = "menu_item"
		if navSlug != "" {
			s.menus()[navSlug] = true
		}
	case "":
		return nil
	default:
		if skippedPostTypes[typ] {
			return nil
		}
		s.unsupportedPostTypes()[typ]++
		kind = "custom_post"
	}
	if kind == "post" || kind == "page" || kind == "custom_post" {
		s.Comments += len(item.comments)
		if builders := detectBuilders(item.meta, item.content); len(builders) > 0 {
			s.UnsupportedContent++
			for _, b := range builders {
				s.pageBuilders()[b]++
			}
			if len(s.Unsupported) < maxUnsupportedListed {
				s.Unsupported = append(s.Unsupported, UnsupportedItem{
					PostID:   postID,
					Type:     typ,
					Title:    item.fields["title"],
					Builders: builders,
					Reason:   "unsupported page-builder markup; the scan does not convert it",
				})
			}
		}
	}
	if (typ == "post" || typ == "page") && status == "publish" {
		if permalinkKept(item.fields["link"], typ, item.fields["post_name"]) {
			s.PermalinksKept++
		} else {
			s.PermalinksRedirect++
		}
	}
	var objects []ObjectIdentity
	if postID != "" {
		objects = append(objects, ObjectIdentity{
			Kind:     kind,
			SourceID: postID,
			Hash:     item.fields["post_modified_gmt"],
		})
	}
	if kind == "post" || kind == "page" || kind == "custom_post" {
		for _, c := range item.comments {
			if cid := c["comment_id"]; cid != "" {
				objects = append(objects, ObjectIdentity{Kind: "comment", SourceID: cid})
			}
		}
	}
	return objects
}

var sillSlug = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

// permalinkKept reports whether a published object's WordPress permalink path
// is exactly the path Sill will serve it at: posts under /blog/<slug>/ and
// pages at /<slug>/ in the default language, with the home page at the root.
// Anything else — date-based permalinks, plain ?p= links, slugs Sill cannot
// use unchanged — needs a redirect.
func permalinkKept(sourceLink, postType, slug string) bool {
	if !sillSlug.MatchString(slug) {
		return false
	}
	u, err := url.Parse(sourceLink)
	if err != nil || u.Path == "" {
		return false
	}
	var target string
	switch {
	case postType == "post":
		target = "/blog/" + slug + "/"
	case postType == "page" && slug == "home":
		target = "/"
	default:
		target = "/" + slug + "/"
	}
	return u.Path == target
}

// detectBuilders reports the page builders an object's metadata or body
// proves. Elementor keeps its layout in postmeta keys, Divi in postmeta keys
// and et_pb shortcodes, WPBakery in vc_ shortcodes and its postmeta flag. The
// output order is fixed so reports are deterministic.
func detectBuilders(meta map[string]string, content string) []string {
	var elementor, divi, wpbakery bool
	for k := range meta {
		switch {
		case strings.HasPrefix(k, "_elementor_"):
			elementor = true
		case strings.HasPrefix(k, "_et_pb_"):
			divi = true
		case strings.HasPrefix(k, "_wpb_vc_"):
			wpbakery = true
		}
	}
	if strings.Contains(content, "[et_pb_") {
		divi = true
	}
	if strings.Contains(content, "[vc_row") || strings.Contains(content, "[vc_column") ||
		strings.Contains(content, "[vc_section") {
		wpbakery = true
	}
	var out []string
	if elementor {
		out = append(out, "Elementor")
	}
	if divi {
		out = append(out, "Divi")
	}
	if wpbakery {
		out = append(out, "WPBakery")
	}
	return out
}
