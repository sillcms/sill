package httpapi

import (
	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/idempotency"
)

type idempotentRoute struct {
	method string
	path   string
}

// noReplayCreateRoutes lists create routes whose successful response carries a
// one-time secret and therefore must not be stored for replay.
var noReplayCreateRoutes = map[idempotentRoute]struct{}{
	{method: fiber.MethodPost, path: "/api/v1/admin/media/uploads"}:              {},
	{method: fiber.MethodPost, path: "/api/v1/admin/tokens"}:                     {},
	{method: fiber.MethodPost, path: "/api/v1/admin/tokens/:id/rotate"}:          {},
	{method: fiber.MethodPost, path: "/api/v1/admin/entries/:id/preview-links"}:  {},
	{method: fiber.MethodPost, path: "/api/v1/admin/releases/:id/preview"}:       {},
	{method: fiber.MethodPost, path: "/api/v1/admin/webhooks"}:                   {},
	{method: fiber.MethodPost, path: "/api/v1/admin/webhooks/:id/rotate-secret"}: {},
}

func noReplayCreateRoute(method, path string) bool {
	_, ok := noReplayCreateRoutes[idempotentRoute{method: method, path: path}]
	return ok
}

func idempotentCreate(d Deps) fiber.Handler {
	return idempotency.Middleware(idempotency.NewStore(d.Pool), noReplayCreateRoute)
}
