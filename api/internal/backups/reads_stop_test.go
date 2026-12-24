package backups

import (
	"context"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// lateConn hands over what PostgreSQL answers only after delay.
type lateConn struct {
	net.Conn
	delay *atomic.Int64
}

func (c lateConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	time.Sleep(time.Duration(c.delay.Load()))
	return n, err
}

func latePool(t *testing.T, pool *pgxpool.Pool, conns int32) (*pgxpool.Pool, *atomic.Int64) {
	t.Helper()
	var delay atomic.Int64
	cfg := pool.Config()
	dial := cfg.ConnConfig.DialFunc
	cfg.ConnConfig.DialFunc = func(ctx context.Context, network, address string) (net.Conn, error) {
		conn, err := dial(ctx, network, address)
		return lateConn{conn, &delay}, err
	}
	cfg.MaxConns = conns
	late, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(late.Close)
	return late, &delay
}

func runningRestore(t *testing.T, pool *pgxpool.Pool) uuid.UUID {
	t.Helper()
	if _, err := pool.Exec(t.Context(), `DELETE FROM server_heartbeats`); err != nil {
		t.Fatal(err)
	}
	// The restore of a later test would wait for the servers of this one.
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM server_heartbeats`) })
	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO restore_drills (id, kind, status, fenced)
		VALUES ($1, 'restore', 'running', true)`, id); err != nil {
		t.Fatal(err)
	}
	return id
}

// The answers of PostgreSQL reach the other server half a second late. One of its
// heartbeats is under way when the restore stops reads, and the next one starts
// after that.
func TestStopReadsWaitsUntilAServerWithLateAnswersRefusesReads(t *testing.T) {
	s, pool, _ := newTestStore(t)
	run := runningRestore(t, pool)
	late, delay := latePool(t, pool, 1)
	other := NewStore(late, nil, nil, Config{})
	// The first heartbeat also prepares the statements.
	if err := other.refresh(t.Context(), "other", heartbeatTimeout); err != nil {
		t.Fatal(err)
	}
	delay.Store(int64(500 * time.Millisecond))
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		for ctx.Err() == nil {
			if err := other.refresh(ctx, "other", heartbeatTimeout); err != nil && ctx.Err() == nil {
				t.Errorf("heartbeat: %v", err)
			}
		}
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	time.Sleep(100 * time.Millisecond)

	stopCtx, stop := context.WithTimeout(t.Context(), 20*time.Second)
	defer stop()
	if err := s.stopReads(stopCtx, run); err != nil {
		t.Fatal(err)
	}
	if !other.ReadsStopped() {
		t.Error("the restore goes on while the other server still answers reads")
	}
}

// A server whose own restore lost the lock can still be stopping it when another
// server's restore replaces the database.
func TestAServerThatStillStopsItsRestoreRefusesReadsForAnother(t *testing.T) {
	s, pool, _ := newTestStore(t)
	run := runningRestore(t, pool)
	if err := s.stage(t.Context(), run, stageRestoring, 60); err != nil {
		t.Fatal(err)
	}
	s.restoring.Store(true)
	if err := s.refresh(t.Context(), "stopping", heartbeatTimeout); err != nil {
		t.Fatal(err)
	}
	if !s.ReadsStopped() {
		t.Error("the server reports a heartbeat and still answers reads")
	}
	s.acceptReads(t.Context(), uuid.New())
	if !s.ReadsStopped() {
		t.Error("the end of its own restore makes the server answer reads during another one")
	}
	s.acceptReads(t.Context(), run)
	if s.ReadsStopped() {
		t.Error("the server still refuses reads after its own restore, the only one")
	}
}

// The look at the end of the server's own restore finds no other one, and its
// answer arrives only after another server's restore has stopped reads.
func TestALateLookDoesNotAcceptReadsDuringANewerRestore(t *testing.T) {
	s, pool, _ := newTestStore(t)
	run := runningRestore(t, pool)
	late, delay := latePool(t, pool, 2)
	ending := NewStore(late, nil, nil, Config{})
	if err := ending.refresh(t.Context(), "ending", heartbeatTimeout); err != nil {
		t.Fatal(err)
	}
	delay.Store(int64(time.Second))
	done := make(chan struct{})
	go func() {
		defer close(done)
		ending.acceptReads(t.Context(), uuid.New())
	}()
	time.Sleep(300 * time.Millisecond)
	delay.Store(0)
	if err := s.stage(t.Context(), run, stageRestoring, 60); err != nil {
		t.Fatal(err)
	}
	if err := ending.refresh(t.Context(), "ending", heartbeatTimeout); err != nil {
		t.Fatal(err)
	}
	<-done
	if !ending.ReadsStopped() {
		t.Error("an older look makes the server answer reads after it confirmed the newer restore")
	}
}
