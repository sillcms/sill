package logging

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploghttp"
	apilog "go.opentelemetry.io/otel/log"
	"go.opentelemetry.io/otel/metric"
	otellog "go.opentelemetry.io/otel/sdk/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.opentelemetry.io/otel/sdk/resource"
	collogpb "go.opentelemetry.io/proto/slim/otlp/collector/logs/v1"
	colmetricpb "go.opentelemetry.io/proto/slim/otlp/collector/metrics/v1"
	"google.golang.org/protobuf/proto"
)

// MonitoringStatus is the server's in-memory answer about its OTLP exports.
type MonitoringStatus struct {
	Logs    SignalStatus `json:"logs"`
	Metrics SignalStatus `json:"metrics"`
}

// SignalStatus says whether one signal is sent, where it goes, and what the
// service last did. Host never includes a user name, path or query.
type SignalStatus struct {
	On             bool       `json:"on"`
	Host           string     `json:"host"`
	LastAcceptedAt *time.Time `json:"last_accepted_at"`
	LastFailedAt   *time.Time `json:"last_failed_at"`
	Failure        string     `json:"failure"`
}

// MonitoringTestResult is the answer of one synchronous test log.
type MonitoringTestResult struct {
	Accepted bool   `json:"accepted"`
	Failure  string `json:"failure,omitempty"`
	// AnsweredAt tells callers whether a status is newer than this answer.
	AnsweredAt time.Time `json:"answered_at"`
}

var (
	ErrMonitoringLogsOff     = errors.New("logs are not being sent")
	ErrMonitoringTestRunning = errors.New("a monitoring test is already running")
	ErrMonitoringSwitched    = errors.New("the monitoring exporters are not the expected ones")
)

// Monitor keeps the status of this server's log and metrics exports.
type Monitor struct {
	// Every connection has its own status, so the last answer of a service that
	// is being closed never shows as the next one's.
	logs    atomic.Pointer[signalStatus]
	metrics atomic.Pointer[signalStatus]
	test    atomic.Pointer[monitorTest]

	logState    atomic.Pointer[logExportState]
	metricState atomic.Pointer[metricExportState]
	resource    *resource.Resource

	metricListenersMu sync.Mutex
	metricListeners   []func(metric.MeterProvider) error
}

func newMonitor() *Monitor {
	m := &Monitor{}
	m.logs.Store(&signalStatus{name: "logs", on: otlpLogsEndpointConfigured(), host: otlHost("LOGS")})
	m.metrics.Store(&signalStatus{name: "metrics", on: otlpMetricsEndpointConfigured(), host: otlHost("METRICS")})
	return m
}

func otlHost(signal string) string {
	raw := os.Getenv("OTEL_EXPORTER_OTLP_" + signal + "_ENDPOINT")
	if raw == "" {
		raw = os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT")
	}
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Host
}

// Status returns a copy of the server's two export states.
func (m *Monitor) Status() MonitoringStatus {
	if m == nil {
		return MonitoringStatus{}
	}
	return MonitoringStatus{Logs: m.logs.Load().snapshot(), Metrics: m.metrics.Load().snapshot()}
}

// TestLogIf sends the test only when current still holds after the exporter was
// picked. A switch after that closes this exporter; it never redirects the test.
func (m *Monitor) TestLogIf(ctx context.Context, current func() bool) (MonitoringTestResult, error) {
	if m == nil {
		return MonitoringTestResult{}, ErrMonitoringLogsOff
	}
	test := m.test.Load()
	if test == nil {
		return MonitoringTestResult{}, ErrMonitoringLogsOff
	}
	if !test.mu.TryLock() {
		return MonitoringTestResult{}, ErrMonitoringTestRunning
	}
	defer test.mu.Unlock()
	if !current() {
		return MonitoringTestResult{}, ErrMonitoringSwitched
	}

	testCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return emitMonitoringTestLog(testCtx, test)
}

func emitMonitoringTestLog(ctx context.Context, test *monitorTest) (MonitoringTestResult, error) {
	test.processor.reset()
	record := apilog.Record{}
	record.SetTimestamp(time.Now())
	record.SetSeverity(apilog.SeverityInfo)
	record.SetSeverityText("INFO")
	record.AddAttributes(attribute.String("event", "monitoring.test"))
	record.SetBody(attribute.StringValue("Test log from Sill"))
	test.logger.Emit(ctx, record)
	sent, err := test.processor.outcome()
	if !sent {
		// After the shutdown, the provider drops the record without an error.
		return MonitoringTestResult{}, ErrMonitoringLogsOff
	}
	result := MonitoringTestResult{Accepted: err == nil, AnsweredAt: time.Now().UTC()}
	if err != nil {
		result.Failure = test.processor.exporter.watcher.failureCode()
	}
	return result, nil
}

