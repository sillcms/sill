package metrics

import (
	"github.com/gofiber/fiber/v3"
	"github.com/valyala/fasthttp"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"slices"
	"strconv"
	"time"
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
		m.RecordHTTP(c, time.Since(start))
		return nil
	}
}

func (m *Instruments) RecordHTTP(c fiber.Ctx, elapsed time.Duration) {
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
	attrs := []attribute.KeyValue{attribute.String("http.request.method", method), attribute.String("url.scheme", scheme), attribute.Int("http.response.status_code", status)}
	if endpoint := c.Endpoint(); endpoint != nil {
		attrs = append(attrs, attribute.String("http.route", endpoint.Path))
	}
	if status >= 500 {
		attrs = append(attrs, attribute.String("error.type", strconv.Itoa(status)))
	}
	m.http.Record(c.Context(), elapsed.Seconds(), metric.WithAttributes(attrs...))
}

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
			m.RecordHTTP(c, time.Since(start))
		}
	}
}
