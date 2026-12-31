package metrics

import (
	"strconv"
	"time"

	"github.com/gofiber/fiber/v3"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/semconv/v1.37.0"
)

// HTTP measures each API request as the client sees it, so it stands outside every
// other middleware. Fiber answers a method it doesn't know before this one runs,
// which also keeps the method label to Fiber's own list.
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
	scheme := c.Protocol()
	if scheme != "https" {
		scheme = "http"
	}
	status := c.Response().StatusCode()
	attrs := []attribute.KeyValue{semconv.HTTPRequestMethodKey.String(c.Method()), semconv.URLScheme(scheme), semconv.HTTPResponseStatusCode(status)}
	if endpoint := c.Endpoint(); endpoint != nil {
		attrs = append(attrs, semconv.HTTPRoute(endpoint.Path))
	}
	if status >= 500 {
		attrs = append(attrs, semconv.ErrorTypeKey.String(strconv.Itoa(status)))
	}
	m.http.Record(c.Context(), elapsed.Seconds(), metric.WithAttributes(attrs...))
}