type monitorTest struct {
	mu        sync.Mutex
	logger    apilog.Logger
	processor *captureProcessor
	provider  *otellog.LoggerProvider
}

type captureProcessor struct {
	exporter *statusLogExporter
	mu       sync.Mutex
	sent     bool
	lastErr  error
}

func (p *captureProcessor) Enabled(context.Context, otellog.EnabledParameters) bool { return true }

// OnEmit keeps the error for TestLogIf, which answers with it. A returned error
// would also reach the server log.
func (p *captureProcessor) OnEmit(ctx context.Context, record *otellog.Record) error {
	err := p.exporter.Export(ctx, []otellog.Record{*record})
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sent = true
	p.lastErr = err
	return nil
}

func (p *captureProcessor) Shutdown(ctx context.Context) error {
	return p.exporter.Shutdown(ctx)
}

func (p *captureProcessor) ForceFlush(ctx context.Context) error {
	return p.exporter.ForceFlush(ctx)
}

func (p *captureProcessor) reset() {
	p.mu.Lock()
	p.sent, p.lastErr = false, nil
	p.mu.Unlock()
}

func (p *captureProcessor) outcome() (sent bool, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.sent, p.lastErr
}

type signalStatus struct {
	name         string
	mu           sync.Mutex
	on           bool
	host         string
	lastAccepted time.Time
	lastFailed   time.Time
	failure      string
}

func (s *signalStatus) accepted() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastAccepted = time.Now().UTC()
	s.failure = ""
}

func (s *signalStatus) failed(code string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastFailed = time.Now().UTC()
	s.failure = code
}

// record notes the outcome of an export. The exporter's own error holds the
// service's answer and the whole address, so callers get only the fixed code.
func (s *signalStatus) record(watcher *observedTransport, err error) error {
	if watcher.accepted(err) {
		s.accepted()
		return nil
	}
	code := watcher.failureCode()
	s.failed(code)
	return fmt.Errorf("the monitoring service did not accept the %s: %s", s.name, code)
}

func (s *signalStatus) snapshot() SignalStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := SignalStatus{On: s.on, Host: s.host, Failure: s.failure}
	if !s.lastAccepted.IsZero() {
		at := s.lastAccepted
		out.LastAcceptedAt = &at
	}
	if !s.lastFailed.IsZero() {
		at := s.lastFailed
		out.LastFailedAt = &at
	}
	return out
}

type statusLogExporter struct {
	exporter otellog.Exporter
	status   *signalStatus
	watcher  *observedTransport
}

func (e *statusLogExporter) Export(ctx context.Context, records []otellog.Record) error {
	e.watcher.reset()
	if e.watcher.timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, e.watcher.timeout)
		defer cancel()
	}
	err := e.exporter.Export(ctx, records)
	return e.status.record(e.watcher, err)
}

func (e *statusLogExporter) Shutdown(ctx context.Context) error {
	return e.exporter.Shutdown(ctx)
}

func (e *statusLogExporter) ForceFlush(ctx context.Context) error {
	return e.exporter.ForceFlush(ctx)
}

type statusMetricExporter struct {
	exporter sdkmetric.Exporter
	status   *signalStatus
	watcher  *observedTransport
}

func (e *statusMetricExporter) Temporality(kind sdkmetric.InstrumentKind) metricdata.Temporality {
	return e.exporter.Temporality(kind)
}

func (e *statusMetricExporter) Aggregation(kind sdkmetric.InstrumentKind) sdkmetric.Aggregation {
	return e.exporter.Aggregation(kind)
}

func (e *statusMetricExporter) Export(ctx context.Context, metrics *metricdata.ResourceMetrics) error {
	e.watcher.reset()
	if e.watcher.timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, e.watcher.timeout)
		defer cancel()
	}
	err := e.exporter.Export(ctx, metrics)
	return e.status.record(e.watcher, err)
}

func (e *statusMetricExporter) ForceFlush(ctx context.Context) error {
	return e.exporter.ForceFlush(ctx)
}

func (e *statusMetricExporter) Shutdown(ctx context.Context) error {
	return e.exporter.Shutdown(ctx)
}

type observedTransport struct {
	base       http.RoundTripper
	partial    func([]byte) (rejected, warned bool)
	timeout    time.Duration
	mu         sync.Mutex
	status     int
	err        error
	bodyErr    error
	partialHit bool
	warned     bool
}

