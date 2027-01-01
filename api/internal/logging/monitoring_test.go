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
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	collogpb "go.opentelemetry.io/proto/slim/otlp/collector/logs/v1"
	colmetricpb "go.opentelemetry.io/proto/slim/otlp/collector/metrics/v1"
	logpb "go.opentelemetry.io/proto/slim/otlp/logs/v1"
	"google.golang.org/protobuf/proto"
)

func monitoringSetup(t *testing.T, endpoint string) (func(context.Context) error, *Monitor) {
	t.Helper()
	t.Setenv("LOG_FORMAT", "json")
	t.Setenv("LOG_LEVEL", "")
	t.Setenv("OTEL_SERVICE_NAME", "")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", endpoint)
	t.Setenv("OTEL_EXPORTER_OTLP_LOGS_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_METRICS_ENDPOINT", "")
	shutdown, monitor, err := setup(Config{}, &bytes.Buffer{})
	if err != nil {
		t.Fatalf("setup: %v", err)
	}
	return shutdown, monitor
}

func monitoringLogsSetup(t *testing.T, endpoint string) (func(context.Context) error, *Monitor) {
	t.Helper()
	t.Setenv("LOG_FORMAT", "json")
	t.Setenv("LOG_LEVEL", "")
	t.Setenv("OTEL_SERVICE_NAME", "")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_LOGS_ENDPOINT", endpoint)
	t.Setenv("OTEL_EXPORTER_OTLP_METRICS_ENDPOINT", "")
	shutdown, monitor, err := setup(Config{}, &bytes.Buffer{})
	if err != nil {
		t.Fatalf("setup: %v", err)
	}
	return shutdown, monitor
}

func TestMonitoringStatusMarksAcceptedLogs(t *testing.T) {
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer collector.Close()
	shutdown, monitor := monitoringSetup(t, collector.URL)

	slog.Info("first accepted log")
	if err := shutdown(context.Background()); err != nil {
		t.Fatalf("shutdown: %v", err)
	}

	status := monitor.Status()
	if !status.Logs.On {
		t.Fatal("logs status is off with an endpoint")
	}
	if want := strings.TrimPrefix(collector.URL, "http://"); status.Logs.Host != want {
		t.Fatalf("logs host = %q, want %q", status.Logs.Host, want)
	}
	if status.Logs.LastAcceptedAt == nil {
		t.Fatal("last accepted time is empty after a 200 answer")
	}
	if status.Logs.LastFailedAt != nil || status.Logs.Failure != "" {
		t.Fatalf("failure after a 200 answer = %q at %v", status.Logs.Failure, status.Logs.LastFailedAt)
	}
	if !status.Metrics.On {
		t.Fatal("metrics status is off with the shared endpoint")
	}
	if status.Metrics.Failure != "" {
		t.Fatalf("metrics failure after a 200 answer = %q", status.Metrics.Failure)
	}
}

func TestMonitoringTestLogFailureCodes(t *testing.T) {
	cases := []struct {
		name   string
		status int
		want   string
	}{
		{"unauthorised", http.StatusUnauthorized, "key_refused"},
		{"forbidden", http.StatusForbidden, "key_refused"},
		{"not found", http.StatusNotFound, "not_found"},
		{"method not allowed", http.StatusMethodNotAllowed, "not_found"},
		{"bad request", http.StatusBadRequest, "rejected"},
		{"rate limited", http.StatusTooManyRequests, "rate_limited"},
		{"service error", http.StatusInternalServerError, "service_error"},
		{"unavailable", http.StatusServiceUnavailable, "service_error"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			answer := atomic.Int32{}
			answer.Store(int32(tc.status))
			collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("X-Service-Answer", "answer-header-secret")
				w.WriteHeader(int(answer.Load()))
				_, _ = w.Write([]byte("answer-body-secret " + r.URL.Path))
			}))
			defer collector.Close()
			shutdown, monitor := monitoringLogsSetup(t, collector.URL+"/hidden-path")

			result, err := monitor.TestLogIf(context.Background(), func() bool { return true })
			if err != nil {
				t.Fatalf("test log: %v", err)
			}
			if result.Accepted || result.Failure != tc.want {
				t.Fatalf("result = %+v, want failure %q", result, tc.want)
			}
			status := monitor.Status().Logs
			if status.Failure != tc.want || status.LastFailedAt == nil {
				t.Fatalf("status = %+v, want failure %q with a failed time", status, tc.want)
			}
			printed := strings.Contains(strings.Join([]string{status.Host, status.Failure}, " "), "answer-body-secret")
			if printed || strings.Contains(status.Host, "hidden-path") || strings.Contains(status.Host, "answer-header-secret") {
				t.Fatalf("status exposes service details: %+v", status)
			}
			answer.Store(http.StatusOK)
			if err := shutdown(context.Background()); err != nil {
				t.Fatalf("shutdown: %v", err)
			}
		})
	}
}

