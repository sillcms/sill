package content

import (
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"gocms/api/internal/redirects"
)

// blockProblem is a schema failure: path is relative to the block (".src", or
// "" for the block itself).
type blockProblem struct {
	path string
	msg  string
}

type blockSchema func(b map[string]any) *blockProblem

// blockSchemas holds every version of each built-in block shape, oldest first.
// A changed shape is appended as a new version and the old one stays, so a body
// saved under an older shape can still be loaded and saved back. A block is
// valid when any version accepts it; the newest version's problem is reported.
var blockSchemas = map[string][]blockSchema{
	"block":     {textBlockV1},
	"image":     {imageBlockV1},
	"video":     {videoBlockV1},
	"gallery":   {galleryBlockV1},
	"divider":   {dividerBlockV1},
	"table":     {tableBlockV1},
	"button":    {buttonBlockV1},
	"code":      {codeBlockV1},
	"codeBlock": {codeBlockV1},
	// ImportedHTMLType has no renderer: the public API drops it.
	ImportedHTMLType: {importedHTMLBlockV1},
	// Page sections; sectionColumns and sectionFaq are added in sections.go.
	"sectionHero":       {sectionHeroV1},
	"sectionCards":      {sectionCardsV1},
	"sectionCta":        {sectionCtaV1},
	"sectionQuote":      {sectionQuoteV1},
	"sectionLogos":      {sectionLogosV1},
	"sectionInstall":    {sectionInstallV1},
	"sectionComparison": {sectionComparisonV1},
}

// ImportedHTMLType is the _type of a block an importer could not convert. Its
// html field holds the original markup, blockName and attrs the source block's
// name and attributes. It is kept for editors to review and rewrite; the public
// API omits it, so its HTML never reaches visitors.
const ImportedHTMLType = "importedHtml"

// MaxImportedHTML is the largest html an imported HTML block may hold, in bytes.
const MaxImportedHTML = 256 << 10

// MaxBodyBlocks is the most top-level blocks a body may hold, and
// MaxBodyNodes the most blocks at every level together: top-level blocks plus
// the column blocks, FAQ questions and answer blocks, cards, logos, install
// commands, buttons and comparison rows inside sections. Both sit far above
// any real page and bound the work one body adds to search indexing. A body
// stored over them still loads; only saving one is refused.
const (
	MaxBodyBlocks = 2000
	MaxBodyNodes  = 3000
)

// MaxBodyBytes is the largest body an entry may have, counted as StoredSize
// does. A body stored over it still loads; only saving one is refused.
const MaxBodyBytes = 2 << 20

// checkBodySize refuses a body over MaxBodyBytes before it is parsed.
func checkBodySize(body json.RawMessage) error {
	if StoredSize(body) <= MaxBodyBytes {
		return nil
	}
	return ValidationError{Msg: fmt.Sprintf("the content is too large: an entry body may be at most %d MiB; split it into several entries", MaxBodyBytes>>20), Field: "body"}
}

// MaxSEOBytes is the largest seo object an entry or a term may have, counted
// as StoredSize does. One stored over it still loads; only saving it is
// refused.
const MaxSEOBytes = 64 << 10

// StoredSize is the length of the JSON in body as jsonb gives it back, not
// counting the spaces between tokens. A restored revision is saved again in
// that form, where every number is written out: 1e6 comes back as 1000000.
// Strings never come back longer.
func StoredSize(body []byte) int {
	size := 0
	for i := 0; i < len(body); {
		end := i + 1
		switch c := body[i]; {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
		case c == '"':
			for end < len(body) && body[end] != '"' {
				if body[end] == '\\' {
					end++
				}
				end++
			}
			end = min(end+1, len(body))
			size += end - i
		case c == '-' || c >= '0' && c <= '9':
			for end < len(body) && strings.IndexByte("0123456789.eE+-", body[end]) >= 0 {
				end++
			}
			size += plainLength(string(body[i:end]))
		default:
			size++
		}
		i = end
	}
	return size
}

