package importer

import (
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"gocms/api/internal/redirects"
)

// Bounds on a category's parent chain. WordPress itself puts no limit on
// nesting, so an export could otherwise make the scan walk and copy chains
// of any depth for every category.
const (
	maxCategoryAncestry   = 64
	maxPermalinkSourceLen = 2048
)

const (
	permalinkKeptOutcome        = "kept"
	permalinkRedirectOutcome    = "redirect"
	permalinkUnavailableOutcome = "unavailable"
)

// PermalinkMapping is one public WordPress address and the Sill path the
// import sends it to. ObjectKind and ObjectSourceID name the wordpress_import_map
// row the mapping is recorded on; the exported kind and source_id are the
// WordPress-facing names a scan report shows.
type PermalinkMapping struct {
	Kind            string `json:"kind"`
	SourceID        string `json:"source_id"`
	SourcePath      string `json:"source_path"`
	DestinationPath string `json:"destination_path"`
	Outcome         string `json:"outcome"`
	Reason          string `json:"reason,omitempty"`
	Structure       string `json:"structure,omitempty"`

	ObjectKind     string `json:"-"`
	ObjectSourceID string `json:"-"`
}

type permalinkEntry struct {
	id                string
	typ               string
	slug              string
	link              string
	status            string
	date              *time.Time
	passwordProtected bool
}

type permalinkAttachment struct {
	id       string
	slug     string
	link     string
	parentID string
}

type permalinkTerm struct {
	kind           string
	sourceID       string
	nicename       string
	parentNicename string
	defined        bool
}

type permalinkAuthor struct {
	key      string
	sourceID string
	login    string
}

type permalinkScanData struct {
	authors     map[string]*permalinkAuthor
	authorOrder []string
	terms       map[string]*permalinkTerm
	termOrder   []string
	entries     map[string]permalinkEntry
	items       []permalinkEntry
	attachments []permalinkAttachment
}

func newPermalinkScanData() *permalinkScanData {
	return &permalinkScanData{
		authors: map[string]*permalinkAuthor{},
		terms:   map[string]*permalinkTerm{},
		entries: map[string]permalinkEntry{},
	}
}

// scanPermalinkMappings reads the export a second time after the resumable
// scan reaches its end. Category parents and attachment parents can appear in
// either order in the file, so the exact source paths cannot all be decided
// during the checkpointed stream without buffering the whole document there.
func scanPermalinkMappings(ctx context.Context, r io.Reader, sourceRef string) ([]PermalinkMapping, error) {
	p := &wxrParser{dec: xml.NewDecoder(r)}
	if err := p.enterChannel(); err != nil {
		return nil, err
	}
	data := newPermalinkScanData()
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		tok, err := p.token()
		if err != nil {
			return nil, fmt.Errorf("scan permalink mappings: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch {
			case t.Name.Local == "item":
				item, err := p.readWXRItem()
				if err != nil {
					return nil, err
				}
				data.addItem(item)
			case t.Name.Local == "author" && isWP(t.Name.Space):
				flat, err := p.readFlat()
				if err != nil {
					return nil, err
				}
				data.addAuthor(flat["author_id"], flat["author_login"])
			case t.Name.Local == "category" && isWP(t.Name.Space):
				flat, err := p.readFlat()
				if err != nil {
					return nil, err
				}
				data.addTermDefinition(wxrTermDefinition{legacy: "category", flat: flat})
			case t.Name.Local == "tag" && isWP(t.Name.Space):
				flat, err := p.readFlat()
				if err != nil {
					return nil, err
				}
				data.addTermDefinition(wxrTermDefinition{legacy: "tag", flat: flat})
			case t.Name.Local == "term" && isWP(t.Name.Space):
				flat, err := p.readFlat()
				if err != nil {
					return nil, err
				}
				data.addTermDefinition(wxrTermDefinition{flat: flat})
			default:
				if err := p.skipElement(); err != nil {
					return nil, err
				}
			}
		case xml.EndElement:
			if t.Name.Local == "channel" {
				return data.mappings(ctx, sourceRef)
			}
		}
	}
}

