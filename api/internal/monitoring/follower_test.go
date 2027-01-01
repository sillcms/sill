package monitoring_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/metric"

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

func TestFollowerSendsNothingWhenTheNewKeyIsUnreadable(t *testing.T) {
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
	// The replaced service must not get this server's records any longer.
	waitForStatus(t, monitor, false, "")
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

// refuseListen makes every LISTEN fail, as a connection pooler in transaction
// mode can, while ordinary queries work.
type refuseListen struct{}

func (refuseListen) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if strings.HasPrefix(data.SQL, "LISTEN") {
		refused, cancel := context.WithCancel(ctx)
		cancel()
		return refused
	}
	return ctx
}

func (refuseListen) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestFollowerStillFollowsWhenTheDatabaseRefusesToListen(t *testing.T) {
	pool := testdb.Open(t)
	config := pool.Config()
	config.ConnConfig.Tracer = refuseListen{}
	deaf, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(deaf.Close)
	store, err := monitoring.NewStore(deaf, "test session encryption key", true)
	if err != nil {
		t.Fatal(err)
	}
	monitor := testMonitor(t)
	follower := monitoring.NewFollower(store, monitor, monitoring.ExportTransport(true))
	follower.CheckInterval = 30 * time.Millisecond
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() { _ = follower.Run(ctx) }()
	connection, err := store.Connect(t.Context(), monitoring.Input{
		Label: "Operations", Address: acceptingCollector(t).URL, HeaderName: "x-api-key", Key: logging.Secret("key"), Logs: true,
	}, testdb.User(t, pool, "administrator"))
	if err != nil {
		t.Fatal(err)
	}
	waitForStatus(t, monitor, true, "")
	if _, err := store.Delete(t.Context(), connection.ID, connection.Version); err != nil {
		t.Fatal(err)
	}
	waitForStatus(t, monitor, false, "")
}

func TestFollowerSendsNothingToAnAddressThisServerDoesNotAllow(t *testing.T) {
	pool := testdb.Open(t)
	allowed, err := monitoring.NewStore(pool, "test session encryption key", true)
	if err != nil {
		t.Fatal(err)
	}
	strict, err := monitoring.NewStore(pool, "test session encryption key", false)
	if err != nil {
		t.Fatal(err)
	}
	user := testdb.User(t, pool, "administrator")
	input := monitoring.Input{Label: "Operations", Address: "http://otel.example.test", HeaderName: "x-api-key", Key: logging.Secret("key"), Logs: true}
	connection, err := allowed.Connect(t.Context(), input, user)
	if err != nil {
		t.Fatal(err)
	}
	monitor := testMonitor(t)
	follower := monitoring.NewFollower(strict, monitor, nil)
	follower.CheckInterval = 30 * time.Millisecond
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	refused := waitForEvent(t, "monitoring.address_refused")
	go func() { _ = follower.Run(ctx) }()
	refused()
	if status := monitor.Status().Logs; status.On {
		t.Fatalf("status = %+v, want plain http off without the setting", status)
	}
	input.Address = "https://otel.example.test"
	if _, err := allowed.Replace(t.Context(), connection.ID, connection.Version, input); err != nil {
		t.Fatal(err)
	}
	waitForStatus(t, monitor, true, "otel.example.test")
}

func TestFollowerWithoutAnIntervalChecksLikeTheServer(t *testing.T) {
	pool := testdb.Open(t)
	store, err := monitoring.NewStore(pool, "test session encryption key", true)
	if err != nil {
		t.Fatal(err)
	}
	input := monitoring.Input{Label: "Operations", Address: "https://otel.example.test", HeaderName: "x-api-key", Key: logging.Secret("key"), Logs: true}
	if _, err := store.Connect(t.Context(), input, testdb.User(t, pool, "administrator")); err != nil {
		t.Fatal(err)
	}
	monitor := testMonitor(t)
	follower := monitoring.NewFollower(store, monitor, nil)
	follower.CheckInterval = 0
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() { _ = follower.Run(ctx) }()
	waitForStatus(t, monitor, true, "otel.example.test")
	// No notice is sent for this, so only a check can find it.
	if _, err := pool.Exec(t.Context(), `DELETE FROM monitoring_connections`); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1500 * time.Millisecond)
	if !monitor.Status().Logs.On {
		t.Fatal("the row was read again after a second, want the 30 seconds of the server")
	}
}

