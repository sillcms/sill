package deploy_test

import (
	"context"
	"errors"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"gocms/api/internal/deploy"
	"gocms/api/internal/metrics"
	"gocms/api/internal/testdb"
	"testing"
)

func deployMetrics(t *testing.T) (*metrics.Instruments, *sdkmetric.ManualReader) {
	t.Helper()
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
	return instruments, reader
}

func checkDeployMetric(t *testing.T, reader *sdkmetric.ManualReader, name, result string, want int64) {
	t.Helper()
	var data metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &data); err != nil {
		t.Fatal(err)
	}
	var count int64
	for _, scope := range data.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != name {
				continue
			}
			for _, point := range m.Data.(metricdata.Sum[int64]).DataPoints {
				labels := attribute.NewSet(attribute.String("result", result))
				if !point.Attributes.Equals(&labels) {
					t.Errorf("labels = %v, want %v", point.Attributes, labels)
				}
				count += point.Value
			}
		}
	}
	if count != want {
		t.Errorf("%s count = %d, want %d", name, count, want)
	}
}

func TestPublishMetrics(t *testing.T) {
	for _, result := range []string{"succeeded", "failed"} {
		t.Run(result, func(t *testing.T) {
			pool := testdb.Open(t)
			instruments, reader := deployMetrics(t)
			var cause error
			if result == "failed" {
				cause = errors.New("publisher unavailable")
			}
			worker := deploy.NewWorker(pool, deploy.Settings{}, deploy.PublisherFunc(func(context.Context, deploy.PublishEvent) error { return cause })).WithMetrics(instruments)
			if err := worker.Work(t.Context(), staticJob("manual")); !errors.Is(err, cause) {
				t.Fatalf("Work = %v, want %v", err, cause)
			}
			checkDeployMetric(t, reader, "cms.publish.runs", result, 1)
		})
	}
}
