package sitecache

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/logging"
	"gocms/api/internal/redirects"
)

const (
	notFoundBeaconPath = publicAPIPrefix + "/not-found"
	// A visitor sends one beacon per 404 page view, so a client that sends
	// more than a few a minute is not a reader.
	notFoundBeaconRate    = 10
	notFoundBeaconMaxBody = 1024
)

// Paths the front door answers itself never reach a site's 404 page.
var notFoundBeaconOwnedPrefixes = []string{"/media/", "/_image", "/api/", "/oauth/", "/preview/", "/readyz", openAPIDiscoveryPath}

// handleNotFoundBeacon records a 404 that a static host served without the
// front door, reported by the exported 404 page. navigator.sendBeacon posts
// the body as text/plain, so the request needs no CORS preflight and the
// content type is not checked. The caller's claim is not trusted: the path is
// recorded only when a GET through the front door would also be a 404, so a
// beacon can add no row that a plain request could not.
func (d *frontDoor) handleNotFoundBeacon(c fiber.Ctx) error {
	logging.SetCacheStatus(c, "bypass")
	c.Set(fiber.HeaderCacheControl, "no-store")
	if d.publicAPIOff || d.notFound == nil {
		return publicAPIProblem(c, fiber.StatusNotFound, "not_found", "not found")
	}
	if decision := d.beaconLimiter.allow(ClientKey(c, d.trustedProxies)); !decision.allowed {
		return publicAPIRateLimited(c, notFoundBeaconRate, decision)
	}
	var body struct {
		Path     string `json:"path"`
		Referrer string `json:"referrer"`
	}
	raw := c.Body()
	// encoding/json would turn invalid UTF-8 into U+FFFD rather than fail.
	if len(raw) > notFoundBeaconMaxBody || !utf8.Valid(raw) || json.Unmarshal(raw, &body) != nil {
		return publicAPIProblem(c, fiber.StatusBadRequest, "bad_request", "invalid body")
	}
	if err := redirects.ValidateNotFoundPath(body.Path); err != nil {
		return publicAPIProblem(c, fiber.StatusBadRequest, "bad_request", err.Error())
	}
	if strings.ContainsAny(body.Path, "?#") {
		return publicAPIProblem(c, fiber.StatusBadRequest, "bad_request", "path must not contain a query or fragment")
	}
	if path, ok := d.pagePath(c, body.Path); ok && d.beaconPathMissing(c, path) {
		recordStaticNotFound(d.notFound, redirects.NotFoundHit{
			Path:     path,
			Referrer: body.Referrer,
			Bot:      redirects.LooksLikeBot(c.Get(fiber.HeaderUserAgent)),
		})
	}
	return c.SendStatus(fiber.StatusNoContent)
}

// beaconPathMissing answers as a GET of path would: front-door routes and
// redirect sources exist, then the static build or the renderer decides. A
// live-mode cache miss costs one render, as the same GET would.
func (d *frontDoor) beaconPathMissing(c fiber.Ctx, path string) bool {
	for _, prefix := range notFoundBeaconOwnedPrefixes {
		if strings.HasPrefix(path, prefix) {
			return false
		}
	}
	ctx := requestContext(c)
	if d.redirects != nil {
		if _, err := d.redirects.GetBySourcePath(ctx, path); err == nil {
			return false
		}
	}
	if d.staticMode(c) {
		if build, err := d.static.currentRoot(); err == nil {
			_, err := d.static.resolve(build, path)
			return errors.Is(err, os.ErrNotExist) && d.static.canonicalSpelling(build, path) == ""
		}
	}
	if entry, ok, err := d.cache.Get(ctx, path); err == nil && ok && d.fresh(entry) {
		return entry.Status == http.StatusNotFound
	}
	// fetchPath forwards the request's query string; the check is for the bare
	// path, and a query such as ?q= would make the renderer run a search.
	c.Request().URI().SetQueryString("")
	// Its own render group: the response is fetched with the beacon's headers
	// and must not be handed to a visitor's request for the page.
	resp, err := d.group.Do("beacon "+path, func() (*originResponse, error) {
		return d.fetchPath(c, http.MethodGet, path)
	})
	return err == nil && resp != nil && resp.status == http.StatusNotFound
}
