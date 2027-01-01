package logging

import (
	"bytes"
	"context"
	"encoding/pem"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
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
	body, err := readOTLPBody(req)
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

func TestStoredConnectionExportsGzipWhateverEnvironmentSays(t *testing.T) {
	recorder := &otlRecorder{}
	collector := httptest.NewServer(http.HandlerFunc(recorder.serve))
	defer collector.Close()
	shutdown, monitor := swapTestSetup(t)
	defer func() { _ = shutdown(context.Background()) }()
	t.Setenv("OTEL_EXPORTER_OTLP_COMPRESSION", "none")
	t.Setenv("OTEL_EXPORTER_OTLP_LOGS_COMPRESSION", "none")
	t.Setenv("OTEL_EXPORTER_OTLP_METRICS_COMPRESSION", "none")

	var counter metric.Int64Counter
	var provider metric.MeterProvider
	if err := monitor.OnMeterProvider(func(next metric.MeterProvider) error {
		provider = next
		counter, _ = provider.Meter("swap-compression-test").Int64Counter("swap.compression.counter")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	config := &ExporterConfig{
		Address: collector.URL, HeaderName: "x-api-key", Key: Secret("stored-compression-key"),
		Logs: true, Metrics: true, Transport: collector.Client().Transport,
	}
	if err := monitor.Swap(context.Background(), config); err != nil {
		t.Fatalf("swap on: %v", err)
	}
	slog.Info("stored gzip log")
	if err := monitor.logState.Load().provider.ForceFlush(context.Background()); err != nil {
		t.Fatalf("flush logs: %v", err)
	}
	counter.Add(context.Background(), 1)
	if err := provider.(interface{ ForceFlush(context.Context) error }).ForceFlush(context.Background()); err != nil {
		t.Fatalf("flush metrics: %v", err)
	}
	testLog, err := monitor.TestLogIf(context.Background(), func() bool { return true })
	if err != nil {
		t.Fatalf("stored test log: %v", err)
	}
	if !testLog.Accepted {
		t.Fatalf("stored test log = %+v, want accepted", testLog)
	}
	candidate, err := monitor.TestConnection(context.Background(), config)
	if err != nil {
		t.Fatalf("candidate connection: %v", err)
	}
	if !candidate.Accepted {
		t.Fatalf("candidate connection = %+v, want accepted", candidate)
	}

	logs := recorder.forPath("/v1/logs")
	if len(logs) != 3 {
		t.Fatalf("got %d logs requests, want the stored log, its test log and the candidate try", len(logs))
	}
	metrics := recorder.forPath("/v1/metrics")
	if len(metrics) != 2 {
		t.Fatalf("got %d metrics requests, want the stored export and the candidate try", len(metrics))
	}
	for _, request := range append(logs, metrics...) {
		if request.contentEncoding != "gzip" {
			t.Fatalf("%s content encoding = %q, want gzip", request.path, request.contentEncoding)
		}
	}
	for _, request := range logs {
		var export collogpb.ExportLogsServiceRequest
		if err := proto.Unmarshal(request.body, &export); err != nil {
			t.Fatalf("logs body is not a valid export: %v", err)
		}
		if len(export.ResourceLogs) == 0 {
			t.Fatal("logs export has no resource logs")
		}
	}
	for _, request := range metrics {
		var export colmetricpb.ExportMetricsServiceRequest
		if err := proto.Unmarshal(request.body, &export); err != nil {
			t.Fatalf("metrics body is not a valid export: %v", err)
		}
		if len(export.ResourceMetrics) == 0 {
			t.Fatal("metrics export has no resource metrics")
		}
	}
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
	body, err := readOTLPBody(req)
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

func TestStoredConnectionIgnoresEnvironmentExporterSettings(t *testing.T) {
	type call struct {
		path   string
		header string
	}
	var mu sync.Mutex
	var calls []call
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls = append(calls, call{path: r.URL.Path, header: r.Header.Get("x-api-key")})
		mu.Unlock()
		w.Header().Set("Content-Type", "application/x-protobuf")
		w.WriteHeader(http.StatusOK)
	}))
	defer collector.Close()
	certServer := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certServer.Certificate().Raw})
	certServer.Close()
	certPath := filepath.Join(t.TempDir(), "certificate.pem")
	if err := os.WriteFile(certPath, certPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	shutdown, monitor := swapTestSetup(t)
	defer func() { _ = shutdown(context.Background()) }()
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "http://127.0.0.1:1")
	t.Setenv("OTEL_EXPORTER_OTLP_HEADERS", "x-api-key=environment-key-marker")
	t.Setenv("OTEL_EXPORTER_OTLP_CERTIFICATE", certPath)

	config := &ExporterConfig{
		Address: collector.URL, HeaderName: "x-api-key", Key: Secret("stored-key-marker"),
		Logs: true, Metrics: true, Transport: collector.Client().Transport,
	}
	if err := monitor.Swap(context.Background(), config); err != nil {
		t.Fatalf("swap with environment exporter settings: %v", err)
	}
	slog.Info("stored connection export")
	waitForCalls := func(count int) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			mu.Lock()
			got := len(calls)
			mu.Unlock()
			if got >= count {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		mu.Lock()
		defer mu.Unlock()
		t.Fatalf("got calls %v, want at least %d", calls, count)
	}
	waitForCalls(1)
	if result, err := monitor.TestConnection(context.Background(), config); err != nil || !result.Accepted {
		t.Fatalf("candidate with environment exporter settings = %+v, %v, want accepted", result, err)
	}
	waitForCalls(3)
	mu.Lock()
	defer mu.Unlock()
	for _, got := range calls {
		if got.header != "stored-key-marker" {
			t.Fatalf("%s key header = %q, want the stored key", got.path, got.header)
		}
	}
	var logs, metrics int
	for _, got := range calls {
		switch got.path {
		case "/v1/logs":
			logs++
		case "/v1/metrics":
			metrics++
		}
	}
	if logs == 0 || metrics == 0 {
		t.Fatalf("calls = %+v, want both signals at the stored address", calls)
	}
}

