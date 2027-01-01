package logging

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/contrib/bridges/otelslog"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploghttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"
	"go.opentelemetry.io/otel/sdk/instrumentation"
	otellog "go.opentelemetry.io/otel/sdk/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// ExporterConfig is the stored monitoring connection. A nil config turns both
// exporters off. Transport carries the dial-time address checks; no proxy or
// redirect is added here.
type ExporterConfig struct {
	Address    string
	HeaderName string
	Key        Secret
	Logs       bool
	Metrics    bool
	Transport  http.RoundTripper
}

type logExportState struct {
	handler  slog.Handler
	provider *otellog.LoggerProvider
	test     *monitorTest
}

type metricExportState struct {
	provider *sdkmetric.MeterProvider
}

type logHandlerOperation struct {
	group string
	attrs []slog.Attr
}

// swappableLogHandler is the always-present part of the default handler whose
// OTLP half is empty until a connection is connected. With the empty state it
// copies, queues and sends nothing.
type swappableLogHandler struct {
	state *atomic.Pointer[logExportState]
	ops   []logHandlerOperation
}

func newSwappableLogHandler(state *atomic.Pointer[logExportState]) *swappableLogHandler {
	return &swappableLogHandler{state: state}
}

func (h *swappableLogHandler) Enabled(ctx context.Context, level slog.Level) bool {
	state := h.state.Load()
	return state != nil && state.handler.Enabled(ctx, level)
}

func (h *swappableLogHandler) Handle(ctx context.Context, record slog.Record) error {
	state := h.state.Load()
	if state == nil {
		return nil
	}
	handler := state.handler
	for _, op := range h.ops {
		if op.group != "" {
			handler = handler.WithGroup(op.group)
		} else {
			handler = handler.WithAttrs(op.attrs)
		}
	}
	return handler.Handle(ctx, record)
}

func (h *swappableLogHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	out := *h
	out.ops = append(append([]logHandlerOperation{}, h.ops...), logHandlerOperation{attrs: attrs})
	return &out
}

func (h *swappableLogHandler) WithGroup(name string) slog.Handler {
	out := *h
	out.ops = append(append([]logHandlerOperation{}, h.ops...), logHandlerOperation{group: name})
	return &out
}

var processMonitor atomic.Pointer[Monitor]

// MeterProvider returns the process-wide meter provider. Before a connection
// it is a no-op provider, so instruments can exist without collecting or
// exporting anything.
func MeterProvider() metric.MeterProvider {
	monitor := processMonitor.Load()
	if monitor == nil {
		return nil
	}
	return monitor.meterProvider()
}

func (m *Monitor) meterProvider() metric.MeterProvider {
	state := m.metricState.Load()
	if state == nil {
		return noop.NewMeterProvider()
	}
	return state.provider
}

// OnMeterProvider registers one follower of exporter swaps. The callback runs
// at once with the current provider and again after each swap.
func (m *Monitor) OnMeterProvider(follow func(metric.MeterProvider) error) error {
	if m == nil || follow == nil {
		return nil
	}
	m.metricListenersMu.Lock()
	defer m.metricListenersMu.Unlock()
	m.metricListeners = append(m.metricListeners, follow)
	return follow(m.meterProvider())
}

// tellMeterProvider keeps the lock while it calls, so a registration that runs
// at the same time can't leave its follower on the previous provider.
func (m *Monitor) tellMeterProvider(provider metric.MeterProvider) error {
	m.metricListenersMu.Lock()
	defer m.metricListenersMu.Unlock()
	var errs []error
	for _, follow := range m.metricListeners {
		errs = append(errs, follow(provider))
	}
	return errors.Join(errs...)
}

// Swap replaces the running exporters, or turns them off with a nil config.
// The old providers flush and shut down after the new state is visible, outside
// the atomic read a log call makes, for five seconds at most.
func (m *Monitor) Swap(ctx context.Context, config *ExporterConfig) error {
	if m == nil {
		return nil
	}
	var logState *logExportState
	var metricState *metricExportState
	logs, metrics := &signalStatus{name: "logs"}, &signalStatus{name: "metrics"}
	if config != nil {
		parsed, err := url.Parse(config.Address)
		if err != nil || parsed.Host == "" {
			return errors.New("monitoring connection address is invalid")
		}
		if config.Logs {
			logs.on, logs.host = true, parsed.Host
			logState, err = m.newStoredLogState(ctx, config, logs)
			if err != nil {
				return err
			}
		}
		if config.Metrics {
			metrics.on, metrics.host = true, parsed.Host
			metricState, err = m.newStoredMetricState(ctx, config, metrics)
			if err != nil {
				if logState != nil {
					_ = shutdownLogState(context.WithoutCancel(ctx), logState)
				}
				return err
			}
		}
	}

	oldLog := m.logState.Swap(logState)
	if logState == nil {
		m.test.Store(nil)
	} else {
		m.test.Store(logState.test)
	}
	oldMetric := m.metricState.Swap(metricState)
	m.logs.Store(logs)
	m.metrics.Store(metrics)
	provider := m.meterProvider()
	otel.SetMeterProvider(provider)
	followErr := m.tellMeterProvider(provider)

	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	// The new state already runs; a slow old service cannot make the connection
	// fail, and its five seconds are up.
	_ = errors.Join(shutdownLogState(shutdownCtx, oldLog), shutdownMetricState(shutdownCtx, oldMetric))
	return followErr
}

