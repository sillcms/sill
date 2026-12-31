package metrics_test

import (
	"errors"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v3"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestRequestSchemeFollowsTheTrustedProxy(t *testing.T) {
	for trusted, want := range map[bool]string{true: "https", false: "http"} {
		instruments, reader := metricReader(t)
		app := fiber.New(fiber.Config{TrustProxy: trusted, TrustProxyConfig: fiber.TrustProxyConfig{Proxies: []string{"0.0.0.0"}}})
		app.Use(instruments.HTTP())
		app.Get("/", func(c fiber.Ctx) error { return c.SendString("ok") })
		req := httptest.NewRequest("GET", "/", nil)
		req.Header.Set("X-Forwarded-Proto", "https")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		if err := resp.Body.Close(); err != nil {
			t.Fatal(err)
		}
		var data metricdata.ResourceMetrics
		if err := reader.Collect(t.Context(), &data); err != nil {
			t.Fatal(err)
		}
		point := data.ScopeMetrics[0].Metrics[0].Data.(metricdata.Histogram[float64]).DataPoints[0]
		if got, _ := point.Attributes.Value("url.scheme"); got.AsString() != want {
			t.Errorf("trusted proxy %v: url.scheme = %q, want %q", trusted, got.AsString(), want)
		}
	}
}

func TestRequestWithAFailingErrorHandlerCountsAs500(t *testing.T) {
	instruments, reader := metricReader(t)
	calls := 0
	app := fiber.New(fiber.Config{ErrorHandler: func(fiber.Ctx, error) error {
		calls++
		return errors.New("no answer")
	}})
	app.Use(instruments.HTTP())
	resp, err := app.Test(httptest.NewRequest("GET", "/", nil))
	if err != nil {
		t.Fatal(err)
	}
	if err := resp.Body.Close(); err != nil {
		t.Fatal(err)
	}
	var data metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &data); err != nil {
		t.Fatal(err)
	}
	if len(data.ScopeMetrics) != 1 || resp.StatusCode != 500 || calls != 1 {
		t.Fatalf("measured scopes %d, status %d, error handler calls %d, want 1, 500, 1", len(data.ScopeMetrics), resp.StatusCode, calls)
	}
	point := data.ScopeMetrics[0].Metrics[0].Data.(metricdata.Histogram[float64]).DataPoints[0]
	if got, _ := point.Attributes.Value("http.response.status_code"); got.AsInt64() != 500 {
		t.Errorf("status label = %d, want 500", got.AsInt64())
	}
}