func TestConnectionCheckSendsOneTestLogAndOneEmptyMetricsExport(t *testing.T) {
	type call struct {
		path       string
		key        string
		logRecords int
		metrics    int
	}
	var mu sync.Mutex
	var calls []call
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := readOTLPBody(r)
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
					got.metrics += len(scope.Metrics)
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
	if calls[1].path != "/v1/metrics" || calls[1].metrics != 0 {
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

func TestStoredConnectionCheckDoesNotFollowARedirect(t *testing.T) {
	var targetCalls atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetCalls.Add(1)
		w.Header().Set("Content-Type", "application/x-protobuf")
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()
	var redirectCalls atomic.Int32
	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirectCalls.Add(1)
		http.Redirect(w, r, target.URL+"/v1/logs", http.StatusFound)
	}))
	defer redirector.Close()
	shutdown, monitor := swapTestSetup(t)
	defer func() { _ = shutdown(context.Background()) }()

	result, err := monitor.TestConnection(context.Background(), &ExporterConfig{
		Address: redirector.URL, HeaderName: "x-api-key", Key: Secret("redirect-key-marker"),
		Logs: true, Metrics: false, Transport: redirector.Client().Transport,
	})
	if err != nil {
		t.Fatalf("test connection: %v", err)
	}
	if result.Accepted || result.Failure != "not_found" {
		t.Fatalf("result = %+v, want refused as not_found", result)
	}
	if got := redirectCalls.Load(); got != 1 {
		t.Fatalf("redirector calls = %d, want one", got)
	}
	if got := targetCalls.Load(); got != 0 {
		t.Fatalf("redirect target calls = %d, want none", got)
	}
}