// TestConnection checks a candidate stored connection without installing it.
// Logs get the same one test record as the monitoring test route; metrics get
// one export with a resource and no data points. Both share one ten-second
// context and neither retries. The running exporters and status stay untouched.
func (m *Monitor) TestConnection(ctx context.Context, config *ExporterConfig) (MonitoringTestResult, error) {
	if m == nil || config == nil || !config.Logs && !config.Metrics {
		return MonitoringTestResult{}, ErrMonitoringLogsOff
	}
	checkCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if config.Logs {
		test, shutdown, err := m.newConnectionTestLogger(checkCtx, config)
		if err != nil {
			return MonitoringTestResult{}, err
		}
		result, err := emitMonitoringTestLog(checkCtx, test)
		_ = shutdown(context.WithoutCancel(ctx))
		if err != nil {
			return result, err
		}
		if !result.Accepted {
			return result, nil
		}
	}
	if config.Metrics {
		failure, err := m.testConnectionMetrics(checkCtx, config)
		if err != nil {
			return MonitoringTestResult{}, err
		}
		if failure != "" {
			return MonitoringTestResult{Accepted: false, Failure: failure, AnsweredAt: time.Now().UTC()}, nil
		}
	}
	return MonitoringTestResult{Accepted: true, AnsweredAt: time.Now().UTC()}, nil
}

func (m *Monitor) newConnectionTestLogger(ctx context.Context, config *ExporterConfig) (*monitorTest, func(context.Context) error, error) {
	client, watcher := newStoredOTLPHTTPClient(config.Transport, logsPartialSuccess)
	endpoint := strings.TrimSuffix(config.Address, "/") + "/v1/logs"
	exporter, err := otlploghttp.New(ctx,
		otlploghttp.WithEndpointURL(endpoint),
		otlploghttp.WithHeaders(map[string]string{config.HeaderName: string(config.Key)}),
		otlploghttp.WithHTTPClient(client),
		otlploghttp.WithCompression(otlploghttp.GzipCompression),
		otlploghttp.WithTLSClientConfig(nil),
		otlploghttp.WithTimeout(10*time.Second),
		otlploghttp.WithRetry(otlploghttp.RetryConfig{Enabled: false}),
	)
	if err != nil {
		return nil, nil, err
	}
	status := &signalStatus{name: "logs"}
	processor := &captureProcessor{exporter: &statusLogExporter{exporter: exporter, status: status, watcher: watcher}}
	provider := otellog.NewLoggerProvider(
		otellog.WithProcessor(processor),
		otellog.WithResource(m.resource),
	)
	return &monitorTest{
		logger:    provider.Logger("gocms/api"),
		processor: processor,
		provider:  provider,
	}, provider.Shutdown, nil
}

func (m *Monitor) testConnectionMetrics(ctx context.Context, config *ExporterConfig) (string, error) {
	client, watcher := newStoredOTLPHTTPClient(config.Transport, metricsPartialSuccess)
	endpoint := strings.TrimSuffix(config.Address, "/") + "/v1/metrics"
	exporter, err := otlpmetrichttp.New(ctx,
		otlpmetrichttp.WithEndpointURL(endpoint),
		otlpmetrichttp.WithHeaders(map[string]string{config.HeaderName: string(config.Key)}),
		otlpmetrichttp.WithHTTPClient(client),
		otlpmetrichttp.WithCompression(otlpmetrichttp.GzipCompression),
		otlpmetrichttp.WithTLSClientConfig(nil),
		otlpmetrichttp.WithTimeout(10*time.Second),
		otlpmetrichttp.WithRetry(otlpmetrichttp.RetryConfig{Enabled: false}),
	)
	if err != nil {
		return "", err
	}
	status := &signalStatus{name: "metrics"}
	wrapped := &statusMetricExporter{exporter: exporter, status: status, watcher: watcher}
	empty := &metricdata.ResourceMetrics{
		Resource: m.resource,
		ScopeMetrics: []metricdata.ScopeMetrics{{
			Scope: instrumentation.Scope{Name: "gocms/api"},
		}},
	}
	_ = wrapped.Export(ctx, empty)
	snapshot := status.snapshot()
	_ = exporter.Shutdown(context.WithoutCancel(ctx))
	if snapshot.LastAcceptedAt != nil {
		return "", nil
	}
	if snapshot.Failure != "" {
		return snapshot.Failure, nil
	}
	return "unreachable", nil
}