func newObservedTransport(base http.RoundTripper, partial func([]byte) (rejected, warned bool), timeout time.Duration) *observedTransport {
	return &observedTransport{base: base, partial: partial, timeout: timeout}
}

func (t *observedTransport) reset() {
	t.mu.Lock()
	t.status = 0
	t.err = nil
	t.bodyErr = nil
	t.partialHit = false
	t.warned = false
	t.mu.Unlock()
}

// accepted reports whether the service took everything. OTLP allows a warning
// with nothing rejected, which the exporter returns as an error.
func (t *observedTransport) accepted(err error) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return err == nil || t.warned
}

func (t *observedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	var cancel context.CancelFunc
	if t.timeout > 0 {
		var ctx context.Context
		ctx, cancel = context.WithTimeout(req.Context(), t.timeout)
		req = req.WithContext(ctx)
	}
	t.reset()

	resp, err := t.base.RoundTrip(req)
	if err != nil {
		if cancel != nil {
			cancel()
		}
		t.mu.Lock()
		t.err = err
		t.mu.Unlock()
		return nil, err
	}
	t.mu.Lock()
	t.status = resp.StatusCode
	t.mu.Unlock()
	body := io.ReadCloser(resp.Body)
	if cancel != nil {
		body = &cancelBody{ReadCloser: body, cancel: cancel, transport: t}
	}
	if resp.StatusCode >= 200 && resp.StatusCode <= 299 && t.partial != nil && isProtobufContentType(resp.Header.Get("Content-Type")) {
		body = &captureBody{ReadCloser: body, transport: t}
	}
	resp.Body = body
	return resp, nil
}

func (t *observedTransport) failureCode() string {
	t.mu.Lock()
	status, err, bodyErr, partial := t.status, t.err, t.bodyErr, t.partialHit
	t.mu.Unlock()
	if bodyErr != nil && isTimeoutError(bodyErr) {
		return "timeout"
	}
	if status != 0 {
		switch {
		case status == http.StatusUnauthorized || status == http.StatusForbidden:
			return "key_refused"
		case status == http.StatusNotFound || status == http.StatusMethodNotAllowed:
			return "not_found"
		case status == http.StatusTooManyRequests:
			return "rate_limited"
		case status >= 500 && status <= 599:
			return "service_error"
		case status >= 400 && status <= 499:
			return "rejected"
		case status >= 300 && status <= 399:
			return "not_found"
		case partial:
			return "rejected"
		}
		return "service_error"
	}
	if err != nil {
		if isTimeoutError(err) {
			return "timeout"
		}
		if isCertificateError(err) {
			return "certificate"
		}
	}
	return "unreachable"
}

func isTimeoutError(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, os.ErrDeadlineExceeded) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

func isCertificateError(err error) bool {
	var verify *tls.CertificateVerificationError
	var unknown x509.UnknownAuthorityError
	var host x509.HostnameError
	var invalid x509.CertificateInvalidError
	var roots x509.SystemRootsError
	var record tls.RecordHeaderError
	var alert tls.AlertError
	return errors.As(err, &verify) || errors.As(err, &unknown) || errors.As(err, &host) ||
		errors.As(err, &invalid) || errors.As(err, &roots) || errors.As(err, &record) || errors.As(err, &alert)
}

type cancelBody struct {
	io.ReadCloser
	cancel    context.CancelFunc
	transport *observedTransport
}

func (b *cancelBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err != nil && err != io.EOF {
		b.transport.mu.Lock()
		b.transport.bodyErr = err
		b.transport.mu.Unlock()
	}
	return n, err
}

func (b *cancelBody) Close() error {
	err := b.ReadCloser.Close()
	b.cancel()
	return err
}

type captureBody struct {
	io.ReadCloser
	transport *observedTransport
	buf       bytes.Buffer
	done      sync.Once
}

func (b *captureBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err != nil && err != io.EOF {
		b.transport.mu.Lock()
		b.transport.bodyErr = err
		b.transport.mu.Unlock()
	}
	if n > 0 && b.buf.Len() < 64*1024 {
		left := 64*1024 - b.buf.Len()
		if n < left {
			left = n
		}
		b.buf.Write(p[:left])
	}
	if err == io.EOF {
		b.finish()
	}
	return n, err
}

func (b *captureBody) Close() error {
	b.finish()
	return b.ReadCloser.Close()
}