func TestSwapKeepsTheOldServicesLastAnswerOutOfTheNewStatus(t *testing.T) {
	refused := make(chan struct{}, 4)
	old := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		refused <- struct{}{}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer old.Close()
	receiver := &otlLogReceiver{}
	next := httptest.NewServer(http.HandlerFunc(receiver.serve))
	defer next.Close()

	for name, target := range map[string]*ExporterConfig{
		"replaced": {Address: next.URL, HeaderName: "x-api-key", Key: Secret("new-key"), Logs: true, Transport: http.DefaultTransport},
		"off":      nil,
	} {
		t.Run(name, func(t *testing.T) {
			shutdown, monitor := swapTestSetup(t)
			defer func() { _ = shutdown(context.Background()) }()
			if err := monitor.Swap(context.Background(), &ExporterConfig{
				Address: old.URL, HeaderName: "x-api-key", Key: Secret("old-key"), Logs: true, Transport: http.DefaultTransport,
			}); err != nil {
				t.Fatal(err)
			}
			slog.Info("sent to the old service while it closes")
			if err := monitor.Swap(context.Background(), target); err != nil {
				t.Fatal(err)
			}
			select {
			case <-refused:
			default:
				t.Fatal("the old service got no last export, so this test proves nothing")
			}
			if status := monitor.Status().Logs; status.Failure != "" || status.LastFailedAt != nil {
				t.Fatalf("status = %+v, want nothing from the old service", status)
			}
		})
	}
}

func TestASwapDuringRegistrationLeavesTheNewMeterProvider(t *testing.T) {
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	defer collector.Close()
	shutdown, monitor := swapTestSetup(t)
	defer func() { _ = shutdown(context.Background()) }()

	registering, release := make(chan struct{}), make(chan struct{})
	var registration atomic.Bool
	var mu sync.Mutex
	var last metric.MeterProvider
	registered := make(chan error, 1)
	go func() {
		registered <- monitor.OnMeterProvider(func(provider metric.MeterProvider) error {
			if registration.CompareAndSwap(false, true) {
				close(registering)
				<-release
			}
			mu.Lock()
			defer mu.Unlock()
			last = provider
			return nil
		})
	}()
	<-registering
	swapped := make(chan error, 1)
	go func() {
		swapped <- monitor.Swap(context.Background(), &ExporterConfig{
			Address: collector.URL, HeaderName: "x-api-key", Key: Secret("key"), Metrics: true, Transport: http.DefaultTransport,
		})
	}()
	select {
	case err := <-swapped:
		swapped <- err
	case <-time.After(200 * time.Millisecond):
	}
	close(release)
	if err := errors.Join(<-registered, <-swapped); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if last != monitor.meterProvider() {
		t.Fatalf("the follower ended on %T, want the provider that runs now", last)
	}
}

func TestANilMonitorSendsNoTestLog(t *testing.T) {
	var monitor *Monitor
	if _, err := monitor.TestLogIf(context.Background(), func() bool { return true }); !errors.Is(err, ErrMonitoringLogsOff) {
		t.Fatalf("error = %v, want %v", err, ErrMonitoringLogsOff)
	}
}

func TestATestLogNeverGoesToTheServiceThatReplacedItsOwn(t *testing.T) {
	shutdown, monitor := swapTestSetup(t)
	defer func() { _ = shutdown(context.Background()) }()
	connect := func(receiver *otlLogReceiver) {
		t.Helper()
		collector := httptest.NewServer(http.HandlerFunc(receiver.serve))
		t.Cleanup(collector.Close)
		if err := monitor.Swap(t.Context(), &ExporterConfig{
			Address: collector.URL, HeaderName: "x-api-key", Key: Secret("key"), Logs: true, Transport: collector.Client().Transport,
		}); err != nil {
			t.Fatal(err)
		}
	}
	for _, stillCurrent := range []bool{true, false} {
		earlier, later := &otlLogReceiver{}, &otlLogReceiver{}
		connect(earlier)
		result, err := monitor.TestLogIf(t.Context(), func() bool {
			connect(later)
			return stillCurrent
		})
		if err == nil || result.Accepted {
			t.Fatalf("test log during a switch = %+v, %v, want an error", result, err)
		}
		if earlier.count() != 0 || later.count() != 0 {
			t.Fatalf("test log during a switch reached the earlier service %d and the later one %d times, want neither", earlier.count(), later.count())
		}
	}
}
