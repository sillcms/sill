package httpapi

import (
	"net/url"
	"path"
	"strings"

	"github.com/gofiber/fiber/v3"
	"gocms/api/internal/netaccess"
	"gocms/api/internal/sitecache"
)

type networkRefusal struct{ address string }

func (e networkRefusal) Error() string { return "network not allowed" }

func networkPath(raw string) string {
	decoded, err := url.PathUnescape(raw)
	if err != nil {
		return strings.ToLower(raw)
	}
	return strings.ToLower(path.Clean("/" + decoded))
}

func networkCovered(method, raw string) bool {
	p := networkPath(raw)
	if method == fiber.MethodPost && fiber.RoutePatternMatch(p, "/api/v1/admin/integrations/email/webhooks/:provider") {
		return false
	}
	return p == "/api/v1/admin" || strings.HasPrefix(p, "/api/v1/admin/") || p == "/mcp" || p == "/oauth/authorize" || p == "/oauth/token"
}

func networkAccess(d Deps) fiber.Handler {
	return func(c fiber.Ctx) error {
		if d.NetworkAccess == nil || d.NetworkAccessOff || !networkCovered(c.Method(), c.Path()) {
			return c.Next()
		}
		rule, ready := d.NetworkAccess.Current()
		c.Set(fiber.HeaderCacheControl, "no-store")
		if !ready {
			return fiber.NewError(fiber.StatusServiceUnavailable, "network access is not ready")
		}
		address := sitecache.ClientIP(c, d.TrustedProxies)
		if rule.Mode != "on" || netaccess.Check(address, strings.HasPrefix(c.Get(fiber.HeaderAuthorization), "Bearer "), rule).Allowed {
			return c.Next()
		}
		if networkPath(c.Path()) == "/oauth/authorize" {
			c.Set(fiber.HeaderContentType, "text/html; charset=utf-8")
			return c.Status(fiber.StatusForbidden).SendString("<!doctype html><html lang=\"en\"><title>Network not allowed</title><h1>Network not allowed</h1><p>Connect to an allowed network to continue.</p></html>")
		}
		return networkRefusal{address: address}
	}
}
