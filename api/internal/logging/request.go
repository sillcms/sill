package logging

import (
	"context"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
)

const requestIDHeader = "X-Request-Id"

const requestIDKey = "gocms.logging.request_id"

const slowRequestDuration = time.Second

var requestNow = time.Now

type cacheStateKey struct{}

// RequestLog chooses which requests write a log record.
type RequestLog int

const (
	RequestLogNone RequestLog = iota
	RequestLogAll
	RequestLogProblems
)

// Path returns a request path fit for a log record. A preview share link's
// token is replaced, however the path is spelled: anyone who reads the logs could
// otherwise open the preview.
func Path(path string) string {
	if entersPreview(plainPath(path)) {
		return "/preview/[redacted]/"
	}
	return path
}

// entersPreview reports whether anything follows a first segment "preview" in
// path. In a path with a ".." segment it may follow any "preview" segment: the
// site counts empty segments when it resolves "..", and redirects to a path with
// its slashes joined, so what a ".." takes back cannot be told from the path
// alone.
func entersPreview(path string) bool {
	segments := strings.Split(path, "/")
	dotDot := slices.Contains(segments, "..")
	first, preview := true, false
	for _, segment := range segments {
		switch {
		case segment == "" || segment == "." || segment == "..":
		case preview:
			return true
		default:
			preview = segment == "preview" && (first || dotDot)
			first = false
		}
	}
	return false
}

// plainPath returns path in small letters without escapes. It decodes an escape
// that another one was hiding too, so it can read more than the site does, which
// costs a log record nothing.
func plainPath(path string) string {
	if strings.ContainsAny(path, "%\\") {
		plain := make([]byte, 0, len(path))
		for i := range len(path) {
			plain = append(plain, path[i])
			for n := len(plain) - 3; n >= 0 && plain[n] == '%'; n = len(plain) - 3 {
				value, err := strconv.ParseUint(string(plain[n+1:]), 16, 8)
				if err != nil {
					break
				}
				plain = append(plain[:n], byte(value))
			}
		}
		// The renderer reads a backslash as a slash and drops tabs and line breaks.
		path = strings.NewReplacer("\\", "/", "\t", "", "\n", "", "\r", "").Replace(string(plain))
	}
	return strings.ToLower(path)
}

// RequestLogger writes the structured records mode chooses for the requests it wraps.
func RequestLogger(mode RequestLog) fiber.Handler {
	return func(c fiber.Ctx) error {
		if c.Path() == "/healthz" || c.Path() == "/readyz" {
			return c.Next()
		}
		start := requestNow()
		requestID := EnsureRequestID(c)

		chainErr := c.Next()
		if chainErr != nil {
			if err := c.App().ErrorHandler(c, chainErr); err != nil {
				_ = c.SendStatus(fiber.StatusInternalServerError)
			}
		}

		writeRequestRecord(c, mode, requestID, requestNow().Sub(start))
		return nil
	}
}

func writeRequestRecord(c fiber.Ctx, mode RequestLog, requestID string, duration time.Duration) {
	status := c.Response().StatusCode()
	if mode == RequestLogNone || mode == RequestLogProblems && status < 400 && (duration < slowRequestDuration || eventStream(c)) {
		return
	}
	attrs := []any{
		"method", c.Method(),
		"path", Path(c.Path()),
	}
	if route := routePattern(c); route != "" {
		attrs = append(attrs, "route", route)
	}
	attrs = append(attrs,
		"status", status,
		"duration_ms", float64(duration)/float64(time.Millisecond),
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
}

// responseBytes is the buffered body length. Reading Body() on a response set
// with SetBodyStream* drains and closes the stream, so streams report -1.
func eventStream(c fiber.Ctx) bool {
	mediaType, _, _ := strings.Cut(string(c.Response().Header.ContentType()), ";")
	return strings.EqualFold(strings.TrimSpace(mediaType), "text/event-stream")
}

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
