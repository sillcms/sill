package sitecache

import (
	"net/http"
	"strings"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/logging"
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

func setPreviewHeaders(c fiber.Ctx) {
	c.Set(fiber.HeaderCacheControl, "private, no-store")
	c.Set("X-Robots-Tag", "noindex, nofollow")
	// Links on the page would otherwise carry the token to other sites.
	c.Set(fiber.HeaderReferrerPolicy, "no-referrer")
}