// plainLength is the length of a JSON number as jsonb writes it: no exponent,
// and no sign on zero.
func plainLength(number string) int {
	mantissa, exponent, _ := strings.Cut(strings.ToLower(number), "e")
	// An exponent out of int's range parses as the nearest int, and any this
	// large is over the limit anyway.
	e, _ := strconv.Atoi(exponent)
	e = max(-MaxBodyBytes-1, min(e, MaxBodyBytes+1))
	mantissa, negative := strings.CutPrefix(mantissa, "-")
	whole, fraction, _ := strings.Cut(mantissa, ".")
	digits := whole + fraction
	zeros := len(digits) - len(strings.TrimLeft(digits, "0"))
	length := 1 // the integer part of zero
	if zeros < len(digits) {
		length = max(len(whole)+e-zeros, 1)
		if negative {
			length++
		}
	}
	if scale := len(fraction) - e; scale > 0 {
		length += 1 + scale
	}
	return length
}

// MaxBodyGlobals is the most globals (site-wide fields) the texts of a body may
// insert. The body names each by its key, and a page writes out the whole value
// every time. The site fills in no more than these of a body stored without the
// limit: MAX_BODY_GLOBALS in web/src/lib/globals.ts.
const MaxBodyGlobals = 1000

// insertedGlobals counts the globals inserted in v, a body or a part of one.
func insertedGlobals(v any) int {
	n := 0
	switch v := v.(type) {
	case []any:
		for _, item := range v {
			n += insertedGlobals(item)
		}
	case map[string]any:
		if v["_type"] == "global" {
			n++
		}
		for _, field := range v {
			n += insertedGlobals(field)
		}
	}
	return n
}

// linkedBytes is what the addresses of the links in v, a body or a part of one,
// add to a page or file: a body has an address once, but whatever writes it out
// repeats the address for each piece of text in the link. The sum can pass what
// a 32-bit int holds.
func linkedBytes(v any) int64 {
	n := int64(0)
	switch v := v.(type) {
	case []any:
		for _, item := range v {
			n += linkedBytes(item)
		}
	case map[string]any:
		for _, field := range v {
			n += linkedBytes(field)
		}
		links := addressLengths(v)
		for _, child := range objects(v["children"]) {
			marks, _ := child["marks"].([]any)
			for _, mark := range marks {
				key, _ := mark.(string)
				n += int64(links[key])
			}
		}
	}
	return n
}

// addressLengths maps the key of each link in block to the length of its
// address, the longest one when two links share a key.
func addressLengths(block map[string]any) map[string]int {
	lengths := map[string]int{}
	for _, def := range objects(block["markDefs"]) {
		key, _ := def["_key"].(string)
		href, _ := def["href"].(string)
		lengths[key] = max(lengths[key], len(href))
	}
	return lengths
}

// DropLinksOver takes the addresses of the links in block from left, which is
// MaxBodyBytes at the start of a body, and counts them as a save does. A piece
// of text whose link does not fit stays without that link, and changed is true.
// Only a body stored before a save had that limit can have one.
func DropLinksOver(block map[string]any, left *int) (changed bool) {
	lengths := addressLengths(block)
	if len(lengths) == 0 {
		return false
	}
	for _, child := range objects(block["children"]) {
		marks, _ := child["marks"].([]any)
		kept := make([]any, 0, len(marks))
		for _, mark := range marks {
			key, _ := mark.(string)
			if lengths[key] > *left {
				continue
			}
			*left -= lengths[key]
			kept = append(kept, mark)
		}
		if len(kept) < len(marks) {
			child["marks"], changed = kept, true
		}
	}
	return changed
}

