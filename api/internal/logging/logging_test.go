package logging

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"go.opentelemetry.io/otel/trace"
)

// Tests are sequential: they replace the process-wide default logger and
// environment.

func setupTestLogger(t *testing.T, stdout *bytes.Buffer, format string) func(context.Context) error {
	t.Helper()
	t.Setenv("LOG_FORMAT", format)
	t.Setenv("LOG_LEVEL", "")
	t.Setenv("OTEL_SERVICE_NAME", "")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_LOGS_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_METRICS_ENDPOINT", "")
	shutdown, _, err := setup(Config{}, stdout)
	if err != nil {
		t.Fatalf("setup: %v", err)
	}
	return shutdown
}

func jsonLines(t *testing.T, buf *bytes.Buffer) []map[string]any {
	t.Helper()
	var lines []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		if line == "" {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("log line is not JSON: %q: %v", line, err)
		}
		lines = append(lines, record)
	}
	return lines
}

func TestSetupJSONKeys(t *testing.T) {
	var buf bytes.Buffer
	setupTestLogger(t, &buf, "json")

	slog.Info("hello", "key", "value")

	lines := jsonLines(t, &buf)
	if len(lines) != 1 {
		t.Fatalf("expected 1 line, got %d", len(lines))
	}
	record := lines[0]
	if record["msg"] != "hello" {
		t.Errorf("msg = %v", record["msg"])
	}
	if record["level"] != "INFO" {
		t.Errorf("level = %v", record["level"])
	}
	if record["service"] != "go-cms" {
		t.Errorf("service = %v", record["service"])
	}
	if record["key"] != "value" {
		t.Errorf("key = %v", record["key"])
	}
	if _, ok := record["time"]; !ok {
		t.Error("time key missing")
	}
}

func TestSetupTextFormat(t *testing.T) {
	var buf bytes.Buffer
	setupTestLogger(t, &buf, "text")

	slog.Info("hello", "key", "value")

	out := buf.String()
	if !strings.Contains(out, "msg=hello") || !strings.Contains(out, "key=value") || !strings.Contains(out, "service=go-cms") {
		t.Errorf("text output missing parts: %q", out)
	}
	if json.Valid(buf.Bytes()) {
		t.Error("text output parses as JSON")
	}
}

func TestStdlibLogStructuredAfterSetup(t *testing.T) {
	var buf bytes.Buffer
	setupTestLogger(t, &buf, "json")

	log.Printf("stdlib %d", 42)

	lines := jsonLines(t, &buf)
	if len(lines) != 1 {
		t.Fatalf("expected 1 line, got %d", len(lines))
	}
	if !strings.Contains(lines[0]["msg"].(string), "stdlib 42") {
		t.Errorf("msg = %v", lines[0]["msg"])
	}
	if lines[0]["service"] != "go-cms" {
		t.Errorf("service = %v", lines[0]["service"])
	}
}

func testApp() *fiber.App {
	app := fiber.New(fiber.Config{ErrorHandler: fiber.DefaultErrorHandler})
	app.Use(RequestLogger(RequestLogAll))
	app.Get("/healthz", func(c fiber.Ctx) error { return c.SendString("ok") })
	app.Get("/ok/:id", func(c fiber.Ctx) error { return c.SendString("ok") })
	app.Get("/bad", func(c fiber.Ctx) error { return c.SendStatus(fiber.StatusBadRequest) })
	app.Get("/broken", func(c fiber.Ctx) error { return fiber.NewError(fiber.StatusInternalServerError, "boom") })
	return app
}

func request(t *testing.T, app *fiber.App, path string, headers map[string]string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("app.Test: %v", err)
	}
	_ = resp.Body.Close()
}

