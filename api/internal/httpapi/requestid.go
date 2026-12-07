package httpapi

import (
	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/logging"
)

func requestIDMiddleware(c fiber.Ctx) error {
	ensureRequestID(c)
	return c.Next()
}

// The request log and the problem response must report the same id.
func ensureRequestID(c fiber.Ctx) string { return logging.EnsureRequestID(c) }
