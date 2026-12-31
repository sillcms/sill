package sitecache

import (
	"testing"

	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func frontDoorRequestPoints(t *testing.T, reader *sdkmetric.ManualReader) int64 {
	t.Helper()
	var data metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &data); err != nil {
		t.Fatal(err)
	}
	for _, scope := range data.ScopeMetrics {
		for _, metric := range scope.Metrics {
			if metric.Name != "cms.frontdoor.requests" {
				continue
			}
			var total int64
			for _, point := range metric.Data.(metricdata.Sum[int64]).DataPoints {
				total += point.Value
			}
			return total
		}
	}
	return 0
}

func TestFrontDoorMetricsFollowTheExporterSwap(t *testing.T) {
	metrics, err := newFrontDoorMetrics(noop.NewMeterProvider(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	metrics.recordRequest("hit", "pages")

	firstReader := sdkmetric.NewManualReader()
	first := sdkmetric.NewMeterProvider(sdkmetric.WithReader(firstReader))
	if err := metrics.Rebind(first); err != nil {
		t.Fatalf("rebind first: %v", err)
	}
	if got := frontDoorRequestPoints(t, firstReader); got != 1 {
		t.Fatalf("first provider front-door requests = %d, want 1", got)
	}

	secondReader := sdkmetric.NewManualReader()
	second := sdkmetric.NewMeterProvider(sdkmetric.WithReader(secondReader))
	if err := metrics.Rebind(second); err != nil {
		t.Fatalf("rebind second: %v", err)
	}
	metrics.recordRequest("miss", "pages")
	if got := frontDoorRequestPoints(t, secondReader); got != 2 {
		t.Fatalf("second provider front-door requests = %d, want 2", got)
	}
	if err := metrics.Rebind(noop.NewMeterProvider()); err != nil {
		t.Fatalf("rebind off: %v", err)
	}
	metrics.recordRender(t.Context(), 0)
	if got := frontDoorRequestPoints(t, secondReader); got != 2 {
		t.Fatalf("second provider front-door requests after off = %d, want still 2", got)
	}
}

func TestFrontDoorMetricsUseTheSwapRegistrationWithoutDuplicatingCallbacks(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	followed := 0
	follow := func(rebind func(metric.MeterProvider) error) error {
		followed++
		if err := rebind(provider); err != nil {
			t.Errorf("rebind: %v", err)
		}
		return nil
	}
	metrics, err := newFrontDoorMetrics(provider, nil, follow)
	if err != nil {
		t.Fatal(err)
	}
	if followed != 1 {
		t.Fatalf("follow registrations = %d, want 1", followed)
	}
	metrics.recordRequest("hit", "pages")
	if got := frontDoorRequestPoints(t, reader); got != 1 {
		t.Fatalf("front-door requests = %d, want 1 without a duplicate callback", got)
	}
}
