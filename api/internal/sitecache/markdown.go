package sitecache

import (
	"mime"
	"net/http"
	"strconv"
	"strings"
)

func markdownMirrorPath(path string) string {
	if path == "/" {
		return "/index.md"
	}
	// A page with slug "index" would share the home page's mirror.
	if path == "/index/" || !strings.HasSuffix(path, "/") || strings.HasSuffix(path, ".md") {
		return ""
	}
	return strings.TrimSuffix(path, "/") + ".md"
}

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
	return (isPlainText(contentType) || isRSS(contentType)) && len(parseTags(header.Get("X-Cache-Tags"))) > 0
}

func isRSS(contentType string) bool {
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		mediaType = strings.TrimSpace(strings.Split(contentType, ";")[0])
	}
	return strings.EqualFold(mediaType, "application/rss+xml")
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

func addMarkdownHeaders(header http.Header, requestPath string) {
	if !isPageRepresentation(header.Get("Content-Type")) || !hasEntryTag(header.Get("X-Cache-Tags")) {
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
