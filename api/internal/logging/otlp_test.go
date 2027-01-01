package logging

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	collogpb "go.opentelemetry.io/proto/slim/otlp/collector/logs/v1"
	colmetricpb "go.opentelemetry.io/proto/slim/otlp/collector/metrics/v1"
	"google.golang.org/protobuf/proto"
)

type recordedOTLPRequest struct {
	path            string
	contentEncoding string
	body            []byte
}

type otlRecorder struct {
	mu       sync.Mutex
	requests []recordedOTLPRequest
}

func (r *otlRecorder) serve(w http.ResponseWriter, req *http.Request) {
	body, err := readOTLPBody(req)
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	r.mu.Lock()
	r.requests = append(r.requests, recordedOTLPRequest{
		path:            req.URL.Path,
		contentEncoding: req.Header.Get("Content-Encoding"),
		body:            body,
	})
	r.mu.Unlock()
	w.WriteHeader(http.StatusOK)
}

func (r *otlRecorder) forPath(path string) []recordedOTLPRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []recordedOTLPRequest
	for _, request := range r.requests {
		if request.path == path {
			out = append(out, request)
		}
	}
	return out
}

func readOTLPBody(req *http.Request) ([]byte, error) {
	encoding := req.Header.Get("Content-Encoding")
	if encoding == "" {
		return io.ReadAll(req.Body)
	}
	if !strings.EqualFold(strings.TrimSpace(encoding), "gzip") {
		return nil, fmt.Errorf("unsupported content encoding %q", encoding)
	}
	reader, err := gzip.NewReader(req.Body)
	if err != nil {
		return nil, err
	}
	body, readErr := io.ReadAll(reader)
	return body, errors.Join(readErr, reader.Close())
}

func compressionTestSetup(t *testing.T, endpoint, general, logs, metrics string) func(context.Context) error {
	t.Helper()
	t.Setenv("LOG_FORMAT", "json")
	t.Setenv("LOG_LEVEL", "")
	t.Setenv("OTEL_SERVICE_NAME", "")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", endpoint)
	t.Setenv("OTEL_EXPORTER_OTLP_LOGS_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_METRICS_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_COMPRESSION", general)
	t.Setenv("OTEL_EXPORTER_OTLP_LOGS_COMPRESSION", logs)
	t.Setenv("OTEL_EXPORTER_OTLP_METRICS_COMPRESSION", metrics)
	shutdown, _, err := setup(Config{}, &bytes.Buffer{})
	if err != nil {
		t.Fatalf("setup: %v", err)
	}
	return shutdown
}

func emitCompressionTestSignals(t *testing.T, message string) {
	t.Helper()
	slog.Info(message)
	counter, err := MeterProvider().Meter("compression-test").Int64Counter("compression.counter")
	if err != nil {
		t.Fatalf("counter: %v", err)
	}
	counter.Add(context.Background(), 1)
}

func compressionTestRequests(t *testing.T, recorder *otlRecorder) (logs, metrics recordedOTLPRequest) {
	t.Helper()
	logRequests := recorder.forPath("/v1/logs")
	if len(logRequests) == 0 {
		t.Fatal("collector got no logs request")
	}
	metricRequests := recorder.forPath("/v1/metrics")
	if len(metricRequests) == 0 {
		t.Fatal("collector got no metrics request")
	}
	return logRequests[len(logRequests)-1], metricRequests[len(metricRequests)-1]
}

func TestEnvironmentExportsGzipByDefault(t *testing.T) {
	recorder := &otlRecorder{}
	collector := httptest.NewServer(http.HandlerFunc(recorder.serve))
	defer collector.Close()
	shutdown := compressionTestSetup(t, collector.URL, "", "", "")

	emitCompressionTestSignals(t, "compressed environment log")
	if err := shutdown(context.Background()); err != nil {
		t.Fatalf("shutdown: %v", err)
	}

	logs, metrics := compressionTestRequests(t, recorder)
	if logs.contentEncoding != "gzip" {
		t.Fatalf("logs content encoding = %q, want gzip", logs.contentEncoding)
	}
	if metrics.contentEncoding != "gzip" {
		t.Fatalf("metrics content encoding = %q, want gzip", metrics.contentEncoding)
	}
	var logExport collogpb.ExportLogsServiceRequest
	if err := proto.Unmarshal(logs.body, &logExport); err != nil {
		t.Fatalf("logs body is not a valid export: %v", err)
	}
	if len(logExport.ResourceLogs) == 0 {
		t.Fatal("logs export has no resource logs")
	}
	var metricExport colmetricpb.ExportMetricsServiceRequest
	if err := proto.Unmarshal(metrics.body, &metricExport); err != nil {
		t.Fatalf("metrics body is not a valid export: %v", err)
	}
	if len(metricExport.ResourceMetrics) == 0 {
		t.Fatal("metrics export has no resource metrics")
	}
}

