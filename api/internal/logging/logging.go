// Package logging configures structured logs for the CMS server.
package logging

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"os"
	"runtime/debug"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/contrib/bridges/otelslog"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	otellog "go.opentelemetry.io/otel/sdk/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"
)

// Config configures the server's log output. Empty fields use their
// environment or default values.
type Config struct {
	Format      string
	Level       string
	ServiceName string
	Version     string
}

// Setup installs the default structured logger. When an OTLP endpoint is
// configured, the returned shutdown function flushes and stops its exporter.
func Setup(cfg Config) (shutdown func(context.Context) error, monitor *Monitor, err error) {
	return setup(cfg, os.Stdout)
}

func setup(cfg Config, stdout io.Writer) (func(context.Context) error, *Monitor, error) {
	format := strings.ToLower(strings.TrimSpace(cfg.Format))
	if format == "" {
		format = getenv("LOG_FORMAT", "json")
	}
	levelText := strings.ToLower(strings.TrimSpace(cfg.Level))
	if levelText == "" {
		levelText = getenv("LOG_LEVEL", "info")
	}
	service := strings.TrimSpace(cfg.ServiceName)
	if service == "" {
		service = getenv("OTEL_SERVICE_NAME", "go-cms")
	}
	version := cfg.Version
	if version == "" {
		version = buildVersion()
	}

	level, err := parseLevel(levelText)
	if err != nil {
		return nil, nil, err
	}
	handlerOptions := &slog.HandlerOptions{Level: slog.LevelDebug}
	var stdoutHandler slog.Handler
	switch format {
	case "json":
		stdoutHandler = slog.NewJSONHandler(stdout, handlerOptions)
	case "text":
		stdoutHandler = slog.NewTextHandler(stdout, handlerOptions)
	default:
		return nil, nil, fmt.Errorf("LOG_FORMAT must be json or text")
	}

	attrs := []slog.Attr{slog.String("service", service)}
	if version != "" {
		attrs = append(attrs, slog.String("version", version))
	}
	// Only to stdout: a failed export that is itself exported fails again, without end.
	stdoutOnly := slog.New(levelHandler{min: level, next: stdoutHandler}.WithAttrs(attrs))
	otel.SetErrorHandler(otel.ErrorHandlerFunc(func(err error) {
		stdoutOnly.Warn("monitoring export problem", "event", "monitoring.export_problem", "err", err)
	}))

	monitor := newMonitor()
	instanceID := configuredInstanceID()
	if instanceID == "" {
		instanceID = uuid.NewString()
	}
	resourceAttrs := []attribute.KeyValue{semconv.ServiceName(service), semconv.ServiceInstanceID(instanceID)}
	if version != "" {
		resourceAttrs = append(resourceAttrs, semconv.ServiceVersion(version))
	}
	otelResource := resource.NewWithAttributes(semconv.SchemaURL, resourceAttrs...)

	monitor.resource = otelResource
	swappable := newSwappableLogHandler(&monitor.logState)
	handlers := []slog.Handler{contextHandler{next: stdoutHandler}.WithAttrs(attrs), swappable}
	if otlpLogsEndpointConfigured() {
		exporter, watcher, err := newMonitoringLogExporter(context.Background(), true)
		if err != nil {
			return nil, nil, errLogsExporter
		}
		logProvider := otellog.NewLoggerProvider(
			otellog.WithProcessor(otellog.NewBatchProcessor(&statusLogExporter{exporter: exporter, status: monitor.logs.Load(), watcher: watcher})),
			otellog.WithResource(otelResource),
		)

		testExporter, testWatcher, err := newMonitoringLogExporter(context.Background(), false)
		if err != nil {
			return nil, nil, errLogsExporter
		}
		testProcessor := &captureProcessor{exporter: &statusLogExporter{exporter: testExporter, status: monitor.logs.Load(), watcher: testWatcher}}
		testProvider := otellog.NewLoggerProvider(
			otellog.WithProcessor(testProcessor),
			otellog.WithResource(otelResource),
		)
		state := &logExportState{
			handler:  otelslog.NewHandler("gocms/api", otelslog.WithLoggerProvider(logProvider)),
			provider: logProvider,
			test: &monitorTest{
				logger:    testProvider.Logger("gocms/api"),
				processor: testProcessor,
				provider:  testProvider,
			},
		}
		monitor.logState.Store(state)
		monitor.test.Store(state.test)
	}
	if otlpMetricsEndpointConfigured() {
		client, watcher := newOTLPHTTPClient("METRICS", metricsPartialSuccess)
		compression := otlpmetrichttp.NoCompression
		if otlGzip("METRICS") {
			compression = otlpmetrichttp.GzipCompression
		}
		exporter, err := otlpmetrichttp.New(context.Background(), otlpmetrichttp.WithHTTPClient(client), otlpmetrichttp.WithCompression(compression))
		if err != nil {
			return nil, nil, errMetricsExporter
		}
		meterProvider := sdkmetric.NewMeterProvider(
			sdkmetric.WithReader(sdkmetric.NewPeriodicReader(&statusMetricExporter{exporter: exporter, status: monitor.metrics.Load(), watcher: watcher})),
			sdkmetric.WithResource(otelResource),
		)
		monitor.metricState.Store(&metricExportState{provider: meterProvider})
	}
	otel.SetMeterProvider(monitor.meterProvider())

	var handler slog.Handler
	if len(handlers) == 1 {
		handler = handlers[0]
	} else {
		handler = slog.NewMultiHandler(handlers...)
	}
	handler = levelHandler{min: level, next: handler}
	slog.SetDefault(slog.New(handler))
	for _, ignored := range ignoredCompressions() {
		slog.Warn("unknown OTLP compression value is ignored", "event", "monitoring.unknown_compression", "variable", ignored.variable, "used", ignored.used)
	}
	// SetDefault also exports what the standard log package writes. net/http
	// uses it to report a broken answer of the monitoring service itself.
	log.SetOutput(slog.NewLogLogger(stdoutOnly.Handler(), slog.LevelInfo).Writer())

	processMonitor.Store(monitor)
	return func(ctx context.Context) error {
		shutdownCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		logState := monitor.logState.Swap(nil)
		monitor.test.Store(nil)
		metricState := monitor.metricState.Swap(nil)
		provider := monitor.meterProvider()
		otel.SetMeterProvider(provider)
		return errors.Join(monitor.tellMeterProvider(provider), shutdownLogState(shutdownCtx, logState), shutdownMetricState(shutdownCtx, metricState))
	}, monitor, nil
}

