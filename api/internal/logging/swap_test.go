package logging

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.opentelemetry.io/otel/metric"
	collogpb "go.opentelemetry.io/proto/slim/otlp/collector/logs/v1"
	colmetricpb "go.opentelemetry.io/proto/slim/otlp/collector/metrics/v1"
	metricspb "go.opentelemetry.io/proto/slim/otlp/metrics/v1"
	"google.golang.org/protobuf/proto"
)

type otlLogRequest struct {
	path    string
	header  string
	bodies  []string
	records int
}

type otlLogReceiver struct {
	mu       sync.Mutex
	requests []otlLogRequest
}

func (r *otlLogReceiver) serve(w http.ResponseWriter, req *http.Request) {
	body, err := io.ReadAll(req.Body)
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	var export collogpb.ExportLogsServiceRequest
	if err := proto.Unmarshal(body, &export); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	entry := otlLogRequest{path: req.URL.Path, header: req.Header.Get("x-api-key")}
	for _, resource := range export.ResourceLogs {
		for _, scope := range resource.ScopeLogs {
			for _, record := range scope.LogRecords {
				entry.records++
				entry.bodies = append(entry.bodies, record.Body.GetStringValue())
			}
		}
	}
	r.mu.Lock()
	r.requests = append(r.requests, entry)
	r.mu.Unlock()
	w.Header().Set("Content-Type", "application/x-protobuf")
	w.WriteHeader(http.StatusOK)
}

func (r *otlLogReceiver) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.requests)
}

func (r *otlLogReceiver) last() otlLogRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.requests[len(r.requests)-1]
}

func waitForLogRequests(t *testing.T, receiver *otlLogReceiver, count int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if receiver.count() >= count {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("got %d log requests, want %d", receiver.count(), count)
}

func swapTestSetup(t *testing.T) (func(context.Context) error, *Monitor) {
	t.Helper()
	t.Setenv("LOG_FORMAT", "json")
	t.Setenv("LOG_LEVEL", "")
	t.Setenv("OTEL_SERVICE_NAME", "")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_LOGS_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_METRICS_ENDPOINT", "")
	shutdown, monitor, err := setup(Config{}, &bytes.Buffer{})
	if err != nil {
		t.Fatalf("setup: %v", err)
	}
	return shutdown, monitor
}

func TestSwapSendsLogsAndTurnsThemOff(t *testing.T) {
	receiver := &otlLogReceiver{}
	collector := httptest.NewServer(http.HandlerFunc(receiver.serve))
	defer collector.Close()
	shutdown, monitor := swapTestSetup(t)
	defer func() { _ = shutdown(context.Background()) }()

	slog.Info("before connection")
	time.Sleep(50 * time.Millisecond)
	if got := receiver.count(); got != 0 {
		t.Fatalf("got %d requests before a connection", got)
	}

	if err := monitor.Swap(context.Background(), &ExporterConfig{
		Address: collector.URL, HeaderName: "x-api-key", Key: Secret("swap-key-marker"),
		Logs: true, Metrics: false, Transport: collector.Client().Transport,
	}); err != nil {
		t.Fatalf("swap on: %v", err)
	}
	slog.Info("after connection")
	waitForLogRequests(t, receiver, 1)
	request := receiver.last()
	if request.path != "/v1/logs" {
		t.Fatalf("OTLP path = %q, want /v1/logs", request.path)
	}
	if request.header != "swap-key-marker" {
		t.Fatalf("key header = %q", request.header)
	}
	if request.records == 0 {
		t.Fatal("the export holds no log records")
	}
	joined := strings.Join(request.bodies, "\n")
	if !strings.Contains(joined, "after connection") || strings.Contains(joined, "before connection") {
		t.Fatalf("exported bodies = %q", joined)
	}
	status := monitor.Status()
	if !status.Logs.On || status.Metrics.On {
		t.Fatalf("status after logs-only swap = %+v", status)
	}

	if err := monitor.Swap(context.Background(), nil); err != nil {
		t.Fatalf("swap off: %v", err)
	}
	before := receiver.count()
	slog.Info("after off")
	time.Sleep(100 * time.Millisecond)
	if got := receiver.count(); got != before {
		t.Fatalf("got %d requests after off, before %d", got, before)
	}
	status = monitor.Status()
	if status.Logs.On || status.Metrics.On {
		t.Fatalf("status after off = %+v", status)
	}
}

type otlMetricRequest struct {
	path   string
	header string
	names  []string
}

type otlMetricReceiver struct {
	mu       sync.Mutex
	requests []otlMetricRequest
}

func (r *otlMetricReceiver) serve(w http.ResponseWriter, req *http.Request) {
	body, err := io.ReadAll(req.Body)
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	var export colmetricpb.ExportMetricsServiceRequest
	if err := proto.Unmarshal(body, &export); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	entry := otlMetricRequest{path: req.URL.Path, header: req.Header.Get("x-api-key")}
	for _, resource := range export.ResourceMetrics {
		for _, scope := range resource.ScopeMetrics {
			for _, metric := range scope.Metrics {
				entry.names = append(entry.names, metric.Name)
			}
		}
	}
	r.mu.Lock()
	r.requests = append(r.requests, entry)
	r.mu.Unlock()
	w.Header().Set("Content-Type", "application/x-protobuf")
	w.WriteHeader(http.StatusOK)
}

func (r *otlMetricReceiver) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.requests)
}

