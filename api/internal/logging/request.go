package logging

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
)

const requestIDHeader = "X-Request-Id"

const requestIDKey = "gocms.logging.request_id"

type cacheStateKey struct{}

// Path returns a request path fit for a log record. A preview share link's
// token is replaced: anyone who reads the logs could otherwise open the preview.
func Path(path string) string {
	if rest, ok := strings.CutPrefix(path, "/preview/"); ok && rest != "" {
		return "/preview/[redacted]/"
	}
	return path
}

// RequestLogger writes one structured record for each request it wraps.
func RequestLogger() fiber.Handler {
	return func(c fiber.Ctx) error {
		if c.Path() == "/healthz" || c.Path() == "/readyz" {
			return c.Next()
		}
		start := time.Now()
		requestID := EnsureRequestID(c)

		chainErr := c.Next()
		if chainErr != nil {
			if err := c.App().ErrorHandler(c, chainErr); err != nil {
				_ = c.SendStatus(fiber.StatusInternalServerError)
			}
		}

		status := c.Response().StatusCode()
		attrs := []any{
			"method", c.Method(),
			"path", Path(c.Path()),
		}
		if route := routePattern(c); route != "" {
			attrs = append(attrs, "route", route)
		}
		attrs = append(attrs,
			"status", status,
			"duration_ms", float64(time.Since(start))/float64(time.Millisecond),
			"bytes", responseBytes(c),
			"request_id", requestID,
		)
		if cache := CacheStatus(c); cache != "" {
			attrs = append(attrs, "cache", cache)
		}
		attrs = append(attrs,
			"client_ip", c.IP(),
			"user_agent", c.Get(fiber.HeaderUserAgent),
		)
		slog.Log(c.Context(), requestLevel(status), "request", attrs...)
		return nil
	}
}

// responseBytes is the buffered body length. Reading Body() on a response set
// with SetBodyStream* drains and closes the stream, so streams report -1.
func responseBytes(c fiber.Ctx) int {
	if c.Response().IsBodyStream() {
		return -1
	}
	return len(c.Response().Body())
}

// EnsureRequestID returns the request's correlation id and sets it on the response.
func EnsureRequestID(c fiber.Ctx) string {
	if id := fiber.Locals[string](c, requestIDKey); id != "" {
		return id
	}
	id := c.Get(requestIDHeader)
	if !safeRequestID(id) {
		id = uuid.NewString()
	}
	fiber.Locals[string](c, requestIDKey, id)
	c.SetContext(context.WithValue(c.Context(), requestIDCtxKey{}, id))
	c.Set(requestIDHeader, id)
	return id
}

type cacheStatus struct {
	name string
}

var cacheStatuses = map[string]*cacheStatus{
	"hit":    {"hit"},
	"miss":   {"miss"},
	"bypass": {"bypass"},
	"stale":  {"stale"},
}

// SetCacheStatus records how the front door answered a request.
func SetCacheStatus(c fiber.Ctx, status string) {
	fiber.Locals[*cacheStatus](c, cacheStateKey{}, cacheStatuses[status])
}

// CacheStatus returns how the front door answered a request, or empty before
// that is known.
func CacheStatus(c fiber.Ctx) string {
	if status := fiber.Locals[*cacheStatus](c, cacheStateKey{}); status != nil {
		return status.name
	}
	return ""
}

func requestLevel(status int) slog.Level {
	if status >= 500 {
		return slog.LevelError
	}
	if status >= 400 {
		return slog.LevelWarn
	}
	return slog.LevelInfo
}

func routePattern(c fiber.Ctx) string {
	// After Next, Endpoint is the cheap path when an endpoint ran and nil for
	// unmatched requests and all-middleware apps like the front door.
	if endpoint := c.Endpoint(); endpoint != nil {
		return endpoint.Path
	}
	return ""
}

func safeRequestID(id string) bool {
	if len(id) == 0 || len(id) > 64 {
		return false
	}
	for i := 0; i < len(id); i++ {
		b := id[i]
		if 'a' <= b && b <= 'z' || 'A' <= b && b <= 'Z' || '0' <= b && b <= '9' || b == '-' || b == '.' || b == '_' || b == '~' {
			continue
		}
		return false
	}
	return true
}