func validateBody(blocks []map[string]any) error {
	if len(blocks) > MaxBodyBlocks {
		return ValidationError{Msg: fmt.Sprintf("body must hold at most %d blocks", MaxBodyBlocks), Field: "body"}
	}
	nodes, linked, globals := 0, int64(0), 0
	for i, b := range blocks {
		path := fmt.Sprintf("body[%d]", i)
		t, _ := b["_type"].(string)
		if t == "" {
			return ValidationError{Msg: "every body block needs a _type", Field: "body", Path: path + "._type"}
		}
		if p := blockProblemOf(t, b); p != nil {
			return blockError(path, t, p)
		}
		nodes += blockNodes(t, b)
		if nodes > MaxBodyNodes {
			return ValidationError{
				Msg:   fmt.Sprintf("%s: body must hold at most %d blocks at all levels, counting those inside sections", path, MaxBodyNodes),
				Field: "body", Path: path, BlockType: t,
			}
		}
		if linked += linkedBytes(b); linked > MaxBodyBytes {
			return ValidationError{
				Msg:   fmt.Sprintf("%s: the addresses of the links in the body may take up at most %d MiB, counted for every piece of text in a link; use shorter addresses", path, MaxBodyBytes>>20),
				Field: "body", Path: path, BlockType: t,
			}
		}
		if globals += insertedGlobals(b); globals > MaxBodyGlobals {
			return ValidationError{
				Msg:   fmt.Sprintf("%s: the texts of a body may insert at most %d global values; write some of them as text", path, MaxBodyGlobals),
				Field: "body", Path: path, BlockType: t,
			}
		}
	}
	return nil
}

// blockNodes counts b, a block of type t, and the items its section holds. A
// section keeps fields its type does not define, and those do not count.
func blockNodes(t string, b map[string]any) int {
	count := func(obj map[string]any, key string) int {
		items, _ := obj[key].([]any)
		return len(items)
	}
	n := 1
	switch t {
	case "sectionHero":
		n += count(b, "buttons")
	case "sectionCards":
		n += count(b, "cards") + count(b, "buttons")
	case "sectionCta":
		if _, ok := b["button"].(map[string]any); ok {
			n++
		}
	case "sectionColumns":
		for _, column := range objects(b["columns"]) {
			n += count(column, "blocks")
		}
	case "sectionFaq":
		n += count(b, "buttons")
		for _, item := range objects(b["items"]) {
			n += 1 + count(item, "answer")
		}
	case "sectionLogos":
		n += count(b, "logos")
	case "sectionInstall":
		n += count(b, "commands")
	case "sectionComparison":
		n += count(b, "rows")
	}
	return n
}

// blockProblemOf checks b, a block of type t, against every version of its
// shape and reports the newest version's problem when none accepts it.
func blockProblemOf(t string, b map[string]any) *blockProblem {
	versions, ok := blockSchemas[t]
	if !ok {
		return &blockProblem{"._type", "unknown block type " + t}
	}
	// Every block type except image has always had its children and
	// markDefs checked, whatever its schema version.
	if t != "image" {
		if p := spanFieldsProblem(t, b); p != nil {
			return p
		}
	}
	var newest *blockProblem
	for v := len(versions) - 1; v >= 0; v-- {
		p := versions[v](b)
		if p == nil {
			return nil
		}
		if newest == nil {
			newest = p
		}
	}
	return newest
}

func blockError(path, blockType string, p *blockProblem) ValidationError {
	return ValidationError{Msg: path + ": " + p.msg, Field: "body", Path: path + p.path, BlockType: blockType}
}

// MaxListLevel is the deepest list nesting a text block may ask for.
const MaxListLevel = 8

