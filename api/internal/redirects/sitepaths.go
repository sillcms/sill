package redirects

import (
	"strconv"
	"strings"
)

// HomePath is the Go equivalent of web/src/lib/paths.ts homePath.
func HomePath(lang string, langs []Language) string {
	return homePath(lang, langs)
}

// BlogPath is the Go equivalent of web/src/lib/paths.ts blogPath.
func BlogPath(lang string, langs []Language) string {
	return homePath(lang, langs) + "blog/"
}

const archivePageSegment = "page/"

// PagedPath is the Go equivalent of web/src/lib/pagination.ts pagedPath.
func PagedPath(base string, page int) string {
	if page <= 1 {
		return base
	}
	return base + archivePageSegment + strconv.Itoa(page) + "/"
}

func FirstPageAliasPath(base string) string {
	return base + archivePageSegment + "1/"
}

// PagedPathPage reports the archive page number path represents under base:
// 1 for base itself, or n for a page/<n>/ address the public renderer resolves
// as a later archive page. The boolean is false for every other path,
// including the renderer's page/1/ alias.
func PagedPathPage(base, path string) (int, bool) {
	if path == base {
		return 1, true
	}
	rest, ok := strings.CutPrefix(path, base+archivePageSegment)
	if !ok {
		return 0, false
	}
	number, ok := strings.CutSuffix(rest, "/")
	if !ok || len(number) > 6 {
		return 0, false
	}
	page, err := strconv.Atoi(number)
	if err != nil || PagedPath(base, page) != path {
		return 0, false
	}
	return page, true
}

// FeedPath is the Go equivalent of web/src/lib/feed.ts feedPath.
func FeedPath(lang string) string {
	return "/rss-" + lang + ".xml"
}

// SitemapPath is the address web/src/pages/sitemap-[lang].xml.ts serves.
func SitemapPath(lang string) string {
	return "/sitemap-" + lang + ".xml"
}

// SitemapIndexPath is the address web/src/pages/sitemap-index.xml.ts serves.
const SitemapIndexPath = "/sitemap-index.xml"

// RobotsPath is the address web/src/pages/robots.txt.ts serves.
const RobotsPath = "/robots.txt"

// RendererOwnedFilePath reports whether path is a feed, sitemap or robots.txt
// address the public renderer serves for langs. The comparison is exact, like
// the redirect matcher's, apart from one tolerated trailing slash.
func RendererOwnedFilePath(path string, langs []Language) bool {
	path = strings.TrimSuffix(path, "/")
	if path == SitemapIndexPath || path == RobotsPath {
		return true
	}
	for _, l := range langs {
		if path == FeedPath(l.Code) || path == SitemapPath(l.Code) {
			return true
		}
	}
	return false
}
