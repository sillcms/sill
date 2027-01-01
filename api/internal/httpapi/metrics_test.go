package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"gocms/api/internal/logging"
	"gocms/api/internal/metrics"
)

func TestRequestMetrics(t *testing.T) {
	for _, tc := range []struct {
		name, method, path, route string
		status                    int
		body                      string
	}{
		{"id", "GET", "/metric-items/123", "/metric-items/:id", 200, ""},
		{"unknown path", "GET", "/not-a-route", "", 404, ""},
		{"client error", "GET", "/metric-client", "/metric-client", 422, ""},
		{"server error", "GET", "/metric-server", "/metric-server", 500, ""},
		{"panic", "GET", "/metric-panic", "/metric-panic", 500, ""},
		{"large body", "POST", "/metric-items/123", "", 413, strings.Repeat("x", MaxRequestBody+1)},
		{"health", "GET", "/healthz", "", 200, ""},
		{"stream", "GET", "/metric-stream", "/metric-stream", 200, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reader := sdkmetric.NewManualReader()
			provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
			t.Cleanup(func() {
				if err := provider.Shutdown(context.Background()); err != nil {
					t.Error(err)
				}
			})
			instruments, err := metrics.New(provider)
			if err != nil {
				t.Fatal(err)
			}
			app := New(Deps{Metrics: instruments})
			app.Get("/metric-items/:id", func(c fiber.Ctx) error { return c.SendString("ok") })
			app.Get("/metric-client", func(c fiber.Ctx) error { return fiber.NewError(422) })
			app.Get("/metric-server", func(c fiber.Ctx) error { return errors.New("secret cause") })
			app.Get("/metric-panic", func(c fiber.Ctx) error { panic("handler panic") })
			app.Get("/metric-stream", func(c fiber.Ctx) error { return c.SendStream(strings.NewReader("stream intact")) })
			resp, err := app.Test(httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body)))
			if err != nil {
				t.Fatal(err)
			}
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatal(err)
			}
			if err := resp.Body.Close(); err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode != tc.status {
				t.Fatalf("status = %d, want %d", resp.StatusCode, tc.status)
			}
			if tc.name == "stream" && string(body) != "stream intact" {
				t.Fatalf("stream = %q", body)
			}
			var data metricdata.ResourceMetrics
			if err := reader.Collect(t.Context(), &data); err != nil {
				t.Fatal(err)
			}
			var count uint64
			for _, scope := range data.ScopeMetrics {
				for _, m := range scope.Metrics {
					if m.Name != "http.server.request.duration" {
						continue
					}
					if m.Unit != "s" {
						t.Errorf("unit = %q", m.Unit)
					}
					for _, point := range m.Data.(metricdata.Histogram[float64]).DataPoints {
						labels := []attribute.KeyValue{attribute.String("http.request.method", tc.method), attribute.Int("http.response.status_code", tc.status), attribute.String("url.scheme", "http")}
						if tc.route != "" {
							labels = append(labels, attribute.String("http.route", tc.route))
						}
						if tc.status >= 500 {
							labels = append(labels, attribute.String("error.type", strconv.Itoa(tc.status)))
						}
						want := attribute.NewSet(labels...)
						if !point.Attributes.Equals(&want) {
							t.Errorf("labels = %v, want %v", point.Attributes, want)
						}
						if !reflect.DeepEqual(point.Bounds, []float64{.005, .01, .025, .05, .075, .1, .25, .5, .75, 1, 2.5, 5, 7.5, 10}) {
							t.Errorf("bounds = %v", point.Bounds)
						}
						count += point.Count
					}
				}
			}
			want := uint64(1)
			if tc.name == "health" {
				want = 0
			}
			if count != want {
				t.Errorf("count = %d, want %d", count, want)
			}
		})
	}
}

func TestMetricsPreserveRequestLogs(t *testing.T) {
	run := func(enabled bool) []map[string]any {
		t.Helper()
		var logs bytes.Buffer
		previous := slog.Default()
		slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
		defer slog.SetDefault(previous)
		var instruments *metrics.Instruments
		if enabled {
			provider := sdkmetric.NewMeterProvider()
			defer func() {
				if err := provider.Shutdown(t.Context()); err != nil {
					t.Error(err)
				}
			}()
			var err error
			instruments, err = metrics.New(provider)
			if err != nil {
				t.Fatal(err)
			}
		}
		app := New(Deps{Metrics: instruments, LogRequests: logging.RequestLogAll})
		app.Get("/metric-items/:id", func(c fiber.Ctx) error { return c.SendString("ok") })
		app.Get("/metric-client", func(c fiber.Ctx) error { return fiber.NewError(422) })
		app.Get("/metric-server", func(c fiber.Ctx) error { return errors.New("secret cause") })
		for _, request := range []struct{ method, path, body string }{
			{"GET", "/metric-items/123", ""}, {"GET", "/not-a-route", ""}, {"BREW", "/metric-items/123", ""},
			{"GET", "/metric-client", ""}, {"GET", "/metric-server", ""},
			{"POST", "/metric-items/123", strings.Repeat("x", MaxRequestBody+1)}, {"GET", "/healthz", ""},
		} {
			req := httptest.NewRequest(request.method, request.path, strings.NewReader(request.body))
			req.Header.Set("X-Request-Id", "metrics-log-test")
			resp, err := app.Test(req)
			if err != nil {
				t.Fatal(err)
			}
			if err := resp.Body.Close(); err != nil {
				t.Fatal(err)
			}
		}
		var records []map[string]any
		decoder := json.NewDecoder(&logs)
		for decoder.More() {
			var record map[string]any
			if err := decoder.Decode(&record); err != nil {
				t.Fatal(err)
			}
			delete(record, "time")
			delete(record, "duration_ms")
			records = append(records, record)
		}
		return records
	}
	before, after := run(false), run(true)
	if len(before) != 5 {
		t.Fatalf("baseline records = %d, want four request logs and one server error", len(before))
	}
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("logs changed: before %v, after %v", before, after)
	}
}