// textBlockV1 covers paragraphs, headings, quotes and list items, which share
// one block type in Portable Text. Style and listItem are checked only for
// their JSON type: both renderers show values they do not know (such as style
// "constructor") as plain text, and bodies holding them were saved before
// these schemas existed. An itemKind is not checked at all: a body may hold any
// value from before the field had a meaning, and both renderers show every
// value but check and caveat as a plain item. Level 0 and below render as level 1 for the same
// reason, but a level is a whole number no deeper than MaxListLevel, since a
// renderer opens one list per level.
func textBlockV1(b map[string]any) *blockProblem {
	if !optionalString(b, "style") {
		return &blockProblem{".style", "style must be a string"}
	}
	if !optionalString(b, "listItem") {
		return &blockProblem{".listItem", "listItem must be a string"}
	}
	if raw, present := b["level"]; present {
		n, ok := raw.(float64)
		if !ok {
			return &blockProblem{".level", "level must be a number"}
		}
		if n != math.Trunc(n) || n > MaxListLevel {
			return &blockProblem{".level", fmt.Sprintf("level must be a whole number no greater than %d", MaxListLevel)}
		}
	}
	return nil
}

// codeBlockV1 covers code and codeBlock blocks. The Markdown renderer reads
// the code from code, or from the span children when code is absent.
func codeBlockV1(b map[string]any) *blockProblem {
	if !optionalString(b, "code") {
		return &blockProblem{".code", "code must be a string"}
	}
	if !optionalString(b, "language") {
		return &blockProblem{".language", "code language must be a string"}
	}
	return nil
}

// spanFieldsProblem checks the Portable Text children and markDefs fields of a
// block of type t. A text block may also hold inserted globals.
func spanFieldsProblem(t string, b map[string]any) *blockProblem {
	if raw, present := b["children"]; present {
		children, ok := raw.([]any)
		if !ok {
			return &blockProblem{".children", "children must be an array"}
		}
		for j, c := range children {
			at := fmt.Sprintf(".children[%d]", j)
			child, ok := c.(map[string]any)
			if !ok {
				return &blockProblem{at, "children must be objects"}
			}
			if t == "block" && child["_type"] == "global" {
				if p := globalRefProblem(child); p != nil {
					return &blockProblem{at + p.path, p.msg}
				}
				continue
			}
			if t, present := child["_type"]; present && t != "span" {
				return &blockProblem{at + "._type", "child _type must be span"}
			}
			if _, ok := child["text"].(string); !ok {
				return &blockProblem{at + ".text", "child text must be a string"}
			}
			if marks, present := child["marks"]; present && !stringArray(marks) {
				return &blockProblem{at + ".marks", "child marks must be an array of strings"}
			}
		}
	}
	if raw, present := b["markDefs"]; present {
		defs, ok := raw.([]any)
		if !ok {
			return &blockProblem{".markDefs", "markDefs must be an array"}
		}
		for j, d := range defs {
			at := fmt.Sprintf(".markDefs[%d]", j)
			def, ok := d.(map[string]any)
			if !ok {
				return &blockProblem{at, "markDefs must be objects"}
			}
			_, keyOK := def["_key"].(string)
			_, typeOK := def["_type"].(string)
			if !keyOK || !typeOK {
				return &blockProblem{at, "markDefs need string _key and _type"}
			}
			if !optionalString(def, "href") {
				return &blockProblem{at + ".href", "markDef href must be a string"}
			}
		}
	}
	return nil
}

func imageBlockV1(b map[string]any) *blockProblem {
	return imageProblem(b, "")
}

// imageProblem checks an image object, either an image block or a gallery item.
func imageProblem(img map[string]any, at string) *blockProblem {
	src, ok := img["src"].(string)
	if !ok || !ValidImageSrc(src) {
		return &blockProblem{at + ".src", "image src must be a /media/ path"}
	}
	alt, ok := img["alt"].(string)
	if !ok {
		return &blockProblem{at + ".alt", "image alt must be a string"}
	}
	if decorative, present := img["decorative"]; present {
		isDecorative, ok := decorative.(bool)
		if !ok {
			return &blockProblem{at + ".decorative", "image decorative must be a boolean"}
		}
		if isDecorative && alt != "" {
			return &blockProblem{at + ".alt", "decorative image alt must be empty"}
		}
	}
	if !positiveJSONInt(img["width"]) {
		return &blockProblem{at + ".width", "image width must be a positive integer"}
	}
	if !positiveJSONInt(img["height"]) {
		return &blockProblem{at + ".height", "image height must be a positive integer"}
	}
	if raw, present := img["blurhash"]; present {
		if hash, _ := raw.(string); !ValidBlurhash(hash) {
			return &blockProblem{at + ".blurhash", "image blurhash must be one the media library made, or be left out"}
		}
	}
	return nil
}