// waitForEvent watches the process log; the returned function blocks until a
// record with the event was written.
func waitForEvent(t *testing.T, event string) func() {
	t.Helper()
	seen := make(chan struct{}, 1)
	previous := slog.Default()
	slog.SetDefault(slog.New(eventHandler{Handler: slog.DiscardHandler, event: event, seen: seen}))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return func() {
		t.Helper()
		select {
		case <-seen:
		case <-time.After(3 * time.Second):
			t.Fatalf("no %s record was written", event)
		}
	}
}

type eventHandler struct {
	slog.Handler
	event string
	seen  chan<- struct{}
}

func (eventHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h eventHandler) Handle(_ context.Context, record slog.Record) error {
	record.Attrs(func(attr slog.Attr) bool {
		if attr.Key == "event" && attr.Value.String() == h.event {
			select {
			case h.seen <- struct{}{}:
			default:
			}
		}
		return true
	})
	return nil
}

func TestFollowerTellsWhichVersionItFollows(t *testing.T) {
	pool := testdb.Open(t)
	store, err := monitoring.NewStore(pool, "test session encryption key", true)
	if err != nil {
		t.Fatal(err)
	}
	follower := monitoring.NewFollower(store, testMonitor(t), nil)
	if follower.Follows(uuid.Nil) {
		t.Fatal("a follower that has not read the row yet says it follows it")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() { _ = follower.Run(ctx) }()
	wait := func(version uuid.UUID) {
		t.Helper()
		for deadline := time.Now().Add(3 * time.Second); !follower.Follows(version); time.Sleep(10 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("the follower never followed version %s", version)
			}
		}
	}
	wait(uuid.Nil)
	input := monitoring.Input{Label: "Operations", Address: "https://otel.example.test", HeaderName: "x-api-key", Key: logging.Secret("key"), Logs: true}
	connection, err := store.Connect(t.Context(), input, testdb.User(t, pool, "administrator"))
	if err != nil {
		t.Fatal(err)
	}
	wait(connection.Version)
	if follower.Follows(uuid.Nil) {
		t.Fatal("the follower still says it follows no connection")
	}
	off := false
	connection, err = store.Update(t.Context(), connection.ID, connection.Version, monitoring.Settings{Enabled: &off})
	if err != nil {
		t.Fatal(err)
	}
	wait(connection.Version)
}

func TestFollowerFollowsNoVersionWhileItSwitches(t *testing.T) {
	pool := testdb.Open(t)
	store, err := monitoring.NewStore(pool, "test session encryption key", true)
	if err != nil {
		t.Fatal(err)
	}
	follower := monitoring.NewFollower(store, testMonitor(t), monitoring.ExportTransport(true))
	arrived, leave := make(chan struct{}, 16), make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		arrived <- struct{}{}
		<-leave
	}))
	t.Cleanup(slow.Close)
	t.Cleanup(sync.OnceFunc(func() { close(leave) }))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() { _ = follower.Run(ctx) }()
	input := monitoring.Input{Label: "Operations", Address: slow.URL, HeaderName: "x-api-key", Key: logging.Secret("key"), Logs: true}
	first, err := store.Connect(t.Context(), input, testdb.User(t, pool, "administrator"))
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(3 * time.Second); !follower.Follows(first.Version); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the first connection was never followed")
		}
	}
	// Flushed to the old service, which doesn't answer, while the new one already runs.
	slog.Info("held back until the switch")
	input.Address = acceptingCollector(t).URL
	second, err := store.Replace(t.Context(), first.ID, first.Version, input)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-arrived:
	case <-time.After(3 * time.Second):
		t.Fatal("nothing was flushed to the old service")
	}
	if follower.Follows(first.Version) || follower.Follows(second.Version) {
		t.Fatal("the follower names a version in the middle of a switch")
	}
}