func TestRequestLogNoSecrets(t *testing.T) {
	var buf bytes.Buffer
	setupTestLogger(t, &buf, "json")

	request(t, testApp(), "/ok/42?token=supersecretquery", map[string]string{
		"Authorization": "Bearer supersecretauth",
		"Cookie":        "session=supersecretcookie",
		"User-Agent":    "test-agent",
	})

	lines := jsonLines(t, &buf)
	if len(lines) != 1 {
		t.Fatalf("expected 1 line, got %d", len(lines))
	}
	record := lines[0]
	if record["path"] != "/ok/42" {
		t.Errorf("path = %v", record["path"])
	}
	if record["route"] != "/ok/:id" {
		t.Errorf("route = %v", record["route"])
	}
	if record["status"].(float64) != 200 {
		t.Errorf("status = %v", record["status"])
	}
	if record["user_agent"] != "test-agent" {
		t.Errorf("user_agent = %v", record["user_agent"])
	}
	for _, key := range []string{"method", "duration_ms", "bytes", "request_id", "client_ip"} {
		if _, ok := record[key]; !ok {
			t.Errorf("%s key missing", key)
		}
	}
	if strings.Contains(buf.String(), "supersecret") {
		t.Error("log line leaks a secret")
	}
}

func TestRequestLogModes(t *testing.T) {
	for _, tc := range []struct {
		name  string
		mode  RequestLog
		want  map[string]bool
		count int
	}{
		{"all", RequestLogAll, map[string]bool{"/ok": true, "/missing": true, "/broken": true, "/slow": true}, 4},
		{"problems", RequestLogProblems, map[string]bool{"/missing": true, "/broken": true, "/slow": true}, 3},
		{"none", RequestLogNone, map[string]bool{}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			setupTestLogger(t, &buf, "json")
			now := time.Now()
			previousNow := requestNow
			requestNow = func() time.Time { return now }
			t.Cleanup(func() { requestNow = previousNow })

			app := fiber.New(fiber.Config{ErrorHandler: fiber.DefaultErrorHandler})
			app.Use(RequestLogger(tc.mode))
			app.Get("/ok", func(c fiber.Ctx) error { return c.SendString("ok") })
			app.Get("/slow", func(c fiber.Ctx) error {
				now = now.Add(slowRequestDuration)
				return c.SendString("slow")
			})
			app.Get("/broken", func(c fiber.Ctx) error { return fiber.NewError(fiber.StatusInternalServerError, "boom") })
			for _, path := range []string{"/ok", "/missing", "/broken", "/slow"} {
				request(t, app, path, nil)
			}

			lines := jsonLines(t, &buf)
			if len(lines) != tc.count {
				t.Fatalf("got %d request lines, want %d: %q", len(lines), tc.count, buf.String())
			}
			for _, line := range lines {
				path, _ := line["path"].(string)
				if !tc.want[path] {
					t.Errorf("unexpected request line for %s", path)
				}
				if line["msg"] != "request" {
					t.Errorf("line msg = %v, want request", line["msg"])
				}
				if path == "/slow" && line["duration_ms"].(float64) != 1000 {
					t.Errorf("slow duration_ms = %v, want 1000", line["duration_ms"])
				}
			}
		})
	}
}

func TestRequestLogProblemsKeepsAFastRefusal(t *testing.T) {
	var buf bytes.Buffer
	setupTestLogger(t, &buf, "json")
	previousNow := requestNow
	now := time.Now()
	requestNow = func() time.Time { return now }
	t.Cleanup(func() { requestNow = previousNow })

	app := fiber.New()
	app.Use(RequestLogger(RequestLogProblems))
	app.Get("/moved", func(c fiber.Ctx) error { return c.SendStatus(399) })
	app.Get("/refused", func(c fiber.Ctx) error { return c.SendStatus(fiber.StatusBadRequest) })
	request(t, app, "/moved", nil)
	request(t, app, "/refused", nil)

	lines := jsonLines(t, &buf)
	if len(lines) != 1 || lines[0]["path"] != "/refused" {
		t.Fatalf("got %q, want only the refusal", buf.String())
	}
}