func TestMonitoringTestLogSuccessAfterFailure(t *testing.T) {
	answer := atomic.Int32{}
	answer.Store(http.StatusInternalServerError)
	var requests [][]byte
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := readOTLPBody(r)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		requests = append(requests, body)
		w.WriteHeader(int(answer.Load()))
	}))
	defer collector.Close()
	shutdown, monitor := monitoringLogsSetup(t, collector.URL)

	failed, err := monitor.TestLogIf(context.Background(), func() bool { return true })
	if err != nil {
		t.Fatalf("first test log: %v", err)
	}
	if failed.Accepted || failed.Failure != "service_error" {
		t.Fatalf("first result = %+v, want service_error", failed)
	}
	answer.Store(http.StatusOK)
	accepted, err := monitor.TestLogIf(context.Background(), func() bool { return true })
	if err != nil {
		t.Fatalf("second test log: %v", err)
	}
	if !accepted.Accepted || accepted.Failure != "" {
		t.Fatalf("second result = %+v, want accepted", accepted)
	}
	if at := accepted.AnsweredAt; !at.After(failed.AnsweredAt) || time.Since(at) > time.Minute {
		t.Fatalf("answered at %v, then %v", failed.AnsweredAt, at)
	}
	status := monitor.Status().Logs
	if status.Failure != "" || status.LastAcceptedAt == nil || status.LastFailedAt == nil {
		t.Fatalf("status after success = %+v, want accepted and failed times without a code", status)
	}
	if status.LastAcceptedAt.Before(*status.LastFailedAt) {
		t.Fatalf("accepted time %v is before failed time %v", status.LastAcceptedAt, status.LastFailedAt)
	}
	if len(requests) != 2 {
		t.Fatalf("collector got %d requests, want the two test logs", len(requests))
	}

	var exported collogpb.ExportLogsServiceRequest
	if err := proto.Unmarshal(requests[0], &exported); err != nil {
		t.Fatalf("request is not a logs export: %v", err)
	}
	if len(exported.ResourceLogs) != 1 || len(exported.ResourceLogs[0].ScopeLogs) != 1 || len(exported.ResourceLogs[0].ScopeLogs[0].LogRecords) != 1 {
		t.Fatalf("request does not hold exactly one log record: %s", exported.String())
	}
	record := exported.ResourceLogs[0].ScopeLogs[0].LogRecords[0]
	if record.GetBody().GetStringValue() != "Test log from Sill" {
		t.Fatalf("body = %q", record.GetBody().GetStringValue())
	}
	if attrs := record.GetAttributes(); len(attrs) != 1 || attrs[0].GetKey() != "event" || attrs[0].GetValue().GetStringValue() != "monitoring.test" {
		t.Fatalf("attributes = %v, want the event like other logs", attrs)
	}
	if record.GetSeverityNumber() != logpb.SeverityNumber_SEVERITY_NUMBER_INFO {
		t.Fatalf("severity wrong: %s", record.String())
	}
	resourceAttrs := map[string]string{}
	for _, attr := range exported.ResourceLogs[0].GetResource().GetAttributes() {
		resourceAttrs[attr.GetKey()] = attr.GetValue().GetStringValue()
	}
	if resourceAttrs["service.name"] != "go-cms" {
		t.Fatalf("service.name = %q", resourceAttrs["service.name"])
	}
	if err := shutdown(context.Background()); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
}

