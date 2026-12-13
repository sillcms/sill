package sitecache

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"runtime/debug"

	"github.com/gofiber/fiber/v3"
	recoverer "github.com/gofiber/fiber/v3/middleware/recover"

	"gocms/api/internal/logging"
)

// recoverMiddleware turns a handler panic into a plain error answered by
// errorHandler; the stack goes to the server log only.
func recoverMiddleware() fiber.Handler {
	return recoverer.New(recoverer.Config{
		EnableStackTrace: true,
		StackTraceHandler: func(c fiber.Ctx, r any) {
			slog.ErrorContext(requestContext(c), "handler panic", "event", "request.panic", "method", c.Method(), "path", logging.Path(c.Path()), "panic", fmt.Sprint(r), "stack", string(debug.Stack()))
		},
		// %v does not wrap: a panicking *fiber.Error must not choose the status or message.
		PanicHandler: func(_ fiber.Ctx, r any) error { return fmt.Errorf("recovered panic: %v", r) },
	})
}

// errorHandler answers with the status text only. Fiber's default handler
// sends err.Error() to the visitor.
func errorHandler(c fiber.Ctx, err error) error {
	status := fiber.StatusInternalServerError
	var fe *fiber.Error
	if errors.As(err, &fe) {
		status = fe.Code
	} else {
		slog.ErrorContext(requestContext(c), "request failed", "event", "request.failed", "method", c.Method(), "path", logging.Path(c.Path()), "err", err)
	}
	c.Set(fiber.HeaderContentType, "text/plain; charset=utf-8")
	return c.Status(status).SendString(http.StatusText(status) + "\n")
}