func TestRequestLogProblemsLeavesALongStreamOut(t *testing.T) {
	var buf bytes.Buffer
	setupTestLogger(t, &buf, "json")
	var clock atomic.Int64
	previousNow := requestNow
	requestNow = func() time.Time { return time.Unix(0, clock.Load()) }
	t.Cleanup(func() { requestNow = previousNow })

	answered := make(chan struct{})
	app := fiber.New()
	app.Use(func(c fiber.Ctx) error {
		defer close(answered)
		return c.Next()
	})
	app.Use(RequestLogger(RequestLogProblems))
	app.Get("/events", func(c fiber.Ctx) error {
		return c.SendStreamWriter(func(w *bufio.Writer) {
			<-answered
			clock.Add(int64(2 * slowRequestDuration))
			_, _ = w.WriteString("data: event\n\n")
		})
	})
	request(t, app, "/events", nil)

	if lines := jsonLines(t, &buf); len(lines) != 0 {
		t.Fatalf("got %q, want no record of a stream that stayed open", buf.String())
	}
}

func TestRequestLogProblemsCountsSlowEventStreamSetup(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		want   int
	}{
		{"slow setup success", fiber.StatusOK, 1},
		{"client error", fiber.StatusBadRequest, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			setupTestLogger(t, &buf, "json")
			now := time.Now()
			previousNow := requestNow
			requestNow = func() time.Time { return now }
			t.Cleanup(func() { requestNow = previousNow })

			app := fiber.New(fiber.Config{ErrorHandler: fiber.DefaultErrorHandler})
			app.Use(RequestLogger(RequestLogProblems))
			app.Get("/events", func(c fiber.Ctx) error {
				c.Status(tc.status)
				c.Set(fiber.HeaderContentType, "text/event-stream; charset=utf-8")
				now = now.Add(slowRequestDuration)
				return c.SendStreamWriter(func(w *bufio.Writer) {
					_, _ = w.WriteString("data: event\n\n")
				})
			})
			request(t, app, "/events", nil)

			lines := jsonLines(t, &buf)
			if len(lines) != tc.want {
				t.Fatalf("got %d request lines, want %d: %q", len(lines), tc.want, buf.String())
			}
		})
	}
}

func TestRequestLogLevelsAndHealthz(t *testing.T) {
	var buf bytes.Buffer
	setupTestLogger(t, &buf, "json")
	app := testApp()

	request(t, app, "/healthz", nil)
	request(t, app, "/ok/1", nil)
	request(t, app, "/bad", nil)
	request(t, app, "/broken", nil)

	lines := jsonLines(t, &buf)
	if len(lines) != 3 {
		t.Fatalf("expected 3 lines (/healthz skipped), got %d: %q", len(lines), buf.String())
	}
	levels := []string{"INFO", "WARN", "ERROR"}
	for i, want := range levels {
		if lines[i]["level"] != want {
			t.Errorf("line %d level = %v, want %s", i, lines[i]["level"], want)
		}
	}
	if lines[2]["status"].(float64) != 500 {
		t.Errorf("error line status = %v", lines[2]["status"])
	}
}

func TestOTLPEndpointFansOut(t *testing.T) {
	var mu sync.Mutex
	var received [][]byte
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := readOTLPBody(r)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mu.Lock()
		received = append(received, body)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer collector.Close()

	var buf bytes.Buffer
	t.Setenv("LOG_FORMAT", "json")
	t.Setenv("LOG_LEVEL", "")
	t.Setenv("OTEL_SERVICE_NAME", "")
	t.Setenv("OTEL_EXPORTER_OTLP_LOGS_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_METRICS_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", collector.URL)
	shutdown, _, err := setup(Config{}, &buf)
	if err != nil {
		t.Fatalf("setup: %v", err)
	}

	slog.Info("otlp-test-message")
	if err := shutdown(context.Background()); err != nil {
		t.Fatalf("shutdown: %v", err)
	}

	found := false
	mu.Lock()
	for _, body := range received {
		if bytes.Contains(body, []byte("otlp-test-message")) {
			found = true
		}
	}
	mu.Unlock()
	if !found {
		t.Fatal("collector received no log payload containing the message")
	}
	if !strings.Contains(buf.String(), "otlp-test-message") {
		t.Error("stdout did not get the record")
	}
}