func TestMonitoringLogPartialSuccessIsRejected(t *testing.T) {
	partial, err := proto.Marshal(&collogpb.ExportLogsServiceResponse{PartialSuccess: &collogpb.ExportLogsPartialSuccess{
		RejectedLogRecords: 1,
		ErrorMessage:       "partial-answer-secret",
	}})
	if err != nil {
		t.Fatal(err)
	}
	partialOn := atomic.Bool{}
	partialOn.Store(true)
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "Application/X-Protobuf; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		if partialOn.Load() {
			_, _ = w.Write(partial)
		}
	}))
	defer collector.Close()
	shutdown, monitor := monitoringLogsSetup(t, collector.URL)

	result, err := monitor.TestLogIf(context.Background(), func() bool { return true })
	if err != nil {
		t.Fatalf("test log: %v", err)
	}
	if result.Accepted || result.Failure != "rejected" {
		t.Fatalf("result = %+v, want rejected", result)
	}
	status := monitor.Status().Logs
	if status.Failure != "rejected" || strings.Contains(status.Failure, "partial-answer-secret") || strings.Contains(status.Host, "partial-answer-secret") {
		t.Fatalf("status after partial success = %+v", status)
	}
	partialOn.Store(false)
	if err := shutdown(context.Background()); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
}

func TestMonitoringLogExportTimeoutCoversRetries(t *testing.T) {
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer collector.Close()
	t.Setenv("OTEL_EXPORTER_OTLP_LOGS_TIMEOUT", "100")
	shutdown, monitor := monitoringLogsSetup(t, collector.URL)
	if monitor == nil {
		t.Fatal("no monitor")
	}
	slog.Info("a log that the service refuses")

	started := time.Now()
	_ = shutdown(context.Background())
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("shutdown after a refused export took %v; the 100 ms export timeout did not cover the retry wait", elapsed)
	}
}

func TestMonitoringTLSStaysOffWhenOneConfiguredFileIsBad(t *testing.T) {
	collector := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer collector.Close()
	certFile := filepath.Join(t.TempDir(), "collector.pem")
	pemCert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: collector.Certificate().Raw})
	if err := os.WriteFile(certFile, pemCert, 0o600); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(t.TempDir(), "missing.pem")
	t.Setenv("OTEL_EXPORTER_OTLP_LOGS_CERTIFICATE", certFile)
	t.Setenv("OTEL_EXPORTER_OTLP_LOGS_CLIENT_CERTIFICATE", missing)
	t.Setenv("OTEL_EXPORTER_OTLP_LOGS_CLIENT_KEY", missing)
	shutdown, monitor := monitoringLogsSetup(t, collector.URL)

	result, err := monitor.TestLogIf(context.Background(), func() bool { return true })
	if err != nil {
		t.Fatalf("test log: %v", err)
	}
	if result.Accepted || result.Failure != "certificate" {
		t.Fatalf("result = %+v, want a certificate failure because the TLS configuration was not loaded", result)
	}
	_ = shutdown(context.Background())
}

