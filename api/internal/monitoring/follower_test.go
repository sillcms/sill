package monitoring_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"gocms/api/internal/logging"
	"gocms/api/internal/monitoring"
	"gocms/api/internal/testdb"
)

func testMonitor(t *testing.T) *logging.Monitor {
	t.Helper()
	t.Setenv("LOG_FORMAT", "json")
	t.Setenv("LOG_LEVEL", "")
	t.Setenv("OTEL_SERVICE_NAME", "")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_LOGS_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_METRICS_ENDPOINT", "")
	shutdown, monitor, err := logging.Setup(logging.Config{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = shutdown(context.Background()) })
	return monitor
}

func acceptingCollector(t *testing.T) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(server.Close)
	return server
}

func waitForStatus(t *testing.T, monitor *logging.Monitor, wantOn bool, wantHost string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		status := monitor.Status().Logs
		if status.On == wantOn && (wantHost == "" || status.Host == wantHost) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("logs status = %+v, want on=%v host=%q", monitor.Status().Logs, wantOn, wantHost)
}

func TestTwoFollowersConnectChangeAndRemove(t *testing.T) {
	pool := testdb.Open(t)
	store, err := monitoring.NewStore(pool, "test session encryption key", true)
	if err != nil {
		t.Fatal(err)
	}
	firstMonitor, secondMonitor := testMonitor(t), testMonitor(t)
	firstFollower := monitoring.NewFollower(store, firstMonitor, monitoring.ExportTransport(true))
	secondFollower := monitoring.NewFollower(store, secondMonitor, monitoring.ExportTransport(true))
	firstFollower.CheckInterval = 30 * time.Millisecond
	secondFollower.CheckInterval = 30 * time.Millisecond
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() { _ = firstFollower.Run(ctx) }()
	go func() { _ = secondFollower.Run(ctx) }()

	firstCollector := acceptingCollector(t)
	input := monitoring.Input{
		Label: "Operations", Address: firstCollector.URL, HeaderName: "x-api-key",
		Key: logging.Secret("first-key"), Logs: true, Metrics: false,
	}
	connection, err := store.Connect(t.Context(), input, testdb.User(t, pool, "administrator"))
	if err != nil {
		t.Fatal(err)
	}
	wantHost := strings.TrimPrefix(firstCollector.URL, "http://")
	for _, monitor := range []*logging.Monitor{firstMonitor, secondMonitor} {
		waitForStatus(t, monitor, true, wantHost)
	}

	secondCollector := acceptingCollector(t)
	replacement := input
	replacement.Address = secondCollector.URL
	replacement.Key = logging.Secret("replacement-key")
	connection, err = store.Replace(t.Context(), connection.ID, connection.Version, replacement)
	if err != nil {
		t.Fatal(err)
	}
	wantHost = strings.TrimPrefix(secondCollector.URL, "http://")
	for _, monitor := range []*logging.Monitor{firstMonitor, secondMonitor} {
		waitForStatus(t, monitor, true, wantHost)
	}

	if _, err := store.Delete(t.Context(), connection.ID, connection.Version); err != nil {
		t.Fatal(err)
	}
	for _, monitor := range []*logging.Monitor{firstMonitor, secondMonitor} {
		waitForStatus(t, monitor, false, "")
	}
}

func TestFollowerFindsAMissedChangeAtTheCheckInterval(t *testing.T) {
	pool := testdb.Open(t)
	store, err := monitoring.NewStore(pool, "test session encryption key", true)
	if err != nil {
		t.Fatal(err)
	}
	monitor := testMonitor(t)
	follower := monitoring.NewFollower(store, monitor, monitoring.ExportTransport(true))
	follower.CheckInterval = 30 * time.Millisecond
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() { _ = follower.Run(ctx) }()

	firstCollector := acceptingCollector(t)
	connection, err := store.Connect(t.Context(), monitoring.Input{
		Label: "Operations", Address: firstCollector.URL, HeaderName: "x-api-key",
		Key: logging.Secret("first-key"), Logs: true, Metrics: false,
	}, testdb.User(t, pool, "administrator"))
	if err != nil {
		t.Fatal(err)
	}
	waitForStatus(t, monitor, true, strings.TrimPrefix(firstCollector.URL, "http://"))

	secondCollector := acceptingCollector(t)
	if _, err := pool.Exec(t.Context(), `UPDATE monitoring_connections SET address = $1, version = gen_random_uuid() WHERE id = $2`, secondCollector.URL, connection.ID); err != nil {
		t.Fatal(err)
	}
	waitForStatus(t, monitor, true, strings.TrimPrefix(secondCollector.URL, "http://"))
}