func TestOTLPEndpointExportsMetrics(t *testing.T) {
	var mu sync.Mutex
	var received [][]byte
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := readOTLPBody(r)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mu.Lock()
		received = append(received, body)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer collector.Close()

	var buf bytes.Buffer
	t.Setenv("LOG_FORMAT", "json")
	t.Setenv("LOG_LEVEL", "")
	t.Setenv("OTEL_SERVICE_NAME", "")
	t.Setenv("OTEL_EXPORTER_OTLP_LOGS_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_METRICS_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", collector.URL)
	shutdown, _, err := setup(Config{}, &buf)
	if err != nil {
		t.Fatalf("setup: %v", err)
	}
	provider := MeterProvider()
	if provider == nil {
		t.Fatal("MeterProvider is nil with an OTLP endpoint")
	}
	counter, err := provider.Meter("gocms/api/logging-test").Int64Counter("cms.test.counter")
	if err != nil {
		t.Fatalf("counter: %v", err)
	}
	counter.Add(context.Background(), 1)
	if err := shutdown(context.Background()); err != nil {
		t.Fatalf("shutdown: %v", err)
	}

	found := false
	mu.Lock()
	for _, body := range received {
		if bytes.Contains(body, []byte("cms.test.counter")) {
			found = true
		}
	}
	mu.Unlock()
	if !found {
		t.Fatal("collector received no metrics payload containing the counter")
	}
}

func TestNoExporterWithoutEndpoint(t *testing.T) {
	var buf bytes.Buffer
	shutdown := setupTestLogger(t, &buf, "json")

	slog.Info("stdout only")
	if err := shutdown(context.Background()); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	if !strings.Contains(buf.String(), "stdout only") {
		t.Error("stdout did not get the record")
	}
	if MeterProvider() == nil {
		t.Error("MeterProvider is nil; instruments must exist before a connection")
	}
}

func TestSetupInvalidValues(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_LOGS_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_METRICS_ENDPOINT", "")
	if _, _, err := setup(Config{Format: "xml"}, &bytes.Buffer{}); err == nil {
		t.Error("expected error for unknown format")
	}
	if _, _, err := setup(Config{Format: "json", Level: "shout"}, &bytes.Buffer{}); err == nil {
		t.Error("expected error for unknown level")
	}
}