func TestEnvironmentCompressionNoneDisablesGzip(t *testing.T) {
	recorder := &otlRecorder{}
	collector := httptest.NewServer(http.HandlerFunc(recorder.serve))
	defer collector.Close()
	shutdown := compressionTestSetup(t, collector.URL, "none", "", "")

	emitCompressionTestSignals(t, "plain environment log")
	if err := shutdown(context.Background()); err != nil {
		t.Fatalf("shutdown: %v", err)
	}

	logs, metrics := compressionTestRequests(t, recorder)
	if logs.contentEncoding != "" {
		t.Fatalf("logs content encoding = %q, want none", logs.contentEncoding)
	}
	if metrics.contentEncoding != "" {
		t.Fatalf("metrics content encoding = %q, want none", metrics.contentEncoding)
	}
	var logExport collogpb.ExportLogsServiceRequest
	if err := proto.Unmarshal(logs.body, &logExport); err != nil {
		t.Fatalf("plain logs body is not a valid export: %v", err)
	}
	var metricExport colmetricpb.ExportMetricsServiceRequest
	if err := proto.Unmarshal(metrics.body, &metricExport); err != nil {
		t.Fatalf("plain metrics body is not a valid export: %v", err)
	}
}

func TestEnvironmentUnknownCompressionKeepsItsEncoding(t *testing.T) {
	for _, tc := range []struct {
		name         string
		general      string
		logsValue    string
		metricsValue string
		wantLogs     string
		wantMetrics  string
	}{
		{"general unknown", "zstd", "", "", "gzip", "gzip"},
		{"general spaced none", " none", "", "", "gzip", ""},
		{"logs unknown", "", "zstd", "", "gzip", "gzip"},
		{"metrics unknown", "", "", "zstd", "gzip", "gzip"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := &otlRecorder{}
			collector := httptest.NewServer(http.HandlerFunc(recorder.serve))
			defer collector.Close()
			shutdown := compressionTestSetup(t, collector.URL, tc.general, tc.logsValue, tc.metricsValue)

			emitCompressionTestSignals(t, "unknown compression log")
			if err := shutdown(context.Background()); err != nil {
				t.Fatalf("shutdown: %v", err)
			}

			logs, metrics := compressionTestRequests(t, recorder)
			if logs.contentEncoding != tc.wantLogs {
				t.Fatalf("logs content encoding = %q, want %q", logs.contentEncoding, tc.wantLogs)
			}
			if metrics.contentEncoding != tc.wantMetrics {
				t.Fatalf("metrics content encoding = %q, want %q", metrics.contentEncoding, tc.wantMetrics)
			}
		})
	}
}

func TestEnvironmentSignalCompressionWinsOverTheGeneralSetting(t *testing.T) {
	cases := []struct {
		name         string
		logsValue    string
		metricsValue string
		wantLogs     string
		wantMetrics  string
	}{
		{"logs", "gzip", "", "gzip", ""},
		{"metrics", "", "gzip", "", "gzip"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			recorder := &otlRecorder{}
			collector := httptest.NewServer(http.HandlerFunc(recorder.serve))
			defer collector.Close()
			shutdown := compressionTestSetup(t, collector.URL, "none", tc.logsValue, tc.metricsValue)

			emitCompressionTestSignals(t, "signal compression log")
			if err := shutdown(context.Background()); err != nil {
				t.Fatalf("shutdown: %v", err)
			}

			logs, metrics := compressionTestRequests(t, recorder)
			if logs.contentEncoding != tc.wantLogs {
				t.Fatalf("logs content encoding = %q, want %q", logs.contentEncoding, tc.wantLogs)
			}
			if metrics.contentEncoding != tc.wantMetrics {
				t.Fatalf("metrics content encoding = %q, want %q", metrics.contentEncoding, tc.wantMetrics)
			}
		})
	}
}