func TestFollowerKeepsWhatRunsWhenTheKeyIsUnreadable(t *testing.T) {
	pool := testdb.Open(t)
	readable, err := monitoring.NewStore(pool, "test session encryption key", true)
	if err != nil {
		t.Fatal(err)
	}
	rotated, err := monitoring.NewStore(pool, "another session encryption key", true)
	if err != nil {
		t.Fatal(err)
	}
	monitor := testMonitor(t)
	follower := monitoring.NewFollower(readable, monitor, monitoring.ExportTransport(true))
	follower.CheckInterval = 30 * time.Millisecond
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() { _ = follower.Run(ctx) }()

	firstCollector := acceptingCollector(t)
	input := monitoring.Input{
		Label: "Operations", Address: firstCollector.URL, HeaderName: "x-api-key",
		Key: logging.Secret("first-key"), Logs: true, Metrics: false,
	}
	connection, err := readable.Connect(t.Context(), input, testdb.User(t, pool, "administrator"))
	if err != nil {
		t.Fatal(err)
	}
	firstHost := strings.TrimPrefix(firstCollector.URL, "http://")
	waitForStatus(t, monitor, true, firstHost)

	secondCollector := acceptingCollector(t)
	replacement := input
	replacement.Address = secondCollector.URL
	replacement.Key = logging.Secret("replacement-key")
	if _, err := rotated.Replace(t.Context(), connection.ID, connection.Version, replacement); err != nil {
		t.Fatal(err)
	}
	time.Sleep(150 * time.Millisecond)
	if status := monitor.Status().Logs; !status.On || status.Host != firstHost {
		t.Fatalf("status with an unreadable key = %+v, want the first connection still running", status)
	}
}

func TestFollowerStopsWhenTheConnectionIsOffAndItsKeyUnreadable(t *testing.T) {
	pool := testdb.Open(t)
	readable, err := monitoring.NewStore(pool, "test session encryption key", true)
	if err != nil {
		t.Fatal(err)
	}
	other, err := monitoring.NewStore(pool, "another session encryption key", true)
	if err != nil {
		t.Fatal(err)
	}
	monitor := testMonitor(t)
	follower := monitoring.NewFollower(readable, monitor, monitoring.ExportTransport(true))
	follower.CheckInterval = 30 * time.Millisecond
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() { _ = follower.Run(ctx) }()

	input := monitoring.Input{
		Label: "Operations", Address: acceptingCollector(t).URL, HeaderName: "x-api-key",
		Key: logging.Secret("first-key"), Logs: true,
	}
	connection, err := readable.Connect(t.Context(), input, testdb.User(t, pool, "administrator"))
	if err != nil {
		t.Fatal(err)
	}
	waitForStatus(t, monitor, true, "")
	if connection, err = other.Replace(t.Context(), connection.ID, connection.Version, input); err != nil {
		t.Fatal(err)
	}
	off := false
	if _, err := other.Update(t.Context(), connection.ID, connection.Version, monitoring.Settings{Enabled: &off}); err != nil {
		t.Fatal(err)
	}
	waitForStatus(t, monitor, false, "")
}

func TestExportTransportNeverDialsCloudMetadata(t *testing.T) {
	for _, address := range []string{"169.254.169.254", "169.254.170.2", "[fd00:ec2::23]", "[fd20:ce::254]", "100.100.100.200"} {
		request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+address+"/", nil)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		response, err := monitoring.ExportTransport(true).RoundTrip(request.WithContext(ctx))
		cancel()
		if err == nil {
			_ = response.Body.Close()
		}
		if err == nil || !strings.Contains(err.Error(), "cloud metadata") {
			t.Errorf("dial %s = %v, want it refused before connecting", address, err)
		}
	}
}