func (r *otlMetricReceiver) last() otlMetricRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.requests[len(r.requests)-1]
}

func TestSwapSendsMetricsAndTurnsThemOff(t *testing.T) {
	receiver := &otlMetricReceiver{}
	collector := httptest.NewServer(http.HandlerFunc(receiver.serve))
	defer collector.Close()
	shutdown, monitor := swapTestSetup(t)
	defer func() { _ = shutdown(context.Background()) }()

	var counter metric.Int64Counter
	var provider metric.MeterProvider
	if err := monitor.OnMeterProvider(func(next metric.MeterProvider) error {
		provider = next
		counter, _ = provider.Meter("swap-test").Int64Counter("swap.counter")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	counter.Add(context.Background(), 1)
	time.Sleep(50 * time.Millisecond)
	if got := receiver.count(); got != 0 {
		t.Fatalf("got %d metric requests before a connection", got)
	}

	if err := monitor.Swap(context.Background(), &ExporterConfig{
		Address: collector.URL, HeaderName: "x-api-key", Key: Secret("metrics-key-marker"),
		Logs: false, Metrics: true, Transport: collector.Client().Transport,
	}); err != nil {
		t.Fatalf("swap on: %v", err)
	}
	counter.Add(context.Background(), 1)
	if err := provider.(interface{ ForceFlush(context.Context) error }).ForceFlush(context.Background()); err != nil {
		t.Fatalf("flush metrics: %v", err)
	}
	if got := receiver.count(); got != 1 {
		t.Fatalf("got %d metric requests, want 1", got)
	}
	request := receiver.last()
	if request.path != "/v1/metrics" {
		t.Fatalf("OTLP path = %q, want /v1/metrics", request.path)
	}
	if request.header != "metrics-key-marker" {
		t.Fatalf("key header = %q", request.header)
	}
	if len(request.names) == 0 {
		t.Fatal("the export holds no metrics")
	}
	status := monitor.Status()
	if status.Logs.On || !status.Metrics.On {
		t.Fatalf("status after metrics-only swap = %+v", status)
	}

	if err := monitor.Swap(context.Background(), nil); err != nil {
		t.Fatalf("swap off: %v", err)
	}
	before := receiver.count()
	counter.Add(context.Background(), 1)
	time.Sleep(100 * time.Millisecond)
	if got := receiver.count(); got != before {
		t.Fatalf("got %d metric requests after off, before %d", got, before)
	}
	if monitor.Status().Metrics.On {
		t.Fatal("metrics status is still on after off")
	}
}

func TestSwapReplacesTheLogExporter(t *testing.T) {
	firstReceiver := &otlLogReceiver{}
	first := httptest.NewServer(http.HandlerFunc(firstReceiver.serve))
	defer first.Close()
	secondReceiver := &otlLogReceiver{}
	second := httptest.NewServer(http.HandlerFunc(secondReceiver.serve))
	defer second.Close()
	shutdown, monitor := swapTestSetup(t)
	defer func() { _ = shutdown(context.Background()) }()

	connect := func(address, key string) {
		t.Helper()
		if err := monitor.Swap(context.Background(), &ExporterConfig{
			Address: address, HeaderName: "x-api-key", Key: Secret(key),
			Logs: true, Metrics: false, Transport: http.DefaultTransport,
		}); err != nil {
			t.Fatalf("swap: %v", err)
		}
	}
	connect(first.URL, "first-key")
	slog.Info("for first")
	waitForLogRequests(t, firstReceiver, 1)
	connect(second.URL, "second-key")
	firstCount := firstReceiver.count()
	slog.Info("for second")
	waitForLogRequests(t, secondReceiver, 1)
	if got := firstReceiver.count(); got != firstCount {
		t.Fatalf("first service got %d requests after replacement, before %d", got, firstCount)
	}
	request := secondReceiver.last()
	if request.header != "second-key" {
		t.Fatalf("second service key header = %q", request.header)
	}
	if !strings.Contains(strings.Join(request.bodies, "\n"), "for second") {
		t.Fatalf("second service bodies = %v", request.bodies)
	}
}

func TestSwapWaitsForASlowOldExporterForFiveSecondsAtMost(t *testing.T) {
	arrived := make(chan struct{}, 1)
	release := make(chan struct{})
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		arrived <- struct{}{}
		select {
		case <-release:
		case <-r.Context().Done():
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer collector.Close()
	defer close(release)
	shutdown, monitor := swapTestSetup(t)
	defer func() { _ = shutdown(context.Background()) }()

	if err := monitor.Swap(context.Background(), &ExporterConfig{
		Address: collector.URL, HeaderName: "x-api-key", Key: Secret("slow-key"),
		Logs: true, Metrics: false, Transport: collector.Client().Transport,
	}); err != nil {
		t.Fatal(err)
	}
	slog.Info("slow export")
	select {
	case <-arrived:
	case <-time.After(3 * time.Second):
		t.Fatal("the slow service got no export")
	}

	done := make(chan error, 1)
	started := time.Now()
	go func() { done <- monitor.Swap(context.Background(), nil) }()
	time.Sleep(50 * time.Millisecond)
	logStarted := time.Now()
	slog.Info("while the old exporter closes")
	if elapsed := time.Since(logStarted); elapsed > 100*time.Millisecond {
		t.Fatalf("a log call took %s while the old exporter closed", elapsed)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("swap off: %v", err)
		}
		if elapsed := time.Since(started); elapsed > 5500*time.Millisecond {
			t.Fatalf("swap off took %s, want at most about five seconds", elapsed)
		}
	case <-time.After(6 * time.Second):
		t.Fatal("swap off did not finish")
	}
}

func TestConnectionCheckSendsOneTestLogAndOneEmptyMetricsExport(t *testing.T) {
	type call struct {
		path         string
		key          string
		logRecords   int
		metricPoints int
	}
	var mu sync.Mutex
	var calls []call
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		got := call{path: r.URL.Path, key: r.Header.Get("x-api-key")}
		switch r.URL.Path {
		case "/v1/logs":
			var export collogpb.ExportLogsServiceRequest
			if err := proto.Unmarshal(body, &export); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			for _, resource := range export.ResourceLogs {
				for _, scope := range resource.ScopeLogs {
					got.logRecords += len(scope.LogRecords)
				}
			}
		case "/v1/metrics":
			var export colmetricpb.ExportMetricsServiceRequest
			if err := proto.Unmarshal(body, &export); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			for _, resource := range export.ResourceMetrics {
				for _, scope := range resource.ScopeMetrics {
					for _, metric := range scope.Metrics {
						switch data := metric.Data.(type) {
						case *metricspb.Metric_Sum:
							got.metricPoints += len(data.Sum.DataPoints)
						case *metricspb.Metric_Gauge:
							got.metricPoints += len(data.Gauge.DataPoints)
						}
					}
				}
			}
		}
		mu.Lock()
		calls = append(calls, got)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/x-protobuf")
		w.WriteHeader(http.StatusOK)
	}))
	defer collector.Close()
	shutdown, monitor := swapTestSetup(t)
	defer func() { _ = shutdown(context.Background()) }()

	result, err := monitor.TestConnection(context.Background(), &ExporterConfig{
		Address: collector.URL, HeaderName: "x-api-key", Key: Secret("candidate-key-marker"),
		Logs: true, Metrics: true, Transport: collector.Client().Transport,
	})
	if err != nil {
		t.Fatalf("test connection: %v", err)
	}
	if !result.Accepted || result.Failure != "" {
		t.Fatalf("result = %+v, want accepted without a failure", result)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(calls) != 2 {
		t.Fatalf("calls = %+v, want one log and one metrics export", calls)
	}
	for _, got := range calls {
		if got.key != "candidate-key-marker" {
			t.Errorf("%s key header = %q", got.path, got.key)
		}
	}
	if calls[0].path != "/v1/logs" || calls[0].logRecords != 1 {
		t.Errorf("first call = %+v, want one test log at /v1/logs", calls[0])
	}
	if calls[1].path != "/v1/metrics" || calls[1].metricPoints != 0 {
		t.Errorf("second call = %+v, want an empty metrics export at /v1/metrics", calls[1])
	}
	status := monitor.Status()
	if status.Logs.On || status.Metrics.On || status.Logs.LastAcceptedAt != nil || status.Metrics.LastAcceptedAt != nil {
		t.Fatalf("candidate check changed the running status: %+v", status)
	}
}

func TestConnectionCheckRefusalKeepsTheFailureCodeAndSendsNoRetry(t *testing.T) {
	var calls atomic.Int32
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusForbidden)
	}))
	defer collector.Close()
	shutdown, monitor := swapTestSetup(t)
	defer func() { _ = shutdown(context.Background()) }()

	result, err := monitor.TestConnection(context.Background(), &ExporterConfig{
		Address: collector.URL, HeaderName: "x-api-key", Key: Secret("refused-key-marker"),
		Logs: true, Metrics: false, Transport: collector.Client().Transport,
	})
	if err != nil {
		t.Fatalf("test connection: %v", err)
	}
	if result.Accepted || result.Failure != "key_refused" {
		t.Fatalf("result = %+v, want key_refused", result)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("calls = %d, want one try without a retry", got)
	}
	if status := monitor.Status(); status.Logs.Failure != "" || status.Logs.LastFailedAt != nil {
		t.Fatalf("candidate refusal changed the running status: %+v", status)
	}
}