func TestMonitoringMetricPartialSuccessIsRejected(t *testing.T) {
	partial, err := proto.Marshal(&colmetricpb.ExportMetricsServiceResponse{PartialSuccess: &colmetricpb.ExportMetricsPartialSuccess{
		RejectedDataPoints: 1,
		ErrorMessage:       "metric-partial-secret",
	}})
	if err != nil {
		t.Fatal(err)
	}
	partialOn := atomic.Bool{}
	partialOn.Store(true)
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-protobuf")
		w.WriteHeader(http.StatusOK)
		if partialOn.Load() {
			_, _ = w.Write(partial)
		}
	}))
	defer collector.Close()
	t.Setenv("LOG_FORMAT", "json")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_LOGS_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_METRICS_ENDPOINT", collector.URL)
	shutdown, monitor, err := setup(Config{}, &bytes.Buffer{})
	if err != nil {
		t.Fatalf("setup: %v", err)
	}
	provider, ok := otel.GetMeterProvider().(*sdkmetric.MeterProvider)
	if !ok {
		t.Fatalf("meter provider has type %T", otel.GetMeterProvider())
	}
	counter, err := provider.Meter("monitoring-test").Int64Counter("monitoring.test")
	if err != nil {
		t.Fatal(err)
	}
	counter.Add(context.Background(), 1)
	_ = provider.ForceFlush(context.Background())

	status := monitor.Status().Metrics
	if status.Failure != "rejected" || status.LastFailedAt == nil {
		t.Fatalf("metrics status after partial success = %+v", status)
	}
	if strings.Contains(status.Failure, "metric-partial-secret") || strings.Contains(status.Host, "metric-partial-secret") {
		t.Fatalf("metrics status exposes the service answer: %+v", status)
	}
	partialOn.Store(false)
	if err := shutdown(context.Background()); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
}

func TestMonitoringTestLogTransportFailureCodes(t *testing.T) {
	t.Run("unreachable", func(t *testing.T) {
		shutdown, monitor := monitoringLogsSetup(t, "http://127.0.0.1:1")
		result, err := monitor.TestLogIf(context.Background(), func() bool { return true })
		if err != nil {
			t.Fatalf("test log: %v", err)
		}
		if result.Accepted || result.Failure != "unreachable" {
			t.Fatalf("result = %+v, want unreachable", result)
		}
		_ = shutdown(context.Background())
	})

	t.Run("certificate", func(t *testing.T) {
		collector := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		defer collector.Close()
		shutdown, monitor := monitoringLogsSetup(t, collector.URL)
		result, err := monitor.TestLogIf(context.Background(), func() bool { return true })
		if err != nil {
			t.Fatalf("test log: %v", err)
		}
		if result.Accepted || result.Failure != "certificate" {
			t.Fatalf("result = %+v, want certificate", result)
		}
		_ = shutdown(context.Background())
	})

	t.Run("timeout", func(t *testing.T) {
		collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(200 * time.Millisecond)
			w.WriteHeader(http.StatusOK)
		}))
		defer collector.Close()
		t.Setenv("OTEL_EXPORTER_OTLP_TIMEOUT", "5000")
		t.Setenv("OTEL_EXPORTER_OTLP_LOGS_TIMEOUT", "20")
		shutdown, monitor := monitoringLogsSetup(t, collector.URL)
		result, err := monitor.TestLogIf(context.Background(), func() bool { return true })
		if err != nil {
			t.Fatalf("test log: %v", err)
		}
		if result.Accepted || result.Failure != "timeout" {
			t.Fatalf("result = %+v, want timeout", result)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
		defer cancel()
		_ = shutdown(ctx)
	})
}