func (d *permalinkScanData) addAuthor(id, login string) {
	key := login
	if key == "" {
		key = id
	}
	if key == "" {
		return
	}
	if existing, ok := d.authors[key]; ok {
		if existing.sourceID == existing.login && id != "" {
			existing.sourceID = id
		}
		return
	}
	sourceID := id
	if sourceID == "" {
		sourceID = login
	}
	d.authors[key] = &permalinkAuthor{key: key, sourceID: sourceID, login: login}
	d.authorOrder = append(d.authorOrder, key)
}

func (d *permalinkScanData) addTermDefinition(def wxrTermDefinition) {
	switch def.legacy {
	case "category":
		d.addTerm(permalinkTerm{kind: "category", sourceID: def.flat["term_id"], nicename: def.flat["category_nicename"], parentNicename: def.flat["category_parent"], defined: true})
	case "tag":
		d.addTerm(permalinkTerm{kind: "tag", sourceID: def.flat["term_id"], nicename: def.flat["tag_slug"], defined: true})
	default:
		kind := def.flat["term_taxonomy"]
		if kind == "post_tag" {
			kind = "tag"
		}
		if kind == "category" || kind == "tag" {
			d.addTerm(permalinkTerm{kind: kind, sourceID: def.flat["term_id"], nicename: def.flat["term_slug"], parentNicename: def.flat["term_parent"], defined: true})
		}
	}
}

func (d *permalinkScanData) addTerm(t permalinkTerm) {
	if t.nicename == "" {
		return
	}
	if t.sourceID == "" {
		t.sourceID = t.nicename
	}
	key := termRefKey(t.kind, t.nicename)
	if existing, ok := d.terms[key]; ok {
		if !existing.defined && t.defined {
			existing.sourceID = t.sourceID
			existing.parentNicename = t.parentNicename
			existing.defined = true
		}
		return
	}
	term := t
	d.terms[key] = &term
	d.termOrder = append(d.termOrder, key)
}

func (d *permalinkScanData) addItem(item wxrItem) {
	if creator := item.fields["creator"]; creator != "" {
		d.addAuthor("", creator)
	}
	typ := item.fields["post_type"]
	id := item.fields["post_id"]
	switch {
	case (typ == "post" || typ == "page") && item.fields["status"] == "publish" && id != "":
		date := parseWXRDate(item.fields["post_date_gmt"])
		if date == nil {
			date = parseWXRDate(item.fields["post_date"])
		}
		entry := permalinkEntry{
			id:                id,
			typ:               typ,
			slug:              item.fields["post_name"],
			link:              item.fields["link"],
			status:            item.fields["status"],
			date:              date,
			passwordProtected: item.fields["post_password"] != "",
		}
		d.entries[id] = entry
		d.items = append(d.items, entry)
	case typ == "attachment" && importableWXRMedia(&item):
		d.attachments = append(d.attachments, permalinkAttachment{
			id:       id,
			slug:     item.fields["post_name"],
			link:     item.fields["link"],
			parentID: item.fields["post_parent"],
		})
	}
	for _, ref := range item.terms {
		kind := termRefKind(ref)
		if kind == "" {
			continue
		}
		nicename := ref.Nicename
		if nicename == "" {
			nicename = importSlug(ref.Name, "term")
		}
		d.addTerm(permalinkTerm{kind: kind, sourceID: nicename, nicename: nicename})
	}
}

func (d *permalinkScanData) mappings(ctx context.Context, sourceRef string) ([]PermalinkMapping, error) {
	siteHost := ""
	if u, err := url.Parse(sourceRef); err == nil {
		siteHost = strings.ToLower(u.Hostname())
	}
	out := []PermalinkMapping{}
	for _, key := range d.authorOrder {
		a := d.authors[key]
		slug := importSlug(a.login, "author-"+a.sourceID)
		sourcePath := "/author/" + slug + "/"
		destination := "/blog/"
		outcome, reason := permalinkScanOutcome(sourcePath, destination, "")
		out = append(out, PermalinkMapping{
			Kind:            "author",
			SourceID:        a.sourceID,
			SourcePath:      sourcePath,
			DestinationPath: destination,
			Outcome:         outcome,
			Reason:          reason,
			ObjectKind:      "author",
			ObjectSourceID:  a.sourceID,
		})
	}
	for i, key := range d.termOrder {
		if i%256 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		t := d.terms[key]
		sourcePath, reason := wordpressTermSourcePath(*t, d.terms)
		destination := wordpressTermDestinationPath(t.kind, t.sourceID, t.nicename)
		outcome, reason := permalinkScanOutcome(sourcePath, destination, reason)
		out = append(out, PermalinkMapping{
			Kind:            t.kind,
			SourceID:        t.sourceID,
			SourcePath:      sourcePath,
			DestinationPath: destination,
			Outcome:         outcome,
			Reason:          reason,
			ObjectKind:      "term",
			ObjectSourceID:  wordpressTermSourceID(t.kind, t.sourceID),
		})
	}
	for _, entry := range d.items {
		out = append(out, wordpressEntryMapping(entry, siteHost))
	}
	for _, attachment := range d.attachments {
		out = append(out, d.wordpressAttachmentMapping(attachment, siteHost))
	}
	return out, nil
}

