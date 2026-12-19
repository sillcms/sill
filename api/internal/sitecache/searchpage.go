package sitecache

import (
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/logging"
)

// The search page sends no-store so no browser or CDN keeps results past a
// publish; the front door keeps its own copy, purged with the search API's.
const searchPageCacheControl = "no-store"

// isSearchPagePath reports whether path may be the site search page:
// /search/ for the default language and /<prefix>/search/ for the others.
// The front door has no language list, so any path ending in /search/ counts.
// A post or term that happens to be called "search" only loses downstream
// caching for requests that carry a q, and those count against the search budget.
func isSearchPagePath(path string) bool {
	return strings.HasSuffix(path, "/search/")
}

// isSearchPageKey reports whether a cache key is a search page render for a query.
func isSearchPageKey(key string) bool {
	path, query, ok := strings.Cut(key, "?")
	return ok && query != "" && isSearchPagePath(path)
}

// normalSearchPageQuery keeps only the q the page reads, normalised as the
// search API normalises it. It is empty when there is nothing to search for.
func normalSearchPageQuery(c fiber.Ctx) string {
	q := strings.ToLower(strings.Join(strings.Fields(c.Query("q")), " "))
	if q == "" {
		return ""
	}
	return url.Values{"q": {q}}.Encode()
}

// handleSearchPage serves a search page render from the front door's cache,
// and renders a miss only within the client's uncached-search budget: every
// miss is a full-text query behind the renderer.
func (d *frontDoor) handleSearchPage(c fiber.Ctx, method string) error {
	defer c.Set(fiber.HeaderCacheControl, searchPageCacheControl)
	head := method == http.MethodHead
	cacheKey := c.Path() + "?" + string(c.Request().URI().QueryString())
	cached, cachedOK, cacheErr := d.cache.Get(requestContext(c), cacheKey)
	if cacheErr == nil && cachedOK && fresh(cached, d.now()) {
		logging.SetCacheStatus(c, "hit")
		return d.writeEntry(c, cached, head)
	}
	if decision := d.searchLimiter.allow(ClientKey(c, d.trustedProxies)); !decision.allowed {
		if cacheErr == nil && cachedOK && !cached.Purged {
			logging.SetCacheStatus(c, "stale")
			return d.writeEntry(c, cached, head)
		}
		return searchPageRateLimited(c, decision)
	}
	logging.SetCacheStatus(c, "miss")
	c.Locals(siteKeyLocal{}, true)

	resp, err := d.group.Do(http.MethodGet+" "+cacheKey, func() (*originResponse, error) {
		return d.fetch(c, http.MethodGet)
	})
	if err != nil || (resp != nil && resp.status >= 500) {
		if entry, ok, lookupErr := d.cache.Get(requestContext(c), cacheKey); lookupErr == nil && ok && !entry.Purged {
			logging.SetCacheStatus(c, "stale")
			return d.writeEntry(c, entry, head)
		}
	}
	if err != nil || resp == nil {
		return badGateway(c)
	}
	if resp.status == http.StatusNotFound || resp.status == http.StatusGone {
		_ = d.cache.Delete(requestContext(c), cacheKey)
	}
	// The renderer marks the page no-store for downstream caches; that is the
	// one directive the front door overrides here, never a cookie or private.
	if resp.status == http.StatusOK && isCacheableRepresentation(resp.header) && searchPageShareable(resp.header) {
		entry := d.entryFromResponse(resp)
		entry.ExpiresAt = entry.StoredAt.Add(publicAPICacheTTL)
		entry.Tags = append(entry.Tags, publicAPITag)
		d.store(c, cacheKey, entry)
		return d.writeEntry(c, entry, head)
	}
	return writeOriginResponse(c, resp, head)
}

func searchPageShareable(header http.Header) bool {
	if len(header.Values("Set-Cookie")) > 0 {
		return false
	}
	return !strings.Contains(strings.ToLower(strings.Join(header.Values("Cache-Control"), ",")), "private")
}

func searchPageRateLimited(c fiber.Ctx, decision publicAPIRateDecision) error {
	seconds := max(int(math.Ceil(decision.retryAfter.Seconds())), 1)
	c.Set(fiber.HeaderRetryAfter, strconv.Itoa(seconds))
	c.Set(fiber.HeaderContentType, fiber.MIMETextHTMLCharsetUTF8)
	return c.Status(fiber.StatusTooManyRequests).SendString(
		`<!doctype html><html><head><meta charset="utf-8"><meta name="robots" content="noindex"><title>Too many searches</title></head>` +
			`<body><h1>Too many searches</h1><p>Please wait a minute and search again.</p></body></html>` + "\n")
}
