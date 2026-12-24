package sitecache

import (
	"mime"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"gocms/api/internal/deploy"
	"gocms/api/internal/redirects"
)

var markdownMirrorPath = redirects.MarkdownMirrorPath

func markdownPaths(path, accept string) (upstreamPath, cacheKey string) {
	if prefersMarkdown(accept) {
		if mirror := markdownMirrorPath(path); mirror != "" {
			return mirror, mirror
		}
	}
	return path, path
}

func isMarkdown(contentType string) bool {
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		mediaType = strings.TrimSpace(strings.Split(contentType, ";")[0])
	}
	return strings.EqualFold(mediaType, "text/markdown")
}

func isPlainText(contentType string) bool {
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		mediaType = strings.TrimSpace(strings.Split(contentType, ";")[0])
	}
	return strings.EqualFold(mediaType, "text/plain")
}

func isPageRepresentation(contentType string) bool {
	return isHTML(contentType) || isMarkdown(contentType)
}

func isCacheableRepresentation(header http.Header) bool {
	contentType := header.Get("Content-Type")
	if isHTML(contentType) || isMarkdown(contentType) {
		return true
	}
	return (isPlainText(contentType) || isRSS(contentType) || isXML(contentType) || isJSON(contentType)) && len(parseTags(header.Get("X-Cache-Tags"))) > 0
}

func isJSON(contentType string) bool {
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		mediaType = strings.TrimSpace(strings.Split(contentType, ";")[0])
	}
	return strings.EqualFold(mediaType, "application/json")
}

func isRSS(contentType string) bool {
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		mediaType = strings.TrimSpace(strings.Split(contentType, ";")[0])
	}
	return strings.EqualFold(mediaType, "application/rss+xml")
}

func isXML(contentType string) bool {
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		mediaType = strings.TrimSpace(strings.Split(contentType, ";")[0])
	}
	return strings.EqualFold(mediaType, "application/xml")
}

func prefersMarkdown(header string) bool {
	markdownQ, markdownOrder, ok := acceptQuality(header, "text/markdown")
	if !ok || markdownQ <= 0 {
		return false
	}
	htmlQ, htmlOrder, htmlOK := acceptQuality(header, "text/html")
	if !htmlOK {
		// A wildcard accepts HTML at its own quality; the more specific range wins.
		for _, wildcard := range []string{"text/*", "*/*"} {
			if q, order, ok := acceptQuality(header, wildcard); ok {
				htmlQ, htmlOrder, htmlOK = q, order, true
				break
			}
		}
	}
	if !htmlOK || htmlQ <= 0 {
		return true
	}
	return markdownQ > htmlQ || (markdownQ == htmlQ && markdownOrder < htmlOrder)
}

func acceptQuality(header, want string) (quality float64, order int, found bool) {
	quality = -1
	for index, part := range strings.Split(header, ",") {
		pieces := strings.Split(part, ";")
		if !strings.EqualFold(strings.TrimSpace(pieces[0]), want) {
			continue
		}
		q := 1.0
		for _, parameter := range pieces[1:] {
			key, value, ok := strings.Cut(parameter, "=")
			if !ok || !strings.EqualFold(strings.TrimSpace(key), "q") {
				continue
			}
			parsed, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
			if err != nil {
				q = 0
				break
			}
			q = parsed
		}
		if q < 0 {
			q = 0
		}
		if q > 1 {
			q = 1
		}
		if !found || q > quality {
			quality, order, found = q, index, true
		}
	}
	return quality, order, found
}

// markdownCopiesHeader is the renderer's note that the site turned Markdown
// copies off; it never reaches the visitor.
const markdownCopiesHeader = "X-Markdown-Copies"

func addMarkdownHeaders(header http.Header, requestPath string) {
	copiesOff := strings.EqualFold(header.Get(markdownCopiesHeader), "off")
	header.Del(markdownCopiesHeader)
	if copiesOff || !isPageRepresentation(header.Get("Content-Type")) || !hasEntryTag(header.Get("X-Cache-Tags")) {
		return
	}
	mirror := requestPath
	if !strings.HasSuffix(mirror, ".md") {
		mirror = markdownMirrorPath(requestPath)
	}
	if mirror == "" {
		return
	}
	addVary(header, "Accept")
	link := `<` + mirror + `>; rel="alternate"; type="text/markdown"`
	for _, existing := range header.Values("Link") {
		if existing == link {
			return
		}
	}
	header.Add("Link", link)
}

// hasMarkdownLink reports whether the header carries the alternate Link to the
// page's own Markdown mirror, the one addMarkdownHeaders writes. A Markdown
// link with another rel or target does not count.
func hasMarkdownLink(header http.Header, mirror string) bool {
	want := `<` + mirror + `>; rel="alternate"; type="text/markdown"`
	for _, link := range header.Values("Link") {
		if link == want {
			return true
		}
	}
	return false
}

func hasEntryTag(value string) bool {
	for _, tag := range parseTags(value) {
		if strings.HasPrefix(tag, "entry:") {
			return true
		}
	}
	return false
}

func addVary(header http.Header, name string) {
	for _, value := range header.Values("Vary") {
		for _, existing := range strings.Split(value, ",") {
			if strings.EqualFold(strings.TrimSpace(existing), name) {
				return
			}
		}
	}
	header.Add("Vary", name)
}

// addressTags returns the path tags of every public address that can serve
// the entry stored under cacheKey for a request to path. A markdown mirror
// entry is shared by its own address and by the page negotiated to markdown,
// so it carries both whichever request filled it.
func addressTags(path, cacheKey string) []string {
	tags := []string{deploy.PathTag(path)}
	for _, p := range []string{cacheKey, markdownMirrorPath(cacheKey), redirects.MarkdownMirrorPage(cacheKey)} {
		if tag := deploy.PathTag(p); p != "" && !slices.Contains(tags, tag) {
			tags = append(tags, tag)
		}
	}
	return tags
}
