package netaccess

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"gocms/api/internal/testdb"
)

type listenerLog struct {
	mu     sync.Mutex
	events []string
}

func (l *listenerLog) Enabled(context.Context, slog.Level) bool { return true }
func (l *listenerLog) WithAttrs([]slog.Attr) slog.Handler       { return l }
func (l *listenerLog) WithGroup(string) slog.Handler            { return l }
func (l *listenerLog) Handle(_ context.Context, r slog.Record) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	r.Attrs(func(a slog.Attr) bool {
		if a.Key == "event" {
			l.events = append(l.events, a.Value.String())
		}
		return true
	})
	return nil
}
func (l *listenerLog) count(event string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, e := range l.events {
		if e == event {
			n++
		}
	}
	return n
}

func TestFollowerWarnsOnceUntilListeningRecovers(t *testing.T) {
	seed := testdb.Open(t)
	cfg := seed.Config()
	dial := cfg.ConnConfig.DialFunc
	var blocked atomic.Bool
	var failures atomic.Int64
	blocked.Store(true)
	cfg.ConnConfig.RuntimeParams["application_name"] = "nleft-warning"
	cfg.ConnConfig.DialFunc = func(ctx context.Context, network, address string) (net.Conn, error) {
		if blocked.Load() {
			failures.Add(1)
			return nil, errors.New("listener unavailable")
		}
		return dial(ctx, network, address)
	}
	cfg.BeforeConnect = func(_ context.Context, c *pgx.ConnConfig) error {
		c.DialFunc = dial
		c.RuntimeParams["application_name"] = "nleft-reader"
		return nil
	}
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	log := &listenerLog{}
	previous := slog.Default()
	slog.SetDefault(slog.New(log))
	defer slog.SetDefault(previous)
	follower := NewFollower(NewStore(pool, nil), nil)
	follower.pollEvery = 10 * time.Millisecond
	ctx, cancel := context.WithCancel(t.Context())
	var wg sync.WaitGroup
	var runErr error
	wg.Go(func() { runErr = follower.Run(ctx) })
	defer func() {
		cancel()
		wg.Wait()
		if !errors.Is(runErr, context.Canceled) {
			t.Errorf("Run = %v", runErr)
		}
	}()
	wait := func(check func() bool) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for !check() {
			if time.Now().After(deadline) {
				t.Fatal("condition not reached within ten seconds")
			}
			time.Sleep(time.Millisecond)
		}
	}
	wait(func() bool { return failures.Load() >= 3 })
	if got := log.count("netaccess.listen_failed"); got != 1 {
		t.Fatalf("warnings after repeated connection failures = %d, want 1", got)
	}
	if _, err := NewStore(seed, nil).Save(t.Context(), "watch", nil, uuid.Nil, uuid.Nil, "192.0.2.1", nil); err != nil {
		t.Fatal(err)
	}
	wait(func() bool { rule, ready := follower.Current(); return ready && rule.Mode == "watch" })
	blocked.Store(false)
	wait(func() bool {
		var listening bool
		if err := seed.QueryRow(t.Context(), `SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE application_name='nleft-warning' AND query='LISTEN network_access' AND state='idle')`).Scan(&listening); err != nil {
			t.Fatal(err)
		}
		return listening
	})
	blocked.Store(true)
	if _, err := seed.Exec(t.Context(), `SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE application_name='nleft-warning'`); err != nil {
		t.Fatal(err)
	}
	wait(func() bool { return log.count("netaccess.listen_failed") >= 2 })
	if got := log.count("netaccess.listen_failed"); got != 2 {
		t.Fatalf("warnings after recovery and failure = %d, want 2", got)
	}
}