func configuredInstanceID() string {
	environment, err := resource.New(context.Background(), resource.WithFromEnv())
	if err != nil && !errors.Is(err, resource.ErrPartialResource) {
		return ""
	}
	for _, attr := range environment.Attributes() {
		if attr.Key == semconv.ServiceInstanceIDKey {
			return strings.TrimSpace(attr.Value.AsString())
		}
	}
	return ""
}

// The exporters' own errors hold the whole address, which may contain a key.
var (
	errLogsExporter    = errors.New("the logs exporter did not start: check OTEL_EXPORTER_OTLP_LOGS_ENDPOINT or OTEL_EXPORTER_OTLP_ENDPOINT; a certificate setting needs an https:// address")
	errMetricsExporter = errors.New("the metrics exporter did not start: check OTEL_EXPORTER_OTLP_METRICS_ENDPOINT or OTEL_EXPORTER_OTLP_ENDPOINT; a certificate setting needs an https:// address")
)

func getenv(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func parseLevel(value string) (slog.Level, error) {
	switch value {
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "warn":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	}
	return slog.LevelInfo, fmt.Errorf("LOG_LEVEL must be debug, info, warn or error")
}

func otlpLogsEndpointConfigured() bool {
	return os.Getenv("OTEL_EXPORTER_OTLP_LOGS_ENDPOINT") != "" || os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT") != ""
}

func otlpMetricsEndpointConfigured() bool {
	return os.Getenv("OTEL_EXPORTER_OTLP_METRICS_ENDPOINT") != "" || os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT") != ""
}

// EnvironmentConfiguresMonitoring reports whether any OTLP endpoint variable
// chooses the monitoring service. Then the server keeps the environment's
// exporters and a stored connection neither applies nor can connect.
func EnvironmentConfiguresMonitoring() bool {
	return otlpLogsEndpointConfigured() || otlpMetricsEndpointConfigured()
}

func buildVersion() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	if info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	for _, setting := range info.Settings {
		if setting.Key == "vcs.revision" {
			return setting.Value
		}
	}
	return ""
}

type levelHandler struct {
	min  slog.Level
	next slog.Handler
}

func (h levelHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return level >= h.min && h.next.Enabled(ctx, level)
}

func (h levelHandler) Handle(ctx context.Context, record slog.Record) error {
	if !h.Enabled(ctx, record.Level) {
		return nil
	}
	return h.next.Handle(ctx, record)
}

func (h levelHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return levelHandler{min: h.min, next: h.next.WithAttrs(attrs)}
}

func (h levelHandler) WithGroup(name string) slog.Handler {
	return levelHandler{min: h.min, next: h.next.WithGroup(name)}
}