func TestOTLPLogLeavesServiceAndVersionInTheResource(t *testing.T) {
	recorder := &otlRecorder{}
	collector := httptest.NewServer(http.HandlerFunc(recorder.serve))
	defer collector.Close()
	var stdout bytes.Buffer
	t.Setenv("LOG_FORMAT", "json")
	t.Setenv("LOG_LEVEL", "")
	t.Setenv("OTEL_SERVICE_NAME", "")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_LOGS_ENDPOINT", collector.URL+"/v1/logs")
	t.Setenv("OTEL_EXPORTER_OTLP_METRICS_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_COMPRESSION", "")
	t.Setenv("OTEL_EXPORTER_OTLP_LOGS_COMPRESSION", "")
	t.Setenv("OTEL_EXPORTER_OTLP_METRICS_COMPRESSION", "")
	shutdown, _, err := setup(Config{ServiceName: "test-service", Version: "test-version"}, &stdout)
	if err != nil {
		t.Fatalf("setup: %v", err)
	}

	slog.Info("exported plain")
	slog.Info("exported own", "service", "other-service", "version", "other-version")
	if err := shutdown(context.Background()); err != nil {
		t.Fatalf("shutdown: %v", err)
	}

	requests := recorder.forPath("/v1/logs")
	if len(requests) == 0 {
		t.Fatal("collector got no logs request")
	}
	seen := map[string]map[string][]string{}
	for _, request := range requests {
		var export collogpb.ExportLogsServiceRequest
		if err := proto.Unmarshal(request.body, &export); err != nil {
			t.Fatalf("logs body is not a valid export: %v", err)
		}
		for _, resourceLogs := range export.ResourceLogs {
			resourceAttrs := map[string]string{}
			for _, attr := range resourceLogs.GetResource().GetAttributes() {
				resourceAttrs[attr.GetKey()] = attr.GetValue().GetStringValue()
			}
			if resourceAttrs["service.name"] != "test-service" {
				t.Fatalf("resource service.name = %q", resourceAttrs["service.name"])
			}
			if resourceAttrs["service.version"] != "test-version" {
				t.Fatalf("resource service.version = %q", resourceAttrs["service.version"])
			}
			for _, scope := range resourceLogs.ScopeLogs {
				for _, record := range scope.LogRecords {
					attrs := map[string][]string{}
					for _, attr := range record.GetAttributes() {
						attrs[attr.GetKey()] = append(attrs[attr.GetKey()], attr.GetValue().GetStringValue())
					}
					seen[record.GetBody().GetStringValue()] = attrs
				}
			}
		}
	}
	plain, ok := seen["exported plain"]
	if !ok {
		t.Fatalf("exported records = %v, want the plain record", seen)
	}
	if len(plain["service"]) != 0 || len(plain["version"]) != 0 {
		t.Fatalf("plain record service attributes = %v, %v, want none", plain["service"], plain["version"])
	}
	own, ok := seen["exported own"]
	if !ok {
		t.Fatalf("exported records = %v, want the record with its own service attributes", seen)
	}
	if len(own["service"]) != 1 || own["service"][0] != "other-service" {
		t.Fatalf("own record service attributes = %v, want only other-service", own["service"])
	}
	if len(own["version"]) != 1 || own["version"][0] != "other-version" {
		t.Fatalf("own record version attributes = %v, want only other-version", own["version"])
	}

	lines := jsonLines(t, &stdout)
	if len(lines) != 2 {
		t.Fatalf("got %d stdout lines, want the two records", len(lines))
	}
	var plainLine bool
	for _, line := range lines {
		if line["msg"] != "exported plain" {
			continue
		}
		plainLine = true
		if line["service"] != "test-service" || line["version"] != "test-version" {
			t.Fatalf("stdout service fields = %v, %v", line["service"], line["version"])
		}
	}
	if !plainLine {
		t.Fatal("stdout did not get the plain record")
	}
}
