package metrics

import (
	"slices"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/valyala/fasthttp"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/semconv/v1.37.0"
)

func (m *Instruments) HTTP() fiber.Handler {
	return func(c fiber.Ctx) error {
		if c.Path() == "/healthz" || c.Path() == "/readyz" {
			return c.Next()
		}
		start := time.Now()
		if err := c.Next(); err != nil {
			if err := c.App().ErrorHandler(c, err); err != nil {
				return err
			}
		}
		m.recordHTTP(c, time.Since(start))
		return nil
	}
}

func (m *Instruments) recordHTTP(c fiber.Ctx, elapsed time.Duration) {
	method := c.Method()
	switch method {
	case "GET", "HEAD", "POST", "PUT", "DELETE", "CONNECT", "OPTIONS", "TRACE", "PATCH", "QUERY":
	default:
		method = "_OTHER"
	}
	scheme := c.Protocol()
	if scheme != "https" {
		scheme = "http"
	}
	status := c.Response().StatusCode()
	attrs := []attribute.KeyValue{semconv.HTTPRequestMethodKey.String(method), semconv.URLScheme(scheme), semconv.HTTPResponseStatusCode(status)}
	if endpoint := c.Endpoint(); endpoint != nil {
		attrs = append(attrs, semconv.HTTPRoute(endpoint.Path))
	}
	if status >= 500 {
		attrs = append(attrs, semconv.ErrorTypeKey.String(strconv.Itoa(status)))
	}
	m.http.Record(c.Context(), elapsed.Seconds(), metric.WithAttributes(attrs...))
}

// UnknownMethods measures the 501 responses Fiber sends before its middleware.
// https://github.com/gofiber/fiber/blob/v3.7.0/router.go#L1017
func (m *Instruments) UnknownMethods(app *fiber.App) {
	next := app.Server().Handler
	methods := app.Config().RequestMethods
	app.Server().Handler = func(ctx *fasthttp.RequestCtx) {
		if slices.Contains(methods, string(ctx.Method())) {
			next(ctx)
			return
		}
		start := time.Now()
		next(ctx)
		c := app.AcquireCtx(ctx)
		defer app.ReleaseCtx(c)
		if c.Path() != "/healthz" && c.Path() != "/readyz" {
			m.recordHTTP(c, time.Since(start))
		}
	}
}
