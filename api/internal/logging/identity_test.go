package logging

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	collogpb "go.opentelemetry.io/proto/slim/otlp/collector/logs/v1"
	colmetricpb "go.opentelemetry.io/proto/slim/otlp/collector/metrics/v1"
	commonpb "go.opentelemetry.io/proto/slim/otlp/common/v1"
	"google.golang.org/protobuf/proto"
)

func identitySetup(t *testing.T, endpoint, resourceAttributes string, stdout *bytes.Buffer) (func(context.Context) error, *Monitor) {
	t.Helper()
	t.Setenv("LOG_FORMAT", "json")
	t.Setenv("LOG_LEVEL", "")
	t.Setenv("OTEL_SERVICE_NAME", "")
	t.Setenv("OTEL_RESOURCE_ATTRIBUTES", resourceAttributes)
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", endpoint)
	t.Setenv("OTEL_EXPORTER_OTLP_LOGS_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_METRICS_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_COMPRESSION", "")
	t.Setenv("OTEL_EXPORTER_OTLP_LOGS_COMPRESSION", "")
	t.Setenv("OTEL_EXPORTER_OTLP_METRICS_COMPRESSION", "")
	shutdown, monitor, err := setup(Config{}, stdout)
	if err != nil {
		t.Fatalf("setup: %v", err)
	}
	return shutdown, monitor
}

func emitIdentitySignals(t *testing.T) {
	t.Helper()
	slog.Info("identity log")
	provider := MeterProvider()
	if provider == nil {
		t.Fatal("MeterProvider is nil with an OTLP endpoint")
	}
	counter, err := provider.Meter("identity-test").Int64Counter("identity.counter")
	if err != nil {
		t.Fatalf("counter: %v", err)
	}
	counter.Add(context.Background(), 1)
}

func instanceIDAttribute(attrs []*commonpb.KeyValue) (string, bool) {
	for _, attr := range attrs {
		if attr.GetKey() == "service.instance.id" {
			return attr.GetValue().GetStringValue(), true
		}
	}
	return "", false
}

func logInstanceID(t *testing.T, body []byte) (string, bool) {
	t.Helper()
	var export collogpb.ExportLogsServiceRequest
	if err := proto.Unmarshal(body, &export); err != nil {
		t.Fatalf("logs body is not a valid export: %v", err)
	}
	if len(export.ResourceLogs) == 0 {
		t.Fatal("logs export has no resource logs")
	}
	return instanceIDAttribute(export.ResourceLogs[0].GetResource().GetAttributes())
}

func metricInstanceID(t *testing.T, body []byte) (string, bool) {
	t.Helper()
	var export colmetricpb.ExportMetricsServiceRequest
	if err := proto.Unmarshal(body, &export); err != nil {
		t.Fatalf("metrics body is not a valid export: %v", err)
	}
	if len(export.ResourceMetrics) == 0 {
		t.Fatal("metrics export has no resource metrics")
	}
	return instanceIDAttribute(export.ResourceMetrics[0].GetResource().GetAttributes())
}

func exportedInstanceIDs(t *testing.T, recorder *otlRecorder) (string, string) {
	t.Helper()
	logs, metrics := compressionTestRequests(t, recorder)
	logID, logOK := logInstanceID(t, logs.body)
	if !logOK {
		t.Fatal("logs export has no service.instance.id")
	}
	metricID, metricOK := metricInstanceID(t, metrics.body)
	if !metricOK {
		t.Fatal("metrics export has no service.instance.id")
	}
	return logID, metricID
}

func TestExportedSignalsCarryTheSameInstanceID(t *testing.T) {
	recorder := &otlRecorder{}
	collector := httptest.NewServer(http.HandlerFunc(recorder.serve))
	defer collector.Close()
	var stdout bytes.Buffer
	shutdown, _ := identitySetup(t, collector.URL, "", &stdout)

	emitIdentitySignals(t)
	if err := shutdown(context.Background()); err != nil {
		t.Fatalf("shutdown: %v", err)
	}

	logID, metricID := exportedInstanceIDs(t, recorder)
	if _, err := uuid.Parse(logID); err != nil {
		t.Fatalf("logs service.instance.id = %q, want a UUID: %v", logID, err)
	}
	if metricID != logID {
		t.Fatalf("metrics service.instance.id = %q, want the logs id %q", metricID, logID)
	}
}

func instanceIDFromOneSetup(t *testing.T, resourceAttributes string) string {
	t.Helper()
	recorder := &otlRecorder{}
	collector := httptest.NewServer(http.HandlerFunc(recorder.serve))
	defer collector.Close()
	var stdout bytes.Buffer
	shutdown, _ := identitySetup(t, collector.URL, resourceAttributes, &stdout)

	emitIdentitySignals(t)
	if err := shutdown(context.Background()); err != nil {
		t.Fatalf("shutdown: %v", err)
	}

	logID, metricID := exportedInstanceIDs(t, recorder)
	if metricID != logID {
		t.Fatalf("metrics service.instance.id = %q, want the logs id %q", metricID, logID)
	}
	return logID
}