func (b *captureBody) finish() {
	b.done.Do(func() {
		rejected, warned := b.transport.partial(b.buf.Bytes())
		b.transport.mu.Lock()
		b.transport.partialHit, b.transport.warned = rejected, warned && b.transport.bodyErr == nil
		b.transport.mu.Unlock()
	})
}

func isProtobufContentType(contentType string) bool {
	mediatype, _, err := mime.ParseMediaType(contentType)
	return err == nil && strings.EqualFold(mediatype, "application/x-protobuf")
}

func logsPartialSuccess(data []byte) (rejected, warned bool) {
	var response collogpb.ExportLogsServiceResponse
	if err := proto.Unmarshal(data, &response); err != nil {
		return false, false
	}
	partial := response.GetPartialSuccess()
	rejected = partial.GetRejectedLogRecords() != 0
	return rejected, !rejected && partial.GetErrorMessage() != ""
}

func metricsPartialSuccess(data []byte) (rejected, warned bool) {
	var response colmetricpb.ExportMetricsServiceResponse
	if err := proto.Unmarshal(data, &response); err != nil {
		return false, false
	}
	partial := response.GetPartialSuccess()
	rejected = partial.GetRejectedDataPoints() != 0
	return rejected, !rejected && partial.GetErrorMessage() != ""
}

func newOTLPHTTPClient(signal string, partial func([]byte) (rejected, warned bool)) (*http.Client, *observedTransport) {
	transport := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   30 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		TLSClientConfig:       otlTLSConfig(signal),
	}
	timeout := otlTimeout(signal)
	watcher := newObservedTransport(transport, partial, timeout)
	return &http.Client{Transport: watcher, CheckRedirect: keepPost}, watcher
}

// keepPost stops at a redirect that would turn the export into a GET, because a
// sign-in page behind it answers 200 without having received anything. It also
// stops at another host or at plain HTTP, which would get the key headers.
func keepPost(req *http.Request, via []*http.Request) error {
	from := via[len(via)-1].URL
	if req.Method != http.MethodPost || req.URL.Hostname() != from.Hostname() || (from.Scheme == "https" && req.URL.Scheme != "https") {
		return http.ErrUseLastResponse
	}
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	return nil
}

func otlTimeout(signal string) time.Duration {
	for _, key := range []string{"OTEL_EXPORTER_OTLP_" + signal + "_TIMEOUT", "OTEL_EXPORTER_OTLP_TIMEOUT"} {
		value := otlEnv(signal, key)
		if value == "" {
			continue
		}
		timeout, err := parseOTLTimeout(value)
		if err == nil {
			return timeout
		}
		otel.Handle(fmt.Errorf("invalid value for %s: %w", key, err))
	}
	return 10 * time.Second
}

func parseOTLTimeout(value string) (time.Duration, error) {
	ms, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return 0, errors.New("invalid duration: expected integer milliseconds")
	}
	if ms < 0 {
		return 0, errors.New("timeout must be non-negative")
	}
	if ms > (1<<63-1)/int64(time.Millisecond) {
		return 0, errors.New("duration overflows time.Duration")
	}
	return time.Duration(ms) * time.Millisecond, nil
}

// otlEnv trims for metrics only, as OpenTelemetry's two exporters do.
func otlEnv(signal, key string) string {
	if signal == "METRICS" {
		return strings.TrimSpace(os.Getenv(key))
	}
	return os.Getenv(key)
}

func otlTLSConfig(signal string) *tls.Config {
	if signal == "METRICS" {
		return metricsTLSConfig()
	}
	return logsTLSConfig()
}

// metricsTLSConfig skips a file it can't load and keeps the others, as
// OpenTelemetry's metric exporter does.
func metricsTLSConfig() *tls.Config {
	config := &tls.Config{}
	for _, prefix := range []string{"OTEL_EXPORTER_OTLP_", "OTEL_EXPORTER_OTLP_METRICS_"} {
		if path := otlEnv("METRICS", prefix+"CERTIFICATE"); path != "" {
			pem, err := os.ReadFile(path)
			roots := x509.NewCertPool()
			switch {
			case err != nil:
				otel.Handle(fmt.Errorf("read tls ca cert file: %w", err))
			case !roots.AppendCertsFromPEM(pem):
				otel.Handle(errors.New("create tls cert pool: no certificate in the file"))
			default:
				config.RootCAs = roots
			}
		}
		certPath, keyPath := otlEnv("METRICS", prefix+"CLIENT_CERTIFICATE"), otlEnv("METRICS", prefix+"CLIENT_KEY")
		if certPath == "" || keyPath == "" {
			continue
		}
		cert, err := tls.LoadX509KeyPair(certPath, keyPath)
		if err != nil {
			otel.Handle(fmt.Errorf("load tls client key pair: %w", err))
			continue
		}
		config.Certificates = []tls.Certificate{cert}
	}
	if config.RootCAs == nil && len(config.Certificates) == 0 {
		return nil
	}
	return config
}