func videoBlockV1(b map[string]any) *blockProblem {
	raw, _ := b["url"].(string)
	u, err := url.Parse(raw)
	if raw == "" || err != nil || u.Scheme != "https" || u.Host == "" || strings.ContainsFunc(raw, isSpaceOrControl) {
		return &blockProblem{".url", "video url must be an absolute https URL"}
	}
	if !optionalString(b, "title") {
		return &blockProblem{".title", "video title must be a string"}
	}
	if !optionalString(b, "caption") {
		return &blockProblem{".caption", "video caption must be a string"}
	}
	return nil
}

func galleryBlockV1(b map[string]any) *blockProblem {
	images, ok := b["images"].([]any)
	if !ok || len(images) == 0 {
		return &blockProblem{".images", "gallery images must be a non-empty array"}
	}
	for j, raw := range images {
		at := fmt.Sprintf(".images[%d]", j)
		img, ok := raw.(map[string]any)
		if !ok {
			return &blockProblem{at, "gallery images must be objects"}
		}
		if p := imageProblem(img, at); p != nil {
			return p
		}
	}
	if !optionalString(b, "caption") {
		return &blockProblem{".caption", "gallery caption must be a string"}
	}
	return nil
}

func dividerBlockV1(map[string]any) *blockProblem { return nil }

func importedHTMLBlockV1(b map[string]any) *blockProblem {
	if !optionalString(b, "html") {
		return &blockProblem{".html", "imported html must be a string"}
	}
	if html, _ := b["html"].(string); len(html) > MaxImportedHTML {
		return &blockProblem{".html", fmt.Sprintf("imported html must be at most %d bytes", MaxImportedHTML)}
	}
	return nil
}

// linkHrefRule says in an error what storableLinkHref accepts.
const linkHrefRule = "href must be a site path, an absolute http(s) URL, or a mailto: or tel: address"

