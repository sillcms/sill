package sitecache

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func newMetricsProvider(t *testing.T) (*sdkmetric.ManualReader, *sdkmetric.MeterProvider) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() {
		if err := provider.Shutdown(context.Background()); err != nil {
			t.Errorf("shutdown meter provider: %v", err)
		}
	})
	return reader, provider
}

func collectMetrics(t *testing.T, reader *sdkmetric.ManualReader) metricdata.ResourceMetrics {
	t.Helper()
	var collected metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &collected); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	return collected
}

func findMetric(t *testing.T, collected metricdata.ResourceMetrics, name string) metricdata.Metrics {
	t.Helper()
	for _, scope := range collected.ScopeMetrics {
		for _, metric := range scope.Metrics {
			if metric.Name == name {
				return metric
			}
		}
	}
	t.Fatalf("metric %q missing from %+v", name, collected)
	return metricdata.Metrics{}
}

func counterValue(t *testing.T, collected metricdata.ResourceMetrics, status, lane string) int64 {
	t.Helper()
	metric := findMetric(t, collected, "cms.frontdoor.requests")
	sum, ok := metric.Data.(metricdata.Sum[int64])
	if !ok {
		t.Fatalf("cms.frontdoor.requests data = %T, want Sum[int64]", metric.Data)
	}
	for _, point := range sum.DataPoints {
		gotStatus, okStatus := point.Attributes.Value("cache_status")
		gotLane, okLane := point.Attributes.Value("lane")
		if okStatus && okLane && gotStatus.AsString() == status && gotLane.AsString() == lane {
			return point.Value
		}
	}
	return 0
}

// countedRequests is counterValue, and 0 before any request was counted.
func countedRequests(t *testing.T, collected metricdata.ResourceMetrics, status, lane string) int64 {
	t.Helper()
	for _, scope := range collected.ScopeMetrics {
		for _, metric := range scope.Metrics {
			if metric.Name == "cms.frontdoor.requests" {
				return counterValue(t, collected, status, lane)
			}
		}
	}
	return 0
}

func TestFrontDoorMetricsRecordHitMissAndRenderTime(t *testing.T) {
	reader, provider := newMetricsProvider(t)
	var renders atomic.Int64
	server := httptest.NewServer(htmlOrigin(&renders, "entry:metrics"))
	t.Cleanup(server.Close)
	app, err := NewApp(Config{
		Origin:        server.URL,
		Cache:         NewMemoryStore(1 << 20),
		Timeout:       time.Second,
		MeterProvider: provider,
	})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}

	for i := 0; i < 2; i++ {
		status, _, _ := request(t, app, http.MethodGet, "/metrics-page/", nil)
		if status != http.StatusOK {
			t.Fatalf("request %d status = %d, want 200", i, status)
		}
	}
	collected := collectMetrics(t, reader)
	if got := counterValue(t, collected, "miss", "pages"); got != 1 {
		t.Fatalf("page miss count = %d, want 1", got)
	}
	if got := counterValue(t, collected, "hit", "pages"); got != 1 {
		t.Fatalf("page hit count = %d, want 1", got)
	}

	metric := findMetric(t, collected, "cms.frontdoor.render.duration")
	histogram, ok := metric.Data.(metricdata.Histogram[float64])
	if !ok {
		t.Fatalf("render duration data = %T, want Histogram[float64]", metric.Data)
	}
	if len(histogram.DataPoints) != 1 || histogram.DataPoints[0].Count != 1 {
		t.Fatalf("render duration points = %+v, want one recording", histogram.DataPoints)
	}
	if histogram.DataPoints[0].Sum <= 0 {
		t.Fatalf("render duration sum = %v, want positive", histogram.DataPoints[0].Sum)
	}
}

func TestFrontDoorMetricsLaneLabels(t *testing.T) {
	reader, provider := newMetricsProvider(t)
	var hits atomic.Int64
	var sawCredentials atomic.Bool
	app, _ := newPublicAPITestDoor(t, publicAPIUpstream(&hits, &sawCredentials), func(cfg *Config) {
		cfg.MeterProvider = provider
	})

	for _, path := range []string{
		"/api/public/v1/entries?lang=en&type=post",
		"/api/public/v1/entries?lang=en&type=post",
		"/api/public/v1/search?q=hello&lang=en",
		"/api/public/v1/search?q=hello&lang=en",
	} {
		status, _, body := request(t, app, http.MethodGet, path, nil)
		if status != http.StatusOK {
			t.Fatalf("%s = %d %s, want 200", path, status, body)
		}
	}
	collected := collectMetrics(t, reader)
	for _, test := range []struct {
		status string
		lane   string
	}{
		{"miss", "queries"},
		{"hit", "queries"},
		{"miss", "searches"},
		{"hit", "searches"},
	} {
		if got := counterValue(t, collected, test.status, test.lane); got != 1 {
			t.Errorf("%s/%s count = %d, want 1", test.status, test.lane, got)
		}
	}
}