func TestOTLTimeoutVariableRules(t *testing.T) {
	cases := []struct {
		name    string
		signal  string
		general string
		want    time.Duration
	}{
		{"signal wins", "25", "5000", 25 * time.Millisecond},
		{"invalid signal falls back", "no-number", "25", 25 * time.Millisecond},
		{"space is invalid", " 25", "", 10 * time.Second},
		{"negative is invalid", "-1", "", 10 * time.Second},
		{"overflow is invalid", "9223372036855", "", 10 * time.Second},
		{"zero turns the timeout off", "0", "", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("OTEL_EXPORTER_OTLP_LOGS_TIMEOUT", tc.signal)
			t.Setenv("OTEL_EXPORTER_OTLP_TIMEOUT", tc.general)
			if got := otlTimeout("LOGS"); got != tc.want {
				t.Fatalf("otlTimeout = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestMonitoringCertificateVariable(t *testing.T) {
	collector := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer collector.Close()
	certFile := filepath.Join(t.TempDir(), "collector.pem")
	pemCert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: collector.Certificate().Raw})
	if err := os.WriteFile(certFile, pemCert, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OTEL_EXPORTER_OTLP_CERTIFICATE", filepath.Join(t.TempDir(), "missing.pem"))
	t.Setenv("OTEL_EXPORTER_OTLP_LOGS_CERTIFICATE", certFile)
	shutdown, monitor := monitoringLogsSetup(t, collector.URL)

	result, err := monitor.TestLogIf(context.Background(), func() bool { return true })
	if err != nil {
		t.Fatalf("test log: %v", err)
	}
	if !result.Accepted {
		t.Fatalf("result = %+v, want accepted with the logs certificate", result)
	}
	if err := shutdown(context.Background()); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
}

func TestMonitoringHostsUseSignalEndpointsWithoutUserOrPath(t *testing.T) {
	logsCollector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer logsCollector.Close()
	metricsCollector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer metricsCollector.Close()
	t.Setenv("LOG_FORMAT", "json")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_LOGS_ENDPOINT", strings.Replace(logsCollector.URL, "http://", "http://user:secret-user-part@", 1)+"/logs-path")
	t.Setenv("OTEL_EXPORTER_OTLP_METRICS_ENDPOINT", metricsCollector.URL+"/metrics-path")
	shutdown, monitor, err := setup(Config{}, &bytes.Buffer{})
	if err != nil {
		t.Fatalf("setup: %v", err)
	}

	status := monitor.Status()
	if want := strings.TrimPrefix(logsCollector.URL, "http://"); status.Logs.Host != want {
		t.Fatalf("logs host = %q, want %q", status.Logs.Host, want)
	}
	if want := strings.TrimPrefix(metricsCollector.URL, "http://"); status.Metrics.Host != want {
		t.Fatalf("metrics host = %q, want %q", status.Metrics.Host, want)
	}
	for _, host := range []string{status.Logs.Host, status.Metrics.Host} {
		if strings.Contains(host, "secret-user-part") || strings.Contains(host, "logs-path") || strings.Contains(host, "metrics-path") {
			t.Fatalf("host exposes user or path details: %q", host)
		}
	}
	if err := shutdown(context.Background()); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
}

func TestMonitoringTestLogKeepsItsOwnFailure(t *testing.T) {
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer collector.Close()
	shutdown, monitor := monitoringLogsSetup(t, collector.URL)
	defer func() { _ = shutdown(context.Background()) }()

	// The regular export succeeds at the same time and clears the shared failure.
	stop := make(chan struct{})
	var others sync.WaitGroup
	others.Go(func() {
		for {
			select {
			case <-stop:
				return
			default:
				monitor.logs.Load().accepted()
			}
		}
	})
	defer others.Wait()
	defer close(stop)
	for range 200 {
		result, err := monitor.TestLogIf(t.Context(), func() bool { return true })
		if err != nil {
			t.Fatal(err)
		}
		if result.Accepted || result.Failure != "key_refused" {
			t.Fatalf("result = %+v, want key_refused", result)
		}
	}
}

func TestMonitoringWarningIsAccepted(t *testing.T) {
	logs, err := proto.Marshal(&collogpb.ExportLogsServiceResponse{PartialSuccess: &collogpb.ExportLogsPartialSuccess{ErrorMessage: "use a newer version"}})
	if err != nil {
		t.Fatal(err)
	}
	metrics, err := proto.Marshal(&colmetricpb.ExportMetricsServiceResponse{PartialSuccess: &colmetricpb.ExportMetricsPartialSuccess{ErrorMessage: "use a newer version"}})
	if err != nil {
		t.Fatal(err)
	}
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-protobuf")
		if strings.HasSuffix(r.URL.Path, "/logs") {
			_, _ = w.Write(logs)
			return
		}
		_, _ = w.Write(metrics)
	}))
	defer collector.Close()
	shutdown, monitor := monitoringSetup(t, collector.URL)

	result, err := monitor.TestLogIf(t.Context(), func() bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	if !result.Accepted {
		t.Fatalf("result = %+v, want accepted", result)
	}
	counter, err := otel.GetMeterProvider().Meter("monitoring-test").Int64Counter("monitoring.test")
	if err != nil {
		t.Fatal(err)
	}
	counter.Add(t.Context(), 1)
	_ = shutdown(context.Background())
	for name, status := range map[string]SignalStatus{"logs": monitor.Status().Logs, "metrics": monitor.Status().Metrics} {
		if status.Failure != "" || status.LastAcceptedAt == nil {
			t.Errorf("%s status = %+v, want accepted", name, status)
		}
	}
}

func TestMonitoringRedirects(t *testing.T) {
	for _, tc := range []struct {
		status   int
		accepted bool
	}{
		// 302 turns the POST into a GET, so the page behind it never gets the log.
		{http.StatusFound, false},
		{http.StatusTemporaryRedirect, true},
	} {
		t.Run(http.StatusText(tc.status), func(t *testing.T) {
			collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/login" {
					http.Redirect(w, r, "/login", tc.status)
				}
			}))
			defer collector.Close()
			shutdown, monitor := monitoringLogsSetup(t, collector.URL)
			defer func() { _ = shutdown(context.Background()) }()

			result, err := monitor.TestLogIf(t.Context(), func() bool { return true })
			if err != nil {
				t.Fatal(err)
			}
			want := MonitoringTestResult{Accepted: tc.accepted, AnsweredAt: result.AnsweredAt}
			if !tc.accepted {
				want.Failure = "not_found"
			}
			if result != want {
				t.Fatalf("result = %+v, want %+v", result, want)
			}
		})
	}
}

