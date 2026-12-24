package redirects

import (
	"strconv"
	"strings"
)

// HomePath is the Go equivalent of web/src/lib/paths.ts homePath, except that a
// language langs leaves out has no home: "".
func HomePath(lang string, langs []Language) string {
	return homePath(lang, langs)
}

// BlogPath is the Go equivalent of web/src/lib/paths.ts blogPath, or "" for a
// language langs leaves out.
func BlogPath(lang string, langs []Language) string {
	home := homePath(lang, langs)
	if home == "" {
		return ""
	}
	return home + "blog/"
}

const archivePageSegment = "page/"

// PagedPath is the Go equivalent of web/src/lib/pagination.ts pagedPath.
func PagedPath(base string, page int) string {
	if page <= 1 {
		return base
	}
	return base + archivePageSegment + strconv.Itoa(page) + "/"
}

// ArchivePage reports the page number an archive at base answers path with, as
// web/src/lib/resolve.ts reads it: 1 for base and for page/1/, which redirects
// to base, and n for page/<n>/. A missing trailing slash counts as present,
// because the site redirects to the address that has it. The boolean is false
// for every other path. web/test/site-paths.json holds the shared cases.
func ArchivePage(base, path string) (int, bool) {
	if !strings.HasSuffix(path, "/") {
		path += "/"
	}
	if path == base {
		return 1, true
	}
	rest, ok := strings.CutPrefix(path, base+archivePageSegment)
	if !ok {
		return 0, false
	}
	number := strings.TrimSuffix(rest, "/")
	page, err := strconv.Atoi(number)
	if err != nil || page < 1 || len(number) > 6 || strconv.Itoa(page) != number {
		return 0, false
	}
	return page, true
}

// ArchivePageExists reports whether an archive with published entries has the
// given page. An empty archive still has its first page.
func ArchivePageExists(page int, published int64) bool {
	return page == 1 || page > 1 && int64(page) <= (published+ArchivePageSize-1)/ArchivePageSize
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

// rootFilePaths are the fixed files web/src/pages and web/astro.config.mjs
// serve at the site root, independent of language.
var rootFilePaths = map[string]bool{
	SitemapIndexPath:           true,
	RobotsPath:                 true,
	"/sitemap.md":              true,
	"/llms.txt":                true,
	"/llms-full.txt":           true,
	"/AGENTS.md":               true,
	"/speculationrules.json":   true,
	"/section-styles.json":     true,
	"/.well-known/tdmrep.json": true,
}

// RendererOwnedFilePath reports whether path is a feed, sitemap, robots.txt or
// other root file the public renderer serves for langs. The comparison is
// exact, like the redirect matcher's, apart from one tolerated trailing slash.
func RendererOwnedFilePath(path string, langs []Language) bool {
	path = strings.TrimSuffix(path, "/")
	if rootFilePaths[path] {
		return true
	}
	for _, l := range langs {
		if path == FeedPath(l.Code) || path == SitemapPath(l.Code) {
			return true
		}
	}
	return false
}