func TestSetupWarnsAboutUnknownCompression(t *testing.T) {
	endpointKeys := []string{"OTEL_EXPORTER_OTLP_ENDPOINT", "OTEL_EXPORTER_OTLP_LOGS_ENDPOINT", "OTEL_EXPORTER_OTLP_METRICS_ENDPOINT"}
	compressionKeys := []string{"OTEL_EXPORTER_OTLP_COMPRESSION", "OTEL_EXPORTER_OTLP_LOGS_COMPRESSION", "OTEL_EXPORTER_OTLP_METRICS_COMPRESSION"}
	for _, tc := range []struct {
		name        string
		endpoints   map[string]string
		compression map[string]string
		want        []string
	}{
		{
			"one general warning for both signals",
			map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": "general"},
			map[string]string{"OTEL_EXPORTER_OTLP_COMPRESSION": "zstd"},
			[]string{"OTEL_EXPORTER_OTLP_COMPRESSION"},
		},
		{
			"one warning for each signal variable",
			map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": "general"},
			map[string]string{"OTEL_EXPORTER_OTLP_LOGS_COMPRESSION": "zstd", "OTEL_EXPORTER_OTLP_METRICS_COMPRESSION": "zstd"},
			[]string{"OTEL_EXPORTER_OTLP_LOGS_COMPRESSION", "OTEL_EXPORTER_OTLP_METRICS_COMPRESSION"},
		},
		{
			"a signal value leaves the general setting out for that signal",
			map[string]string{"OTEL_EXPORTER_OTLP_LOGS_ENDPOINT": "logs"},
			map[string]string{"OTEL_EXPORTER_OTLP_COMPRESSION": "zstd", "OTEL_EXPORTER_OTLP_LOGS_COMPRESSION": "none"},
			nil,
		},
		{
			"spaced none warns through the logs exporter",
			map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": "general"},
			map[string]string{"OTEL_EXPORTER_OTLP_COMPRESSION": " none"},
			[]string{"OTEL_EXPORTER_OTLP_COMPRESSION"},
		},
		{
			"spaced none is none for metrics only",
			map[string]string{"OTEL_EXPORTER_OTLP_METRICS_ENDPOINT": "metrics"},
			map[string]string{"OTEL_EXPORTER_OTLP_COMPRESSION": " none"},
			nil,
		},
		{
			"no endpoint no warning",
			nil,
			map[string]string{"OTEL_EXPORTER_OTLP_COMPRESSION": "zstd"},
			nil,
		},
		{
			"unknown for logs beside a general none",
			map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": "general"},
			map[string]string{"OTEL_EXPORTER_OTLP_COMPRESSION": "none", "OTEL_EXPORTER_OTLP_LOGS_COMPRESSION": "zstd"},
			[]string{"OTEL_EXPORTER_OTLP_LOGS_COMPRESSION=none"},
		},
		{
			"gzip and none need no warning",
			map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": "general"},
			map[string]string{"OTEL_EXPORTER_OTLP_COMPRESSION": "gzip", "OTEL_EXPORTER_OTLP_LOGS_COMPRESSION": "none"},
			nil,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := &otlRecorder{}
			collector := httptest.NewServer(http.HandlerFunc(recorder.serve))
			defer collector.Close()
			for _, key := range endpointKeys {
				t.Setenv(key, "")
			}
			for _, key := range compressionKeys {
				t.Setenv(key, "")
			}
			for key, kind := range tc.endpoints {
				value := collector.URL
				switch kind {
				case "logs":
					value += "/v1/logs"
				case "metrics":
					value += "/v1/metrics"
				}
				t.Setenv(key, value)
			}
			for key, value := range tc.compression {
				t.Setenv(key, value)
			}
			t.Setenv("LOG_FORMAT", "json")
			t.Setenv("LOG_LEVEL", "")
			t.Setenv("OTEL_SERVICE_NAME", "")

			var buf bytes.Buffer
			shutdown, _, err := setup(Config{}, &buf)
			if err != nil {
				t.Fatalf("setup: %v", err)
			}
			if err := shutdown(context.Background()); err != nil {
				t.Fatalf("shutdown: %v", err)
			}

			var warnings []map[string]any
			for _, line := range jsonLines(t, &buf) {
				if line["event"] == "monitoring.unknown_compression" {
					warnings = append(warnings, line)
				}
			}
			if len(warnings) != len(tc.want) {
				t.Fatalf("got %d compression warnings, want %d: %q", len(warnings), len(tc.want), buf.String())
			}
			for i, want := range tc.want {
				variable, used, named := strings.Cut(want, "=")
				if !named {
					used = "gzip"
				}
				if warnings[i]["msg"] != "unknown OTLP compression value is ignored" {
					t.Errorf("warning %d msg = %v", i, warnings[i]["msg"])
				}
				if warnings[i]["used"] != used {
					t.Errorf("warning %d used = %v, want %s", i, warnings[i]["used"], used)
				}
				if warnings[i]["variable"] != variable {
					t.Errorf("warning %d variable = %v, want %s", i, warnings[i]["variable"], variable)
				}
			}
			if strings.Contains(buf.String(), "zstd") || strings.Contains(buf.String(), `" none"`) {
				t.Errorf("output repeats the compression value: %q", buf.String())
			}
		})
	}
}