func TestReadyzBypassesFrontDoorCache(t *testing.T) {
	var renders atomic.Int64
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		renders.Add(1)
		w.Header().Set("Content-Type", "text/html")
		w.Header().Set("X-Cache-Tags", "entry:readyz")
		_, _ = fmt.Fprint(w, "origin readyz")
	})
	server := httptest.NewServer(origin)
	t.Cleanup(server.Close)
	cache := NewMemoryStore(1 << 20)
	app, err := NewApp(Config{
		Origin: server.URL,
		Cache:  cache,
		ReadyCheck: func(context.Context) error {
			return nil
		},
		Timeout: time.Second,
	})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}

	for i := 0; i < 2; i++ {
		status, header, body := request(t, app, http.MethodGet, "/readyz", nil)
		if status != http.StatusOK || string(body) != "{\"status\":\"ready\"}" {
			t.Fatalf("readyz %d = %d %q, want ready JSON", i, status, body)
		}
		if got := header.Get("Cache-Control"); got != "no-store" {
			t.Fatalf("Cache-Control = %q, want no-store", got)
		}
	}
	if got := renders.Load(); got != 0 {
		t.Fatalf("origin renders = %d, want readiness answered without the origin", got)
	}
	if _, ok, _ := cache.Get(context.Background(), "/readyz"); ok {
		t.Fatal("/readyz was stored in the page cache")
	}
}

func TestFrontDoorLane(t *testing.T) {
	tests := []struct {
		path string
		want string
	}{
		{"/about/", "pages"},
		{"/api/public/v1/entries", "queries"},
		{"/api/public/v1/search", "searches"},
		{"/_image/", "queries"},
		{"/media/a.png", ""},
		{"/readyz", ""},
	}
	for _, test := range tests {
		if got := frontDoorLane(test.path); got != test.want {
			t.Errorf("frontDoorLane(%q) = %q, want %q", test.path, got, test.want)
		}
	}
}

// Each group below asks for an address the front door serves under another
// spelling than its usual one.
func TestFrontDoorCountsAPageUnderEverySpelling(t *testing.T) {
	checkLane(t, "pages", "/%61bout/", "/x/%2E%2E/about/")
}

func TestFrontDoorCountsTheAPIUnderEverySpelling(t *testing.T) {
	checkLane(t, "queries", "/api/%70ublic/v1/entries?lang=en&type=post", "/%61pi/public/v1/entries?lang=en&type=post", "/API/public/v1/entries?lang=en&type=post")
}

func TestFrontDoorCountsImagesUnderEverySpelling(t *testing.T) {
	checkLane(t, "queries", "/_%69mage/?href=x", "/%5Fimage/?href=x")
}

func TestFrontDoorCountsNoMediaUnderEverySpelling(t *testing.T) {
	checkLane(t, "", "/%6Dedia/a.png", "/MEDIA/a.png")
}

// checkLane asks a front door for each path and checks that the request was
// counted in the group want and no other, or in none when want is "".
func checkLane(t *testing.T, want string, paths ...string) {
	t.Helper()
	for _, path := range paths {
		reader, provider := newMetricsProvider(t)
		var hits atomic.Int64
		var sawCredentials atomic.Bool
		app, _ := newPublicAPITestDoor(t, publicAPIUpstream(&hits, &sawCredentials), func(cfg *Config) {
			cfg.MeterProvider = provider
			cfg.Media = &fakeMediaDriver{body: []byte("a")}
		})
		request(t, app, http.MethodGet, path, nil)
		got := map[string]int64{}
		for _, lane := range requestMetricLanes {
			for _, status := range requestMetricStatuses {
				if n := countedRequests(t, collectMetrics(t, reader), status, lane); n != 0 {
					got[lane] += n
				}
			}
		}
		wanted := map[string]int64{}
		if want != "" {
			wanted[want] = 1
		}
		if !maps.Equal(got, wanted) {
			t.Errorf("%s was counted as %v, want %v", path, got, wanted)
		}
	}
}
