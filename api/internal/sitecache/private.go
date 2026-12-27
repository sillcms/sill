package sitecache

import (
	"bytes"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/valyala/fasthttp"

	"gocms/api/internal/auth"
)

const privateCacheControl = "private, no-store"

// privateRequestKey is the request user value that marks a request as private:
// it carries a credential or a preview token. It is set before any handler
// runs, so every page cache write can see it.
const privateRequestKey = "sitecache.private"

// privateBoundary wraps the server's request handler, outside Fiber, so it also
// covers responses Fiber writes before routing (a 501 for an unknown method).
// A request that carries a session cookie or an Authorization header, even an
// empty one, is marked private before Fiber sees it; markPreview adds preview
// paths once Fiber has normalized the path. Every response to a private request
// gets Cache-Control: private, no-store and loses its CDN cache headers,
// whatever the route, the renderer or the error handler set, so no browser or
// CDN keeps a copy and no CDN can file it under a purge tag.
func privateBoundary(next fasthttp.RequestHandler, cdnTagHeader string) fasthttp.RequestHandler {
	return func(ctx *fasthttp.RequestCtx) {
		markCredentials(ctx)
		next(ctx)
		applyPrivate(ctx, cdnTagHeader)
	}
}

// privateErrorBoundary applies the same rule to the server's error handler,
// which fasthttp calls instead of the request handler when it cannot read the
// request, such as a body over the size limit.
func privateErrorBoundary(next func(*fasthttp.RequestCtx, error), cdnTagHeader string) func(*fasthttp.RequestCtx, error) {
	return func(ctx *fasthttp.RequestCtx, err error) {
		markCredentials(ctx)
		next(ctx, err)
		applyPrivate(ctx, cdnTagHeader)
	}
}

func markCredentials(ctx *fasthttp.RequestCtx) {
	if hasCredentials(&ctx.Request.Header) {
		ctx.SetUserValue(privateRequestKey, true)
	}
}

// edgeCacheHeaders are the CDN tag and cache-lifetime headers a private
// response loses, besides CDN_TAG_HEADER. Fastly, Cloudflare and Akamai let Surrogate-Control,
// Cloudflare-CDN-Cache-Control and Edge-Control override Cache-Control at the
// edge, so any of them could get a private page cached there.
var edgeCacheHeaders = []string{
	"Cache-Tag", "CDN-Cache-Control", "Surrogate-Key",
	"Surrogate-Control", "Cloudflare-CDN-Cache-Control", "Edge-Control",
}

// applyPrivate rewrites the cache headers of a response to a private request.
// It deletes every Cache-Control field first: the renderer may send several,
// and Set would replace only the first.
func applyPrivate(ctx *fasthttp.RequestCtx, cdnTagHeader string) {
	if ctx.UserValue(commentFormRequest{}) != nil {
		replaceCacheHeaders(&ctx.Response.Header, cdnTagHeader, "no-store")
		return
	}
	if marked, _ := ctx.UserValue(privateRequestKey).(bool); !marked {
		return
	}
	replaceCacheHeaders(&ctx.Response.Header, cdnTagHeader, privateCacheControl)
}

func replaceCacheHeaders(header *fasthttp.ResponseHeader, cdnTagHeader, cacheControl string) {
	for _, name := range edgeCacheHeaders {
		header.Del(name)
	}
	if cdnTagHeader != "" {
		header.Del(cdnTagHeader)
	}
	header.Del(fiber.HeaderCacheControl)
	header.Set(fiber.HeaderCacheControl, cacheControl)
}

// keepOutOfCaches tells browsers and CDNs not to keep an answer that a purge
// overtook while it rendered.
func (d *frontDoor) keepOutOfCaches(c fiber.Ctx) {
	replaceCacheHeaders(&c.Response().Header, d.cdnTagHeader, "no-store")
}

// hasCredentials reports whether the request carries an Authorization header
// or a session cookie. Presence counts, not value: an empty field still marks
// the request as one a browser sent with credentials.
func hasCredentials(h *fasthttp.RequestHeader) bool {
	for key := range h.All() {
		if bytes.EqualFold(key, []byte(fiber.HeaderAuthorization)) {
			return true
		}
	}
	for key, value := range h.Cookies() {
		// A cookie without "=" parses as a value with an empty name.
		if string(key) == auth.SessionCookieName || (len(key) == 0 && string(value) == auth.SessionCookieName) {
			return true
		}
	}
	return false
}

// markPreview marks a request whose path the router would send to
// /preview/:token, /preview/:token/section/:key,
// /preview/:token/sample/:type/:style or /preview/:token/site/*: Fiber matches
// routes case-insensitively, ignores trailing slashes and needs nonempty
// parameters with no slash in them. Only the * may be empty or hold slashes.
func markPreview(c fiber.Ctx) error {
	path := strings.TrimRight(strings.ToLower(c.Path()), "/")
	if rest, ok := strings.CutPrefix(path, "/preview/"); ok && previewParams(rest) {
		c.RequestCtx().SetUserValue(privateRequestKey, true)
	}
	return c.Next()
}

func previewParams(rest string) bool {
	parts := strings.Split(rest, "/")
	if len(parts) > 1 && parts[1] == "site" {
		return parts[0] != ""
	}
	switch len(parts) {
	case 1:
		return parts[0] != ""
	case 3:
		return parts[0] != "" && parts[1] == "section" && parts[2] != ""
	case 4:
		return parts[0] != "" && parts[1] == "sample" && parts[2] != "" && parts[3] != ""
	}
	return false
}

// privateRequest reports whether the request is private. The page cache must
// not store a response to it, even one rendered without the credentials.
func privateRequest(c fiber.Ctx) bool {
	marked, _ := c.RequestCtx().UserValue(privateRequestKey).(bool)
	return marked
}

// store writes entry to the page cache unless the request is private, so a
// response to a signed-in or token request is never served to a visitor. It
// returns entry, with Purged set when a purge overtook its render or may have.
func (d *frontDoor) store(c fiber.Ctx, key string, entry Entry) Entry {
	if privateRequest(c) {
		return entry
	}
	if entry.ExpiresAt.IsZero() {
		own, _ := d.lifetimes(c, d.responseKind(c, key, entry))
		entry.ExpiresAt = entry.StoredAt.Add(own.Fresh)
	}
	if err := d.cache.Set(requestContext(c), key, entry); err == nil {
		// Reading it back asks the store which purges came since the render started.
		// A copy from a later generation is another request's, stored after a purge.
		if kept, ok, err := d.cache.Get(requestContext(c), key); err == nil && ok {
			entry.Purged = kept.Purged || kept.Generation > entry.Generation
			return entry
		}
	}
	// Without a copy to ask about, any purge since then may be one of its tags.
	generation, err := d.cache.Generation(requestContext(c))
	entry.Purged = err != nil || generation != entry.Generation
	return entry
}