func TestMonitoringRunsOneTestLogAtATime(t *testing.T) {
	arrived, answer := make(chan struct{}, 2), make(chan struct{})
	collector := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		arrived <- struct{}{}
		<-answer
	}))
	defer collector.Close()
	shutdown, monitor := monitoringLogsSetup(t, collector.URL)
	defer func() { _ = shutdown(context.Background()) }()

	first := make(chan error, 1)
	go func() {
		_, err := monitor.TestLogIf(context.Background(), func() bool { return true })
		first <- err
	}()
	<-arrived
	_, err := monitor.TestLogIf(t.Context(), func() bool { return true })
	close(answer)
	if !errors.Is(err, ErrMonitoringTestRunning) {
		t.Errorf("second test log = %v, want %v", err, ErrMonitoringTestRunning)
	}
	if err := <-first; err != nil {
		t.Errorf("first test log = %v", err)
	}
}

func TestMonitoringTestLogKeepsTheAnswerOutOfTheServerLog(t *testing.T) {
	var requests atomic.Int32
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte("answer-body-secret"))
	}))
	defer collector.Close()
	t.Setenv("LOG_FORMAT", "json")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_METRICS_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_LOGS_ENDPOINT", collector.URL+"/hidden-path")
	var stdout bytes.Buffer
	shutdown, monitor, err := setup(Config{}, &stdout)
	if err != nil {
		t.Fatal(err)
	}
	result, err := monitor.TestLogIf(t.Context(), func() bool { return true })
	if err != nil || result.Failure != "key_refused" {
		t.Fatalf("result = %+v, %v, want key_refused", result, err)
	}
	if err := shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	if stdout.Len() != 0 {
		t.Errorf("server log = %s, want nothing", stdout.String())
	}
	if got := requests.Load(); got != 1 {
		t.Errorf("the service got %d requests, want only the test log", got)
	}
}