// logsTLSConfig uses no file at all when one can't be loaded, as OpenTelemetry's
// log exporter does.
func logsTLSConfig() *tls.Config {
	var roots *x509.CertPool
	var certErr error
	for _, key := range []string{"OTEL_EXPORTER_OTLP_LOGS_CERTIFICATE", "OTEL_EXPORTER_OTLP_CERTIFICATE"} {
		path := os.Getenv(key)
		if path == "" {
			continue
		}
		pem, err := os.ReadFile(path)
		if err == nil {
			roots = x509.NewCertPool()
			if !roots.AppendCertsFromPEM(pem) {
				err = errors.New("certificate not added")
				roots = nil
			}
		}
		certErr = err
		break
	}
	var certificates []tls.Certificate
	for _, pair := range [][2]string{
		{"OTEL_EXPORTER_OTLP_LOGS_CLIENT_CERTIFICATE", "OTEL_EXPORTER_OTLP_LOGS_CLIENT_KEY"},
		{"OTEL_EXPORTER_OTLP_CLIENT_CERTIFICATE", "OTEL_EXPORTER_OTLP_CLIENT_KEY"},
	} {
		certPath := os.Getenv(pair[0])
		keyPath := os.Getenv(pair[1])
		if certPath == "" || keyPath == "" {
			continue
		}
		cert, err := tls.LoadX509KeyPair(certPath, keyPath)
		if err != nil {
			certErr = errors.Join(certErr, err)
		} else {
			certificates = []tls.Certificate{cert}
		}
		break
	}
	if certErr != nil {
		otel.Handle(fmt.Errorf("failed to load TLS: %w", certErr))
		return nil
	}
	if roots == nil && len(certificates) == 0 {
		return nil
	}
	return &tls.Config{RootCAs: roots, Certificates: certificates}
}

// otlGzip makes gzip the default. The exporters read their compression variables
// only when no compression option is passed, so the option built from this result
// must reproduce their signal-first precedence.
func otlGzip(signal string) bool {
	for _, key := range []string{"OTEL_EXPORTER_OTLP_" + signal + "_COMPRESSION", "OTEL_EXPORTER_OTLP_COMPRESSION"} {
		switch strings.ToLower(otlEnv(signal, key)) {
		case "gzip":
			return true
		case "none":
			return false
		}
	}
	return true
}

// ignoredCompression is a compression variable with an unknown value, and the
// compression that is used without it.
type ignoredCompression struct{ variable, used string }

// ignoredCompressions lists the unknown compression values of the signals with an
// endpoint. A general variable that counts for both signals is returned once.
func ignoredCompressions() []ignoredCompression {
	seen := map[string]bool{}
	var out []ignoredCompression
	for _, signal := range []string{"LOGS", "METRICS"} {
		if (signal == "LOGS" && !otlpLogsEndpointConfigured()) || (signal == "METRICS" && !otlpMetricsEndpointConfigured()) {
			continue
		}
		key := "OTEL_EXPORTER_OTLP_" + signal + "_COMPRESSION"
		if os.Getenv(key) == "" {
			key = "OTEL_EXPORTER_OTLP_COMPRESSION"
		}
		switch strings.ToLower(otlEnv(signal, key)) {
		case "", "gzip", "none":
			continue
		}
		if !seen[key] {
			seen[key] = true
			used := "none"
			if otlGzip(signal) {
				used = "gzip"
			}
			out = append(out, ignoredCompression{key, used})
		}
	}
	return out
}

func newMonitoringLogExporter(ctx context.Context, retry bool) (otellog.Exporter, *observedTransport, error) {
	client, watcher := newOTLPHTTPClient("LOGS", logsPartialSuccess)
	compression := otlploghttp.NoCompression
	if otlGzip("LOGS") {
		compression = otlploghttp.GzipCompression
	}
	options := []otlploghttp.Option{otlploghttp.WithHTTPClient(client), otlploghttp.WithCompression(compression)}
	if !retry {
		options = append(options, otlploghttp.WithRetry(otlploghttp.RetryConfig{Enabled: false}))
	}
	exporter, err := otlploghttp.New(ctx, options...)
	if err != nil {
		return nil, nil, err
	}
	return exporter, watcher, nil
}