func TestSecretIsRedacted(t *testing.T) {
	var buf bytes.Buffer
	setupTestLogger(t, &buf, "json")
	slog.Info("config", "hook", Secret("https://hooks.example.test/s3cr3t"))
	if strings.Contains(buf.String(), "s3cr3t") || !strings.Contains(buf.String(), `"hook":"[redacted]"`) {
		t.Fatalf("log = %q, want the secret redacted", buf.String())
	}
}

func TestFromContextCarriesRequestID(t *testing.T) {
	var buf bytes.Buffer
	setupTestLogger(t, &buf, "json")
	app := fiber.New()
	app.Use(RequestLogger(RequestLogAll))
	app.Get("/work", func(c fiber.Ctx) error {
		FromContext(c.Context()).Info("inside handler")
		return c.SendStatus(fiber.StatusNoContent)
	})
	req := httptest.NewRequest(http.MethodGet, "/work", nil)
	req.Header.Set(requestIDHeader, "ctx-request-1")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	_ = resp.Body.Close()
	for _, line := range jsonLines(t, &buf) {
		if line["msg"] == "inside handler" {
			if line["request_id"] != "ctx-request-1" {
				t.Fatalf("handler log request_id = %v", line["request_id"])
			}
			return
		}
	}
	t.Fatalf("no handler log line in %q", buf.String())
}

func TestTraceIDsAddedUnderASpan(t *testing.T) {
	var buf bytes.Buffer
	setupTestLogger(t, &buf, "json")
	traceID, _ := trace.TraceIDFromHex("4bf92f3577b34da6a3ce929d0e0e4736")
	spanID, _ := trace.SpanIDFromHex("00f067aa0ba902b7")
	ctx := trace.ContextWithSpanContext(context.Background(), trace.NewSpanContext(trace.SpanContextConfig{TraceID: traceID, SpanID: spanID, TraceFlags: trace.FlagsSampled}))
	slog.InfoContext(ctx, "traced")
	slog.Info("untraced")
	lines := jsonLines(t, &buf)
	if len(lines) != 2 || lines[0]["trace_id"] != traceID.String() || lines[0]["span_id"] != spanID.String() {
		t.Fatalf("traced line = %v", lines)
	}
	if _, ok := lines[1]["trace_id"]; ok {
		t.Fatalf("untraced line has a trace_id: %v", lines[1])
	}
}

func TestSecretIsRedactedByFmt(t *testing.T) {
	s := Secret("s3cr3t")
	got := fmt.Sprintf("%v %s %q %+v %#v %x", s, s, s, struct{ Key Secret }{s}, s, s) + s.String()
	if strings.Contains(got, "s3cr3t") || strings.Contains(got, "73336372337") {
		t.Fatalf("formatted secret = %q, want it redacted", got)
	}
}

