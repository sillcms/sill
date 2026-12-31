package metrics_test

import (
	"testing"

	"go.opentelemetry.io/otel/metric/noop"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"gocms/api/internal/metrics"
)

func collectMailTotal(t *testing.T, reader *sdkmetric.ManualReader) int64 {
	t.Helper()
	var data metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &data); err != nil {
		t.Fatal(err)
	}
	for _, scope := range data.ScopeMetrics {
		for _, metric := range scope.Metrics {
			if metric.Name != "cms.mail.messages" {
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

func TestInstrumentsFollowTheExporterSwap(t *testing.T) {
	instruments, err := metrics.New(noop.NewMeterProvider())
	if err != nil {
		t.Fatal(err)
	}
	if instruments == nil {
		t.Fatal("a no-op provider made no instruments")
	}
	instruments.Mail(t.Context(), "sent")

	firstReader := sdkmetric.NewManualReader()
	first := sdkmetric.NewMeterProvider(sdkmetric.WithReader(firstReader))
	if err := instruments.Rebind(first); err != nil {
		t.Fatalf("rebind first: %v", err)
	}
	instruments.Mail(t.Context(), "sent")
	if got := collectMailTotal(t, firstReader); got != 1 {
		t.Fatalf("first provider mail total = %d, want 1", got)
	}

	secondReader := sdkmetric.NewManualReader()
	second := sdkmetric.NewMeterProvider(sdkmetric.WithReader(secondReader))
	if err := instruments.Rebind(second); err != nil {
		t.Fatalf("rebind second: %v", err)
	}
	instruments.Mail(t.Context(), "sent")
	if got := collectMailTotal(t, secondReader); got != 1 {
		t.Fatalf("second provider mail total = %d, want 1", got)
	}
	if got := collectMailTotal(t, firstReader); got != 1 {
		t.Fatalf("first provider mail total after the swap = %d, want still 1", got)
	}

	if err := instruments.Rebind(noop.NewMeterProvider()); err != nil {
		t.Fatalf("rebind off: %v", err)
	}
	instruments.Mail(t.Context(), "sent")
	if got := collectMailTotal(t, secondReader); got != 1 {
		t.Fatalf("second provider mail total after off = %d, want still 1", got)
	}
}
