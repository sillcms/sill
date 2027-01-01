package netaccess

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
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