func shutdownLogState(ctx context.Context, state *logExportState) error {
	if state == nil {
		return nil
	}
	return errors.Join(state.provider.Shutdown(ctx), state.test.provider.Shutdown(ctx))
}

func shutdownMetricState(ctx context.Context, state *metricExportState) error {
	if state == nil {
		return nil
	}
	return state.provider.Shutdown(ctx)
}

func (m *Monitor) newStoredLogState(ctx context.Context, config *ExporterConfig, status *signalStatus) (*logExportState, error) {
	client, watcher := newStoredOTLPHTTPClient(config.Transport, logsPartialSuccess)
	endpoint := strings.TrimSuffix(config.Address, "/") + "/v1/logs"
	headers := map[string]string{config.HeaderName: string(config.Key)}
	exporter, err := otlploghttp.New(ctx,
		otlploghttp.WithEndpointURL(endpoint),
		otlploghttp.WithHeaders(headers),
		otlploghttp.WithHTTPClient(client),
		otlploghttp.WithCompression(otlploghttp.GzipCompression),
		otlploghttp.WithTLSClientConfig(nil),
		otlploghttp.WithTimeout(10*time.Second),
	)
	if err != nil {
		return nil, err
	}
	provider := otellog.NewLoggerProvider(
		otellog.WithProcessor(otellog.NewBatchProcessor(&statusLogExporter{exporter: exporter, status: status, watcher: watcher})),
		otellog.WithResource(m.resource),
	)

	testClient, testWatcher := newStoredOTLPHTTPClient(config.Transport, logsPartialSuccess)
	testExporter, err := otlploghttp.New(ctx,
		otlploghttp.WithEndpointURL(endpoint),
		otlploghttp.WithHeaders(headers),
		otlploghttp.WithHTTPClient(testClient),
		otlploghttp.WithCompression(otlploghttp.GzipCompression),
		otlploghttp.WithTLSClientConfig(nil),
		otlploghttp.WithTimeout(10*time.Second),
		otlploghttp.WithRetry(otlploghttp.RetryConfig{Enabled: false}),
	)
	if err != nil {
		_ = provider.Shutdown(ctx)
		return nil, err
	}
	testProcessor := &captureProcessor{exporter: &statusLogExporter{exporter: testExporter, status: status, watcher: testWatcher}}
	testProvider := otellog.NewLoggerProvider(
		otellog.WithProcessor(testProcessor),
		otellog.WithResource(m.resource),
	)
	return &logExportState{
		handler:  otelslog.NewHandler("gocms/api", otelslog.WithLoggerProvider(provider)),
		provider: provider,
		test: &monitorTest{
			logger:    testProvider.Logger("gocms/api"),
			processor: testProcessor,
			provider:  testProvider,
		},
	}, nil
}

func (m *Monitor) newStoredMetricState(ctx context.Context, config *ExporterConfig, status *signalStatus) (*metricExportState, error) {
	client, watcher := newStoredOTLPHTTPClient(config.Transport, metricsPartialSuccess)
	endpoint := strings.TrimSuffix(config.Address, "/") + "/v1/metrics"
	exporter, err := otlpmetrichttp.New(ctx,
		otlpmetrichttp.WithEndpointURL(endpoint),
		otlpmetrichttp.WithHeaders(map[string]string{config.HeaderName: string(config.Key)}),
		otlpmetrichttp.WithHTTPClient(client),
		otlpmetrichttp.WithCompression(otlpmetrichttp.GzipCompression),
		otlpmetrichttp.WithTLSClientConfig(nil),
		otlpmetrichttp.WithTimeout(10*time.Second),
	)
	if err != nil {
		return nil, err
	}
	provider := sdkmetric.NewMeterProvider(
		sdkmetric.WithReader(sdkmetric.NewPeriodicReader(&statusMetricExporter{exporter: exporter, status: status, watcher: watcher})),
		sdkmetric.WithResource(m.resource),
	)
	return &metricExportState{provider: provider}, nil
}

func newStoredOTLPHTTPClient(base http.RoundTripper, partial func([]byte) (rejected, warned bool)) (*http.Client, *observedTransport) {
	if base == nil {
		base = &http.Transport{
			Proxy: nil,
			DialContext: (&net.Dialer{
				Timeout:   10 * time.Second,
				KeepAlive: 30 * time.Second,
			}).DialContext,
			ForceAttemptHTTP2:     true,
			MaxIdleConns:          100,
			IdleConnTimeout:       90 * time.Second,
			TLSHandshakeTimeout:   10 * time.Second,
			ExpectContinueTimeout: 1 * time.Second,
		}
	}
	watcher := newObservedTransport(base, partial, 10*time.Second)
	return &http.Client{
		Transport: watcher,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}, watcher
}