func wordpressEntryMapping(entry permalinkEntry, siteHost string) PermalinkMapping {
	sourcePath, reason := wordpressSourcePath(entry.link, siteHost)
	destination := wordpressEntryDestinationPath(entry.typ, entry.id, entry.slug)
	if entry.passwordProtected {
		if reason != "" {
			reason += "; "
		}
		reason += "the entry imports as a draft because Sill has no password-protected public entries"
	}
	outcome, outcomeReason := permalinkScanOutcome(sourcePath, destination, reason)
	mapping := PermalinkMapping{
		Kind:            entry.typ,
		SourceID:        entry.id,
		SourcePath:      sourcePath,
		DestinationPath: destination,
		Outcome:         outcome,
		Reason:          outcomeReason,
		ObjectKind:      entry.typ,
		ObjectSourceID:  entry.id,
	}
	if entry.typ == "post" && entry.date != nil {
		mapping.Structure = InferPermalink(entry.link, entry.slug, entry.id, *entry.date)
	}
	return mapping
}

func (d *permalinkScanData) wordpressAttachmentMapping(attachment permalinkAttachment, siteHost string) PermalinkMapping {
	sourcePath, reason := wordpressSourcePath(attachment.link, siteHost)
	destination := "/blog/"
	if parent, ok := d.entries[attachment.parentID]; ok {
		destination = wordpressEntryDestinationPath(parent.typ, parent.id, parent.slug)
	}
	outcome, outcomeReason := permalinkScanOutcome(sourcePath, destination, reason)
	return PermalinkMapping{
		Kind:            "attachment",
		SourceID:        attachment.id,
		SourcePath:      sourcePath,
		DestinationPath: destination,
		Outcome:         outcome,
		Reason:          outcomeReason,
		ObjectKind:      "media",
		ObjectSourceID:  attachment.id,
	}
}

func wordpressEntryDestinationPath(postType, postID, slug string) string {
	normalized := importSlug(slug, postType+"-"+postID)
	if postType == "post" {
		return "/blog/" + normalized + "/"
	}
	if normalized == "home" {
		return "/"
	}
	return "/" + normalized + "/"
}

func wordpressTermDestinationPath(kind, sourceID, nicename string) string {
	return "/" + kind + "/" + importSlug(nicename, "term-"+sourceID) + "/"
}

// wordpressTermSourcePath returns a term's WordPress archive path. A category's
// path holds its whole parent chain; a chain that loops, or is deeper or longer
// than the bounds above, gets a reason instead of a path.
func wordpressTermSourcePath(t permalinkTerm, terms map[string]*permalinkTerm) (string, string) {
	tooLong := fmt.Sprintf("the category's path is longer than %d bytes", maxPermalinkSourceLen)
	if t.kind == "tag" {
		path := "/tag/" + t.nicename + "/"
		if len(path) > maxPermalinkSourceLen {
			return "", fmt.Sprintf("the tag's path is longer than %d bytes", maxPermalinkSourceLen)
		}
		return path, ""
	}
	parts := []string{t.nicename}
	size := len("/category/") + len(t.nicename) + 1
	if size > maxPermalinkSourceLen {
		return "", tooLong
	}
	seen := map[string]bool{termRefKey(t.kind, t.nicename): true}
	parent := t.parentNicename
	for parent != "" {
		key := termRefKey(t.kind, parent)
		if seen[key] {
			return "", "the category's parent chain loops back to itself"
		}
		if len(parts) == maxCategoryAncestry {
			return "", fmt.Sprintf("the category is nested more than %d levels deep", maxCategoryAncestry)
		}
		size += len(parent) + 1
		if size > maxPermalinkSourceLen {
			return "", tooLong
		}
		seen[key] = true
		parts = append(parts, parent)
		parentTerm, ok := terms[key]
		if !ok {
			break
		}
		parent = parentTerm.parentNicename
	}
	slices.Reverse(parts)
	return "/category/" + strings.Join(parts, "/") + "/", ""
}