func TestFollowerFollowsNoVersionAfterAFailedSwitch(t *testing.T) {
	pool := testdb.Open(t)
	store, err := monitoring.NewStore(pool, "test session encryption key", true)
	if err != nil {
		t.Fatal(err)
	}
	monitor := testMonitor(t)
	var failing atomic.Bool
	// Fails after the new exporters already run.
	if err := monitor.OnMeterProvider(func(metric.MeterProvider) error {
		if failing.Load() {
			return errors.New("rebind failed")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	follower := monitoring.NewFollower(store, monitor, monitoring.ExportTransport(true))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() { _ = follower.Run(ctx) }()
	for deadline := time.Now().Add(3 * time.Second); !follower.Follows(uuid.Nil); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the empty state was never followed")
		}
	}
	failing.Store(true)
	connection, err := store.Connect(t.Context(), monitoring.Input{
		Label: "Operations", Address: acceptingCollector(t).URL, HeaderName: "x-api-key", Key: logging.Secret("key"), Logs: true,
	}, testdb.User(t, pool, "administrator"))
	if err != nil {
		t.Fatal(err)
	}
	waitForStatus(t, monitor, true, "")
	time.Sleep(50 * time.Millisecond)
	if follower.Follows(uuid.Nil) || follower.Follows(connection.Version) {
		t.Fatal("the follower names a version after a failed switch")
	}
}

func TestFollowerWarnsOncePerFailedVersion(t *testing.T) {
	pool := testdb.Open(t)
	store, err := monitoring.NewStore(pool, "test session encryption key", true)
	if err != nil {
		t.Fatal(err)
	}
	input := monitoring.Input{Label: "Off", Address: "https://secret.example", HeaderName: "X-Private-Key", Key: logging.Secret("private-key"), Logs: true}
	connection, err := store.Connect(t.Context(), input, testdb.User(t, pool, "administrator"))
	if err != nil {
		t.Fatal(err)
	}
	off := false
	connection, err = store.Update(t.Context(), connection.ID, connection.Version, monitoring.Settings{Enabled: &off})
	if err != nil {
		t.Fatal(err)
	}
	firstVersion := connection.Version
	monitor := testMonitor(t)
	attempts := make(chan chan error)
	var armed atomic.Bool
	if err := monitor.OnMeterProvider(func(metric.MeterProvider) error {
		if !armed.Load() {
			return nil
		}
		answer := make(chan error)
		attempts <- answer
		return <-answer
	}); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&output, nil)))
	defer slog.SetDefault(previous)
	follower := monitoring.NewFollower(store, monitor, nil)
	follower.CheckInterval = time.Millisecond
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	armed.Store(true)
	go func() { defer close(done); _ = follower.Run(ctx) }()
	var pending chan error
	defer func() {
		defer armed.Store(false)
		cancel()
		if pending != nil {
			pending <- nil
		}
		select {
		case <-done:
		case answer := <-attempts:
			answer <- nil
			<-done
		}
	}()
	next := func() {
		t.Helper()
		select {
		case pending = <-attempts:
		case <-time.After(3 * time.Second):
			t.Fatal("no switch attempt")
		}
	}
	finish := func(err error) { pending <- err; pending = nil }
	check := func(want int) {
		t.Helper()
		lines := strings.Split(strings.TrimSpace(output.String()), "\n")
		if output.Len() == 0 || len(lines) != want {
			t.Fatalf("switch warnings = %d bytes %q, want %d records", output.Len(), output.String(), want)
		}
		for _, line := range lines {
			var record map[string]any
			if err := json.Unmarshal([]byte(line), &record); err != nil {
				t.Fatal(err)
			}
			if record["level"] != "WARN" || record["event"] != "monitoring.switch_failed" || record["msg"] != "the monitoring connection could not be applied; it will be retried" || len(record) != 4 {
				t.Fatalf("unexpected warning: %s", line)
			}
		}
	}
	failure := errors.New("https://secret.example X-Private-Key private-key: switch failed")
	next()
	finish(failure)
	next()
	check(1)
	finish(failure)
	next()
	check(1)
	finish(nil)
	for deadline := time.Now().Add(3 * time.Second); !follower.Follows(firstVersion); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("successful switch never followed")
		}
	}
	label := "Renamed"
	connection, err = store.Update(t.Context(), connection.ID, connection.Version, monitoring.Settings{Label: &label})
	if err != nil {
		t.Fatal(err)
	}
	next()
	finish(nil)
	for deadline := time.Now().Add(3 * time.Second); !follower.Follows(connection.Version); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("renamed connection never followed")
		}
	}
	if _, err := pool.Exec(t.Context(), `UPDATE monitoring_connections SET version = $1 WHERE id = $2`, firstVersion, connection.ID); err != nil {
		t.Fatal(err)
	}
	next()
	finish(failure)
	next()
	check(2)
	finish(failure)
	next()
	check(2)
	label = "Another version"
	if _, err := store.Update(t.Context(), connection.ID, firstVersion, monitoring.Settings{Label: &label}); err != nil {
		t.Fatal(err)
	}
	finish(failure)
	next()
	finish(failure)
	next()
	check(3)
}