func TestMonitoringTestLogAfterShutdownIsNotAccepted(t *testing.T) {
	collector := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer collector.Close()
	shutdown, monitor := monitoringLogsSetup(t, collector.URL)
	if err := shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	if result, err := monitor.TestLogIf(t.Context(), func() bool { return true }); !errors.Is(err, ErrMonitoringLogsOff) {
		t.Fatalf("result = %+v, %v, want %v", result, err, ErrMonitoringLogsOff)
	}
}

func TestMonitoringNeverFollowsARedirectToAnotherHost(t *testing.T) {
	var reached atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached.Add(1) }))
	defer other.Close()
	target := strings.Replace(other.URL, "127.0.0.1", "localhost", 1)
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target, http.StatusTemporaryRedirect)
	}))
	defer collector.Close()
	t.Setenv("OTEL_EXPORTER_OTLP_HEADERS", "api-key=header-secret")
	shutdown, monitor := monitoringLogsSetup(t, collector.URL)
	defer func() { _ = shutdown(context.Background()) }()

	result, err := monitor.TestLogIf(t.Context(), func() bool { return true })
	if err != nil || result.Failure != "not_found" {
		t.Errorf("result = %+v, %v, want not_found", result, err)
	}
	if got := reached.Load(); got != 0 {
		t.Errorf("the other host got %d requests with the key", got)
	}
}

// OpenTelemetry's metric exporter skips a bad file and keeps the others.
func TestMonitoringMetricsKeepTheGoodCertificate(t *testing.T) {
	collector := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer collector.Close()
	certFile := filepath.Join(t.TempDir(), "collector.pem")
	pemCert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: collector.Certificate().Raw})
	if err := os.WriteFile(certFile, pemCert, 0o600); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(t.TempDir(), "missing.pem")
	for name, bad := range map[string][]string{
		"metrics CA missing":  {"OTEL_EXPORTER_OTLP_METRICS_CERTIFICATE"},
		"client pair missing": {"OTEL_EXPORTER_OTLP_CLIENT_CERTIFICATE", "OTEL_EXPORTER_OTLP_CLIENT_KEY"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("OTEL_EXPORTER_OTLP_CERTIFICATE", " "+certFile)
			for _, key := range bad {
				t.Setenv(key, missing)
			}
			client, _ := newOTLPHTTPClient("METRICS", metricsPartialSuccess)
			resp, err := client.Post(collector.URL, "text/plain", nil)
			if err != nil {
				t.Fatalf("the configured CA is lost: %v", err)
			}
			_ = resp.Body.Close()
		})
	}
	t.Setenv("OTEL_EXPORTER_OTLP_METRICS_TIMEOUT", " 25")
	if got := otlTimeout("METRICS"); got != 25*time.Millisecond {
		t.Errorf("metrics timeout = %v, want 25ms", got)
	}
}

func TestMonitoringRefusesHTTPAfterHTTPS(t *testing.T) {
	step := func(raw string) *http.Request {
		req, err := http.NewRequest(http.MethodPost, raw, nil)
		if err != nil {
			t.Fatal(err)
		}
		return req
	}
	first, second := step("http://collector.example/v1/logs"), step("https://collector.example/v1/logs")
	if err := keepPost(second, []*http.Request{first}); err != nil {
		t.Errorf("HTTP to HTTPS = %v, want it followed", err)
	}
	if err := keepPost(step("http://collector.example/plain"), []*http.Request{first, second}); !errors.Is(err, http.ErrUseLastResponse) {
		t.Errorf("HTTP to HTTPS to HTTP = %v, want it refused", err)
	}
}

func TestMonitorRequiresAVersionCheck(t *testing.T) {
	if _, ok := reflect.TypeFor[*Monitor]().MethodByName("TestLog"); ok {
		t.Fatal("Monitor exposes TestLog; callers must use TestLogIf")
	}
}