func TestFollowerGivesUpOnASilentListener(t *testing.T) {
	seed := testdb.Open(t)
	cfg := seed.Config()
	dial := cfg.ConnConfig.DialFunc
	var silent atomic.Int64
	cfg.ConnConfig.DialFunc = func(context.Context, string, string) (net.Conn, error) {
		silent.Add(1)
		client, server := net.Pipe() // Nobody answers on the server side.
		t.Cleanup(func() { _ = server.Close() })
		return client, nil
	}
	cfg.BeforeConnect = func(_ context.Context, c *pgx.ConnConfig) error {
		c.DialFunc = dial
		return nil
	}
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	follower := NewFollower(NewStore(pool, nil), nil)
	follower.pollEvery = 10 * time.Millisecond
	follower.listenWithin = 50 * time.Millisecond
	ctx, cancel := context.WithCancel(t.Context())
	var wg sync.WaitGroup
	var runErr error
	wg.Go(func() { runErr = follower.Run(ctx) })
	defer func() {
		cancel()
		wg.Wait()
		if !errors.Is(runErr, context.Canceled) {
			t.Errorf("Run = %v", runErr)
		}
	}()
	deadline := time.Now().Add(10 * time.Second)
	for silent.Load() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the follower never tried to listen")
		}
		time.Sleep(time.Millisecond)
	}
	if _, err := NewStore(seed, nil).Save(t.Context(), "watch", nil, uuid.Nil, uuid.Nil, "192.0.2.1", nil); err != nil {
		t.Fatal(err)
	}
	for {
		if rule, ready := follower.Current(); ready && rule.Mode == "watch" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("a listener that never answers kept the changed rule away")
		}
		time.Sleep(time.Millisecond)
	}
}

// With several database hosts, a silent first one must leave time for the next.
func TestFollowerListensAtTheSecondHostWhenTheFirstIsSilent(t *testing.T) {
	seed := testdb.Open(t)
	cfg := seed.Config()
	dial := cfg.ConnConfig.DialFunc
	real := net.JoinHostPort(cfg.ConnConfig.Host, strconv.Itoa(int(cfg.ConnConfig.Port)))
	cfg.ConnConfig.Fallbacks = []*pgconn.FallbackConfig{{Host: cfg.ConnConfig.Host, Port: cfg.ConnConfig.Port, TLSConfig: cfg.ConnConfig.TLSConfig}}
	cfg.ConnConfig.Host = "192.0.2.1"
	cfg.ConnConfig.LookupFunc = func(_ context.Context, host string) ([]string, error) { return []string{host}, nil }
	cfg.ConnConfig.DialFunc = func(ctx context.Context, network, address string) (net.Conn, error) {
		if address == real {
			return dial(ctx, network, address)
		}
		client, server := net.Pipe() // Nobody answers on the server side.
		t.Cleanup(func() { _ = server.Close() })
		return client, nil
	}
	first := cfg.ConnConfig.Fallbacks[0].Host
	cfg.ConnConfig.RuntimeParams["application_name"] = "second-host"
	cfg.BeforeConnect = func(_ context.Context, c *pgx.ConnConfig) error {
		c.Host = first
		return nil
	}
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	follower := NewFollower(NewStore(pool, nil), nil)
	follower.listenWithin = time.Second
	ctx, cancel := context.WithCancel(t.Context())
	var wg sync.WaitGroup
	wg.Go(func() { _ = follower.Run(ctx) })
	defer func() {
		cancel()
		wg.Wait()
	}()
	deadline := time.Now().Add(5 * time.Second)
	for listening := 0; listening == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the follower never listened at the second host")
		}
		if err := seed.QueryRow(t.Context(), `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND application_name = 'second-host' AND query = 'LISTEN network_access'`).Scan(&listening); err != nil {
			t.Fatal(err)
		}
	}
}

// A server that stops while a connection fails was stopped, nothing else.
func TestFollowerReportsTheStopNotTheBrokenConnection(t *testing.T) {
	seed := testdb.Open(t)
	cfg := seed.Config()
	dial := cfg.ConnConfig.DialFunc
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cfg.ConnConfig.DialFunc = func(context.Context, string, string) (net.Conn, error) {
		cancel()
		return nil, errors.New("listener unavailable")
	}
	cfg.BeforeConnect = func(_ context.Context, c *pgx.ConnConfig) error {
		c.DialFunc = dial
		return nil
	}
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := NewFollower(NewStore(pool, nil), nil).Run(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Run = %v, want context.Canceled", err)
	}
}

