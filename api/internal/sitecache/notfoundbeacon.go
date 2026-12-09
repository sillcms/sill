package sitecache

import (
	"encoding/json"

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

// handleNotFoundBeacon records a 404 that a static host served without the
// front door, reported by the exported 404 page. navigator.sendBeacon posts
// the body as text/plain, so the request needs no CORS preflight and the
// content type is not checked.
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
	if len(c.Body()) > notFoundBeaconMaxBody || json.Unmarshal(c.Body(), &body) != nil {
		return publicAPIProblem(c, fiber.StatusBadRequest, "bad_request", "invalid body")
	}
	if err := redirects.ValidateNotFoundPath(body.Path); err != nil {
		return publicAPIProblem(c, fiber.StatusBadRequest, "bad_request", err.Error())
	}
	recordStaticNotFound(d.notFound, redirects.NotFoundHit{
		Path:     body.Path,
		Referrer: body.Referrer,
		Bot:      redirects.LooksLikeBot(c.Get(fiber.HeaderUserAgent)),
	})
	return c.SendStatus(fiber.StatusNoContent)
}