// Streamed responses must reach the client while the writer is still running.
// Reading Response().Body() for the byte count would drain and close the body
// stream, turning the stream into one buffered response at end of stream.
func TestRequestLogKeepsStreamedResponse(t *testing.T) {
	var buf bytes.Buffer
	setupTestLogger(t, &buf, "json")

	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseWriter := func() { releaseOnce.Do(func() { close(release) }) }
	app := fiber.New(fiber.Config{ErrorHandler: fiber.DefaultErrorHandler})
	app.Use(RequestLogger(RequestLogAll))
	app.Get("/stream", func(c fiber.Ctx) error {
		return c.SendStreamWriter(func(w *bufio.Writer) {
			if _, err := w.WriteString("first\n"); err != nil {
				return
			}
			if err := w.Flush(); err != nil {
				return
			}
			<-release
			_, _ = w.WriteString("second\n")
			_ = w.Flush()
		})
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	go func() { _ = app.Listener(ln) }()
	t.Cleanup(func() { _ = app.Shutdown() })
	// Unblock the writer before Shutdown so a regression fails on the client
	// timeout instead of leaving a stuck handler goroutine.
	t.Cleanup(releaseWriter)

	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Get("http://" + ln.Addr().String() + "/stream")
	if err != nil {
		t.Fatalf("get stream: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	reader := bufio.NewReader(resp.Body)
	line, err := reader.ReadString('\n')
	if err != nil {
		t.Fatalf("read first chunk while writer still running: %v", err)
	}
	if line != "first\n" {
		t.Fatalf("first chunk = %q", line)
	}

	if !strings.Contains(buf.String(), `"path":"/stream"`) {
		t.Fatal("no /stream request log line while the writer was still running")
	}

	releaseWriter()
	rest, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("read rest: %v", err)
	}
	if string(rest) != "second\n" {
		t.Fatalf("rest = %q", rest)
	}

	var found bool
	for _, record := range jsonLines(t, &buf) {
		if record["path"] != "/stream" {
			continue
		}
		found = true
		if record["bytes"].(float64) != -1 {
			t.Fatalf("stream log bytes = %v, want -1", record["bytes"])
		}
	}
	if !found {
		t.Fatal("no /stream request log line")
	}
}

func TestSecretMarshalText(t *testing.T) {
	got, err := Secret("hunter2").MarshalText()
	if err != nil || string(got) != "[redacted]" {
		t.Fatalf("MarshalText = %q, %v, want [redacted]", got, err)
	}
}

func TestPathHidesPreviewTokensInEverySpelling(t *testing.T) {
	for _, path := range []string{
		"/preview/lp_1/", "/Preview/lp_1", "/preview/lp_1/section/a", "//preview//lp_1/", "/preview%2flp_1/", "/preview\\lp_1/", "/%70review/lp_1/",
		"/%2570review/lp_1/", "/%%370review/lp_1/", "/%25%37%30review/lp_1/", "/pre%09view/lp_1/", "/a/../preview/lp_1/", "/a/%2e%2e/preview/lp_1%/", "/./preview/%2E/lp_1/",
		"/preview/lp_1/../../about/", "/preview/lp_1/..", "/a/../preview/lp_1/%2e%2e/%2E%2e/about/", "/preview/../preview/lp_1/../",
		// The site counts an empty segment when it resolves "..", and redirects
		// to joined slashes, so what follows "preview" stays hidden after "..".
		"/preview/%2F../lp_1/", "/preview/%5C../lp_1/", "/preview/%09/..%2Flp_1/", "/preview/%09%2F../lp_1/%FF%2F../", "/preview/../about/",
		// After "..", anything that follows any "preview" segment is hidden.
		"/x%2Fy/%2E%2E/preview/lp_1/", "/x%2Fy/../preview/lp_1/", "/x%5Cy/%2E%2E/preview/lp_1/", "/a/preview/lp_1/../",
	} {
		if got := Path(path); got != "/preview/[redacted]/" {
			t.Errorf("Path(%q) = %q, want the token replaced", path, got)
		}
	}
	for _, path := range []string{"/", "/preview/", "/preview/..", "/previews/lp_1/", "/blog/preview/lp_1/", "/About//%D7%A9/", "/50%/", "/%", "/%2", "/%zz/", ""} {
		if got := Path(path); got != path {
			t.Errorf("Path(%q) = %q, want it unchanged", path, got)
		}
	}
}

func TestEnvironmentConfiguresMonitoringWithAnyOTLPMonitorEndpoint(t *testing.T) {
	for _, key := range []string{"OTEL_EXPORTER_OTLP_ENDPOINT", "OTEL_EXPORTER_OTLP_LOGS_ENDPOINT", "OTEL_EXPORTER_OTLP_METRICS_ENDPOINT"} {
		t.Run(key, func(t *testing.T) {
			t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
			t.Setenv("OTEL_EXPORTER_OTLP_LOGS_ENDPOINT", "")
			t.Setenv("OTEL_EXPORTER_OTLP_METRICS_ENDPOINT", "")
			if EnvironmentConfiguresMonitoring() {
				t.Fatal("no endpoint configures monitoring")
			}
			t.Setenv(key, "http://collector.example")
			if !EnvironmentConfiguresMonitoring() {
				t.Fatal(key + " does not configure monitoring")
			}
		})
	}
}
