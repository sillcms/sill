package redirects

import "strconv"

// HomePath is the Go equivalent of web/src/lib/paths.ts homePath.
func HomePath(lang string, langs []Language) string {
	return homePath(lang, langs)
}

// BlogPath is the Go equivalent of web/src/lib/paths.ts blogPath.
func BlogPath(lang string, langs []Language) string {
	return homePath(lang, langs) + "blog/"
}

// PagedPath is the Go equivalent of web/src/lib/pagination.ts pagedPath.
func PagedPath(base string, page int) string {
	if page <= 1 {
		return base
	}
	return base + "page/" + strconv.Itoa(page) + "/"
}

// FeedPath is the Go equivalent of web/src/lib/feed.ts feedPath.
func FeedPath(lang string) string {
	return "/rss-" + lang + ".xml"
}

// SitemapPath is the address web/src/pages/sitemap-[lang].xml.ts serves.
func SitemapPath(lang string) string {
	return "/sitemap-" + lang + ".xml"
}