func permalinkEntryCounts(mappings []PermalinkMapping) (kept, needRedirect int) {
	for _, mapping := range mappings {
		if mapping.Kind != "post" && mapping.Kind != "page" {
			continue
		}
		if mapping.Outcome == permalinkKeptOutcome {
			kept++
		} else {
			needRedirect++
		}
	}
	return kept, needRedirect
}

func permalinkScanOutcome(sourcePath, destinationPath, reason string) (string, string) {
	if reason == "" && hasUnmatchableEscape(sourcePath) {
		reason = escapedPermalinkReason
	}
	if reason == "" && !redirects.ValidExactSitePath(sourcePath) {
		reason = "the permalink path cannot be represented as an exact redirect"
	}
	if reason != "" {
		return permalinkUnavailableOutcome, reason
	}
	if sourcePath == destinationPath {
		return permalinkKeptOutcome, ""
	}
	return permalinkRedirectOutcome, ""
}

func wordpressSourcePath(raw, siteHost string) (string, string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", "the export has no permalink for this object"
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", "the permalink is not a URL the scan can read"
	}
	if u.Host != "" && siteHost != "" && !strings.EqualFold(u.Hostname(), siteHost) {
		return "", "the permalink is not on the exported site"
	}
	if escaped := u.EscapedPath(); hasUnmatchableEscape(escaped) || !utf8.ValidString(u.Path) {
		// The decoded path would name a different address, or hold bytes
		// PostgreSQL text refuses, so the report keeps the escaped form.
		return escaped, escapedPermalinkReason
	}
	path := u.Path
	if path == "" {
		path = "/"
	}
	if u.RawQuery != "" {
		return path, "query-based permalinks cannot be matched by a redirect"
	}
	if !redirects.ValidSitePath(path) {
		return path, "the permalink path is not a safe site path"
	}
	return path, ""
}

const escapedPermalinkReason = "the permalink has an escaped character (such as %2F or %00) that a redirect cannot match; add a redirect by hand if the address matters"

// hasUnmatchableEscape reports whether path has a %XX escape for a byte that
// changes the path's meaning once decoded: a separator, a percent sign, a
// query or fragment mark, or a control character. Escaped UTF-8 letters,
// common in WordPress slugs, are fine.
func hasUnmatchableEscape(path string) bool {
	for i := 0; i+2 < len(path); i++ {
		if path[i] != '%' || !isHex(path[i+1]) || !isHex(path[i+2]) {
			continue
		}
		b := unhex(path[i+1])<<4 | unhex(path[i+2])
		if b < 0x20 || b == 0x7f || strings.IndexByte("/\\%?#", b) >= 0 {
			return true
		}
	}
	return false
}

func isHex(c byte) bool {
	return '0' <= c && c <= '9' || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F'
}

func unhex(c byte) byte {
	switch {
	case c <= '9':
		return c - '0'
	case c <= 'F':
		return c - 'A' + 10
	default:
		return c - 'a' + 10
	}
}

// permalinkNotices returns the scan report's cautions for the exported site
// at sourceRef. Author and taxonomy archive paths are built at the site root,
// so a site under a path (https://example.com/news) needs them checked.
func permalinkNotices(sourceRef string) []string {
	notices := []string{}
	if u, err := url.Parse(sourceRef); err == nil && strings.Trim(u.Path, "/") != "" {
		notices = append(notices, "the WordPress site is under "+u.EscapedPath()+"/: author, category and tag archive addresses are mapped as if the site were at the domain root, so check those redirects by hand")
	}
	return notices
}