// sslmode=prefer gives one host two configurations. It is still one host, and
// may use the whole time.
func TestFollowerGivesASingleHostTheWholeTime(t *testing.T) {
	seed := testdb.Open(t)
	cfg := seed.Config()
	dial := cfg.ConnConfig.DialFunc
	cfg.ConnConfig.Fallbacks = []*pgconn.FallbackConfig{{Host: cfg.ConnConfig.Host, Port: cfg.ConnConfig.Port, TLSConfig: cfg.ConnConfig.TLSConfig}}
	cfg.ConnConfig.RuntimeParams["application_name"] = "slow-host"
	cfg.ConnConfig.DialFunc = func(ctx context.Context, network, address string) (net.Conn, error) {
		conn, err := dial(ctx, network, address)
		if err == nil {
			time.Sleep(700 * time.Millisecond)
		}
		return conn, err
	}
	cfg.BeforeConnect = func(_ context.Context, c *pgx.ConnConfig) error {
		c.DialFunc = dial
		return nil
	}
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	follower := NewFollower(NewStore(pool, nil), nil)
	follower.listenWithin = time.Second
	ctx, cancel := context.WithCancel(t.Context())
	var wg sync.WaitGroup
	wg.Go(func() { _ = follower.Run(ctx) })
	defer func() {
		cancel()
		wg.Wait()
	}()
	deadline := time.Now().Add(5 * time.Second)
	for listening := 0; listening == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("a single slow host got only part of the time")
		}
		if err := seed.QueryRow(t.Context(), `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND application_name = 'slow-host' AND query = 'LISTEN network_access'`).Scan(&listening); err != nil {
			t.Fatal(err)
		}
	}
}

// Two hosts with sslmode=prefer are four configurations, but each host gets
// half of the time, because pgx gives both tries at one address one limit.
func TestFollowerSplitsTheTimeByHostNotByTry(t *testing.T) {
	seed := testdb.Open(t)
	cfg := seed.Config()
	dial := cfg.ConnConfig.DialFunc
	host, port, tlsConfig := cfg.ConnConfig.Host, cfg.ConnConfig.Port, cfg.ConnConfig.TLSConfig
	real := net.JoinHostPort(host, strconv.Itoa(int(port)))
	silent := &pgconn.FallbackConfig{Host: "192.0.2.1", Port: port, TLSConfig: tlsConfig}
	slow := &pgconn.FallbackConfig{Host: host, Port: port, TLSConfig: tlsConfig}
	cfg.ConnConfig.Host = silent.Host
	cfg.ConnConfig.Fallbacks = []*pgconn.FallbackConfig{silent, slow, slow}
	cfg.ConnConfig.LookupFunc = func(_ context.Context, host string) ([]string, error) { return []string{host}, nil }
	cfg.ConnConfig.RuntimeParams["application_name"] = "slow-second-host"
	cfg.ConnConfig.DialFunc = func(ctx context.Context, network, address string) (net.Conn, error) {
		if address != real {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		conn, err := dial(ctx, network, address)
		if err == nil {
			time.Sleep(600 * time.Millisecond) // More than a quarter of the time, less than half.
		}
		return conn, err
	}
	cfg.BeforeConnect = func(_ context.Context, c *pgx.ConnConfig) error {
		c.Host, c.DialFunc = host, dial
		return nil
	}
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	follower := NewFollower(NewStore(pool, nil), nil)
	follower.listenWithin = 2 * time.Second
	ctx, cancel := context.WithCancel(t.Context())
	var wg sync.WaitGroup
	wg.Go(func() { _ = follower.Run(ctx) })
	defer func() {
		cancel()
		wg.Wait()
	}()
	deadline := time.Now().Add(8 * time.Second)
	for listening := 0; listening == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the slow second host got less than half of the time")
		}
		if err := seed.QueryRow(t.Context(), `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND application_name = 'slow-second-host' AND query = 'LISTEN network_access'`).Scan(&listening); err != nil {
			t.Fatal(err)
		}
	}
}
