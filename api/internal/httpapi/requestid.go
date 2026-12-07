package httpapi

import (
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
)

const requestIDLocalsKey = "httpapi.request_id"

func requestIDMiddleware(c fiber.Ctx) error {
	ensureRequestID(c)
	return c.Next()
}

func ensureRequestID(c fiber.Ctx) string {
	if id, ok := c.Locals(requestIDLocalsKey).(string); ok {
		return id
	}
	id := c.Get(fiber.HeaderXRequestID)
	if !validRequestID(id) {
		id = uuid.NewString()
	}
	c.Locals(requestIDLocalsKey, id)
	c.Set(fiber.HeaderXRequestID, id)
	return id
}

func validRequestID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for i := 0; i < len(id); i++ {
		b := id[i]
		switch {
		case b >= '0' && b <= '9', b >= 'a' && b <= 'z', b >= 'A' && b <= 'Z':
		case b == '!', b == '#', b == '$', b == '%', b == '&', b == '\'', b == '*', b == '+', b == '-', b == '.', b == '^', b == '_', b == '`', b == '|', b == '~':
		default:
			return false
		}
	}
	return true
}
