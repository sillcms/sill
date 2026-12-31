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
	"testing"
	"time"

	"go.opentelemetry.io/otel/metric"
	collogpb "go.opentelemetry.io/proto/slim/otlp/collector/logs/v1"
	colmetricpb "go.opentelemetry.io/proto/slim/otlp/collector/metrics/v1"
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
