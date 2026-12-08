package sitecache

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
)

func BenchmarkFrontDoorCacheHit(b *testing.B) {
	benchmarkFrontDoorCacheHit(b, nil)
}

func BenchmarkFrontDoorCacheHitMetrics(b *testing.B) {
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(sdkmetric.NewManualReader()))
	b.Cleanup(func() {
		if err := provider.Shutdown(context.Background()); err != nil {
			b.Errorf("shutdown meter provider: %v", err)
		}
	})
	benchmarkFrontDoorCacheHit(b, provider)
}

func benchmarkFrontDoorCacheHit(b *testing.B, provider metric.MeterProvider) {
	var renders atomic.Int64
	server := httptest.NewServer(htmlOrigin(&renders, "entry:bench"))
	defer server.Close()
	app, err := NewApp(Config{
		Origin:        server.URL,
		Cache:         NewMemoryStore(1 << 20),
		Timeout:       time.Second,
		MeterProvider: provider,
	})
	if err != nil {
		b.Fatalf("NewApp: %v", err)
	}
	warm, err := app.Test(httptest.NewRequest(http.MethodGet, "/bench/", nil))
	if err != nil {
		b.Fatalf("warm cache: %v", err)
	}
	_, _ = io.Copy(io.Discard, warm.Body)
	_ = warm.Body.Close()
	if warm.StatusCode != http.StatusOK {
		b.Fatalf("warm status = %d, want 200", warm.StatusCode)
	}

	b.ReportAllocs()
	for b.Loop() {
		resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/bench/", nil))
		if err != nil {
			b.Fatalf("request: %v", err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			b.Fatalf("status = %d, want 200", resp.StatusCode)
		}
	}
	if renders.Load() != 1 {
		b.Fatalf("origin renders = %d, want 1 (the benchmark must measure cache hits)", renders.Load())
	}
}