func TestASecondSetupGetsAnotherInstanceID(t *testing.T) {
	first := instanceIDFromOneSetup(t, "")
	second := instanceIDFromOneSetup(t, "")
	if first == second {
		t.Fatalf("first and second service.instance.id both = %q", first)
	}
}

func TestOperatorInstanceIDWinsForLogsAndMetrics(t *testing.T) {
	recorder := &otlRecorder{}
	collector := httptest.NewServer(http.HandlerFunc(recorder.serve))
	defer collector.Close()
	var stdout bytes.Buffer
	shutdown, _ := identitySetup(t, collector.URL, "service.instance.id=web-1,deployment.environment=production", &stdout)

	emitIdentitySignals(t)
	if err := shutdown(context.Background()); err != nil {
		t.Fatalf("shutdown: %v", err)
	}

	logID, metricID := exportedInstanceIDs(t, recorder)
	if logID != "web-1" {
		t.Fatalf("logs service.instance.id = %q, want web-1", logID)
	}
	if metricID != "web-1" {
		t.Fatalf("metrics service.instance.id = %q, want web-1", metricID)
	}
}

func TestUnreadableResourceAttributesFallBackToARandomInstanceID(t *testing.T) {
	for _, tc := range []struct {
		name      string
		attribute string
	}{
		{"empty", "service.instance.id="},
		{"unreadable", "broken,service.instance.id=web-1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := instanceIDFromOneSetup(t, tc.attribute)
			if _, err := uuid.Parse(id); err != nil {
				t.Fatalf("service.instance.id = %q, want a random UUID: %v", id, err)
			}
		})
	}
}

func flushIdentityExports(t *testing.T, monitor *Monitor) {
	t.Helper()
	if err := monitor.logState.Load().provider.ForceFlush(context.Background()); err != nil {
		t.Fatalf("flush logs: %v", err)
	}
	provider, ok := MeterProvider().(interface{ ForceFlush(context.Context) error })
	if !ok {
		t.Fatalf("meter provider %T cannot flush", MeterProvider())
	}
	if err := provider.ForceFlush(context.Background()); err != nil {
		t.Fatalf("flush metrics: %v", err)
	}
}

func TestInstanceIDStaysTheSameAfterSwap(t *testing.T) {
	before := &otlRecorder{}
	beforeCollector := httptest.NewServer(http.HandlerFunc(before.serve))
	defer beforeCollector.Close()
	var stdout bytes.Buffer
	shutdown, monitor := identitySetup(t, beforeCollector.URL, "", &stdout)
	defer func() { _ = shutdown(context.Background()) }()

	emitIdentitySignals(t)
	flushIdentityExports(t, monitor)
	beforeLogID, beforeMetricID := exportedInstanceIDs(t, before)

	after := &otlRecorder{}
	afterCollector := httptest.NewServer(http.HandlerFunc(after.serve))
	defer afterCollector.Close()
	if err := monitor.Swap(context.Background(), &ExporterConfig{
		Address: afterCollector.URL, HeaderName: "x-api-key", Key: Secret("identity-key"),
		Logs: true, Metrics: true, Transport: afterCollector.Client().Transport,
	}); err != nil {
		t.Fatalf("swap on: %v", err)
	}
	emitIdentitySignals(t)
	flushIdentityExports(t, monitor)

	afterLogID, afterMetricID := exportedInstanceIDs(t, after)
	if afterLogID != beforeLogID {
		t.Fatalf("logs service.instance.id after swap = %q, want the id before it %q", afterLogID, beforeLogID)
	}
	if afterMetricID != beforeMetricID {
		t.Fatalf("metrics service.instance.id after swap = %q, want the id before it %q", afterMetricID, beforeMetricID)
	}
}

func TestStdoutHasNoInstanceID(t *testing.T) {
	recorder := &otlRecorder{}
	collector := httptest.NewServer(http.HandlerFunc(recorder.serve))
	defer collector.Close()
	var stdout bytes.Buffer
	shutdown, _ := identitySetup(t, collector.URL, "", &stdout)

	emitIdentitySignals(t)
	if err := shutdown(context.Background()); err != nil {
		t.Fatalf("shutdown: %v", err)
	}

	logID, _ := exportedInstanceIDs(t, recorder)
	lines := jsonLines(t, &stdout)
	if len(lines) == 0 {
		t.Fatal("stdout got no log line")
	}
	if strings.Contains(stdout.String(), logID) {
		t.Fatalf("stdout contains service.instance.id %q: %q", logID, stdout.String())
	}
}
