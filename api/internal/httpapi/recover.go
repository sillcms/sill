package httpapi

import (
	"fmt"
	"log/slog"
	"runtime/debug"

	"github.com/gofiber/fiber/v3"
	recoverer "github.com/gofiber/fiber/v3/middleware/recover"
)

// recoverMiddleware turns a handler panic into a plain error so errorHandler
// answers a generic 500; the stack goes to the server log only.
func recoverMiddleware() fiber.Handler {
	return recoverer.New(recoverer.Config{
		EnableStackTrace: true,
		StackTraceHandler: func(c fiber.Ctx, r any) {
			slog.ErrorContext(c.Context(), "handler panic", "event", "request.panic", "method", c.Method(), "path", c.Path(), "panic", fmt.Sprint(r), "stack", string(debug.Stack()))
		},
		// %v does not wrap: a panicking *fiber.Error must not choose the status or message.
		PanicHandler: func(_ fiber.Ctx, r any) error { return fmt.Errorf("recovered panic: %v", r) },
	})
}
