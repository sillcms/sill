package sitecache

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/logging"
	"gocms/api/internal/redirects"
)

const previewNotReadyPage = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="robots" content="noindex, nofollow">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Preview not ready</title>
</head>
<body>
<main>
<h1>This preview is not ready yet</h1>
<p>The page could not be drawn just now. Reload in a few seconds.</p>
</main>
</body>
</html>
`

// previewStateHeader is the renderer's answer to whether the token itself was
// accepted. The door strips it before any answer reaches a browser.
const previewStateHeader = "X-Sill-Preview-State"

// servePreview renders a share link's page. The page shows unpublished content
// to whoever holds the token, so it bypasses the page cache in both directions
// and tells browsers and CDNs not to keep it either.
func (d *frontDoor) servePreview(c fiber.Ctx) error {
	// A static build has no renderer to draw drafts with.
	if d.staticMode(c) {
		return d.staticOff(c)
	}
	logging.SetCacheStatus(c, "bypass")
	path := c.Path()
	if !strings.HasSuffix(path, "/") {
		path += "/"
	}
	resp, err := d.fetchPath(c, http.MethodGet, path)
	if err == nil {
		previewState := resp.header.Get(previewStateHeader)
		resp.header.Del(previewStateHeader)
		if previewState == "ok" {
			if redirect, ok := d.findPreviewRedirect(c); ok && (!redirect.OnlyWhenMissing || resp.status == http.StatusNotFound) {
				return writePreviewRedirect(c, redirect, previewRedirectLocation(c, redirect.Target))
			}
		}
	}
	if err != nil || resp.status >= 500 {
		setPreviewHeaders(c)
		c.Set(fiber.HeaderContentType, "text/html; charset=utf-8")
		c.Set(fiber.HeaderRetryAfter, "5")
		c.Status(fiber.StatusServiceUnavailable)
		if c.Method() == http.MethodHead {
			return nil
		}
		return c.SendString(previewNotReadyPage)
	}
	header := cloneHeader(resp.header)
	header.Del("X-Cache-Tags")
	header.Del(fiber.HeaderCacheControl)
	header.Del(fiber.HeaderETag)
	header.Del(fiber.HeaderLastModified)
	removeHopHeaders(header)
	copyHeaders(c, header)
	setPreviewHeaders(c)
	body := resp.body
	if c.Method() == http.MethodHead {
		body = nil
	}
	return c.Status(resp.status).Send(body)
}

// findPreviewRedirect matches the address after /preview/TOKEN/site with the
// same sent and canonical paths the front door would use for a visitor.
func (d *frontDoor) findPreviewRedirect(c fiber.Ctx) (redirects.Redirect, bool) {
	sentToken, sent, ok := splitPreviewSitePath(pathAsSent(c).routed)
	if !ok {
		return redirects.Redirect{}, false
	}
	token, path, ok := splitPreviewSitePath(c.Path())
	if !ok || token != sentToken {
		return redirects.Redirect{}, false
	}
	return d.findRedirect(c, sent, redirects.PagePath(path))
}

func splitPreviewSitePath(path string) (token, target string, ok bool) {
	rest, ok := strings.CutPrefix(path, "/preview/")
	if !ok {
		return "", "", false
	}
	token, rest, ok = strings.Cut(rest, "/")
	if !ok || token == "" {
		return "", "", false
	}
	if rest == "site" {
		return token, "/", true
	}
	target, ok = strings.CutPrefix(rest, "site/")
	if !ok {
		return "", "", false
	}
	return token, "/" + target, true
}

// writePreviewRedirect keeps permanent moves temporary in a browser: a 301 can
// be remembered in spite of no-store, and an expired preview must never leave
// one behind.
func writePreviewRedirect(c fiber.Ctx, redirect redirects.Redirect, location string) error {
	setPreviewHeaders(c)
	status := redirect.Status
	if status == http.StatusMovedPermanently {
		status = http.StatusFound
	}
	switch status {
	case http.StatusFound, http.StatusTemporaryRedirect:
		c.Set(fiber.HeaderLocation, location)
		c.Status(status)
		return nil
	case http.StatusGone, http.StatusUnavailableForLegalReasons:
		c.Status(status)
		return nil
	default:
		c.Status(fiber.StatusBadGateway)
		return nil
	}
}

func previewRedirectLocation(c fiber.Ctx, target string) string {
	if strings.HasPrefix(target, "//") {
		return target
	}
	u, err := url.Parse(target)
	if err != nil {
		return target
	}
	if u.Host == "" {
		if !strings.HasPrefix(target, "/") || strings.HasPrefix(target, "//") {
			return target
		}
		return previewLocalLocation(c, u, target)
	}
	if u.User != nil || (!strings.EqualFold(u.Scheme, "http") && !strings.EqualFold(u.Scheme, "https")) || !samePreviewHost(c, u) {
		return target
	}
	return previewLocalLocation(c, u, target)
}

func samePreviewHost(c fiber.Ctx, target *url.URL) bool {
	host, err := url.Parse("//" + c.Host())
	if err != nil || !strings.EqualFold(host.Hostname(), target.Hostname()) {
		return false
	}
	return hostPortForPreview(host.Port(), c.Scheme()) == hostPortForPreview(target.Port(), target.Scheme)
}

func hostPortForPreview(port, scheme string) string {
	if port == "" || strings.EqualFold(scheme, "https") && port == "443" || strings.EqualFold(scheme, "http") && port == "80" {
		return ""
	}
	return port
}

// notPreviewed matches the site's files, the addresses that only the site itself
// answers, and escaped tabs and line breaks, which are dropped from a path and can
// uncover a dot segment that leaves the preview. A preview has pages only;
// testdata/preview-pages.json keeps this and previewedPath in
// web/src/lib/theme-preview.ts the same.
var notPreviewed = regexp.MustCompile(`^/(preview/[^/]|api/public(/|$)|_)|(?i:\.[a-z0-9]+/?$|%0[9ad])`)

// previewsPage reports whether path is one a preview can show. An address may
// escape any character, so the names are looked for in the path as a page has it.
func previewsPage(path string) bool {
	return !notPreviewed.MatchString(path) && !notPreviewed.MatchString(redirects.PagePath(path))
}

func previewLocalLocation(c fiber.Ctx, u *url.URL, target string) string {
	token, _, ok := splitPreviewSitePath(c.Path())
	if !ok {
		return target
	}
	path := u.EscapedPath()
	if path == "" {
		path = "/"
	}
	if !cleanPreviewTargetPath(path) || !previewsPage(path) {
		return target
	}
	location := "/preview/" + token + "/site" + path
	if u.RawQuery != "" {
		location += "?" + u.RawQuery
	}
	if strings.Contains(target, "#") {
		location += "#" + u.EscapedFragment()
	}
	return location
}

// cleanPreviewTargetPath accepts only a path the browser and renderer already
// read in the same way. A dot segment or a second spelling of a slash could
// otherwise resolve outside the preview after the prefix is added.
func cleanPreviewTargetPath(path string) bool {
	if !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") || redirects.CleanPath(path) != path {
		return false
	}
	for _, segment := range strings.Split(path, "/") {
		decoded, err := url.PathUnescape(segment)
		if err != nil || decoded == "." || decoded == ".." || strings.ContainsAny(decoded, `/\\`) {
			return false
		}
	}
	return true
}

func setPreviewHeaders(c fiber.Ctx) {
	c.Set(fiber.HeaderCacheControl, "private, no-store")
	c.Set("X-Robots-Tag", "noindex, nofollow")
	// Links on the page would otherwise carry the token to other sites.
	c.Set(fiber.HeaderReferrerPolicy, "no-referrer")
}
