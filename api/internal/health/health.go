// Package health answers readiness probes.
package health

import (
	"context"
	"time"

	"github.com/gofiber/fiber/v3"
)

// Check reports whether one dependency the server needs is available.
type Check func(ctx context.Context) error

// Ready answers whether the server is ready for traffic. A nil or failing
// check is unavailable; the response never carries the dependency's error.
func Ready(check Check) fiber.Handler {
	return func(c fiber.Ctx) error {
		c.Set(fiber.HeaderCacheControl, "no-store")
		if check == nil {
			return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{"status": "unavailable"})
		}
		ctx, cancel := context.WithTimeout(c.Context(), time.Second)
		defer cancel()
		if err := check(ctx); err != nil {
			return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{"status": "unavailable"})
		}
		return c.JSON(fiber.Map{"status": "ready"})
	}
}