// ValidLinkHref reports whether href may be a link target, in a text, on a
// button or on a card or logo: a site path or an absolute http(s) URL, as
// redirects.ValidTarget allows, or a mailto: or tel: address. These are the
// targets the public renderers link to; any other scheme (javascript:, data:,
// vbscript:) is refused, and so is a backslash, which browsers read as a
// slash. A redirect takes only what ValidTarget allows, and an image only what
// ValidImageSrc does.
func ValidLinkHref(href string) bool {
	if strings.Contains(href, `\`) {
		return false
	}
	if redirects.ValidTarget(href) {
		return true
	}
	addr, ok := cutPrefixFold(href, "mailto:")
	if !ok {
		addr, ok = cutPrefixFold(href, "tel:")
	}
	return ok && addr != "" && !strings.ContainsFunc(href, isSpaceOrControl)
}

// storableLinkHref reports whether a save takes href on a button, card or
// logo: what ValidLinkHref allows, and a backslash after the start of a path or
// URL. Stored entries, their revisions and exports can hold such an address, and
// refusing it would block saving, copying, restoring or importing them. The
// public API leaves it out.
func storableLinkHref(href string) bool {
	return ValidLinkHref(href) || redirects.ValidTarget(href)
}

func cutPrefixFold(s, prefix string) (string, bool) {
	if len(s) < len(prefix) || !strings.EqualFold(s[:len(prefix)], prefix) {
		return s, false
	}
	return s[len(prefix):], true
}

// ImportedHTMLCount is how many imported HTML blocks body holds; 0 when body
// is not a block array.
func ImportedHTMLCount(body []byte) int {
	var blocks []struct {
		Type string `json:"_type"`
	}
	if err := json.Unmarshal(body, &blocks); err != nil {
		return 0
	}
	n := 0
	for _, b := range blocks {
		if b.Type == ImportedHTMLType {
			n++
		}
	}
	return n
}

func tableBlockV1(b map[string]any) *blockProblem {
	rows, ok := b["rows"].([]any)
	if !ok || len(rows) == 0 {
		return &blockProblem{".rows", "table rows must be a non-empty array"}
	}
	for j, raw := range rows {
		at := fmt.Sprintf(".rows[%d]", j)
		row, ok := raw.(map[string]any)
		if !ok {
			return &blockProblem{at, "table rows must be objects"}
		}
		if !optionalString(row, "_key") {
			return &blockProblem{at + "._key", "_key must be a string"}
		}
		if !stringArray(row["cells"]) {
			return &blockProblem{at + ".cells", "table cells must be an array of strings"}
		}
	}
	if raw, present := b["headerRow"]; present {
		if _, ok := raw.(bool); !ok {
			return &blockProblem{".headerRow", "table headerRow must be a boolean"}
		}
	}
	return nil
}

func buttonBlockV1(b map[string]any) *blockProblem {
	if text, ok := b["text"].(string); !ok || strings.TrimSpace(text) == "" {
		return &blockProblem{".text", "button text is required"}
	}
	if href, ok := b["href"].(string); !ok || !storableLinkHref(href) {
		return &blockProblem{".href", "button " + linkHrefRule}
	}
	return nil
}

// ValidImageSrc reports whether src may be an image's address: a path under
// /media/. The renderer only resizes images from the media origin, so other
// hosts would not render.
func ValidImageSrc(src string) bool {
	if !strings.HasPrefix(src, "/media/") || strings.ContainsAny(src, "?#%\\") {
		return false
	}
	for _, seg := range strings.Split(src, "/") {
		if seg == ".." || seg == "." {
			return false
		}
	}
	return true
}

// libraryBlurhash matches a blurhash of blurhashX by blurhashY components
// (api/internal/media/placeholder.go): the first character gives their number,
// which sets the length.
var libraryBlurhash = regexp.MustCompile(`^L[0-9A-Za-z#$%*+,\-.:;=?@\[\]^_{|}~]{27}$`)

// ValidBlurhash reports whether hash has the shape of the image placeholders
// that the media library makes. A body stored with another one still loads, but
// the public API leaves the blurhash out.
func ValidBlurhash(hash string) bool {
	return libraryBlurhash.MatchString(hash)
}

func positiveJSONInt(value any) bool {
	n, ok := value.(float64)
	return ok && n > 0 && math.Trunc(n) == n
}

func optionalString(obj map[string]any, key string) bool {
	v, present := obj[key]
	if !present {
		return true
	}
	_, ok := v.(string)
	return ok
}

func isSpaceOrControl(r rune) bool {
	return r <= ' ' || r == 0x7f
}

func stringArray(v any) bool {
	items, ok := v.([]any)
	if !ok {
		return false
	}
	for _, item := range items {
		if _, ok := item.(string); !ok {
			return false
		}
	}
	return true
}

// globalRefKey matches a global's key (migration 00113).
var globalRefKey = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)

// globalRefProblem checks a global inserted in text: it names the global by
// key and holds no value, which the site fills in when it renders the page.
func globalRefProblem(child map[string]any) *blockProblem {
	if key, ok := child["key"].(string); !ok || !globalRefKey.MatchString(key) {
		return &blockProblem{".key", "global key must be a global's key"}
	}
	if !optionalString(child, "_key") {
		return &blockProblem{"._key", "_key must be a string"}
	}
	for field := range child {
		if field != "_type" && field != "_key" && field != "key" {
			return &blockProblem{"." + field, "an inserted global holds only _type, _key and key"}
		}
	}
	return nil
}
