package backups

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func insertHeartbeat(t *testing.T, pool *pgxpool.Pool, id uuid.UUID, host string, age time.Duration) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), `INSERT INTO server_heartbeats (id, hostname, last_seen)
		VALUES ($1, $2, now() - make_interval(secs => $3))`, id, host, age.Seconds()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM server_heartbeats WHERE id = $1`, id) })
}

func TestRegisterHeartbeatRefusesWhileRestoreIsFenced(t *testing.T) {
	s, pool, _ := newTestStore(t)
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM server_heartbeats WHERE id = $1`, s.instance)
	})
	if _, err := pool.Exec(t.Context(), `INSERT INTO restore_drills (id, kind, status, fenced)
		VALUES ($1, 'restore', 'running', true)`, uuid.New()); err != nil {
		t.Fatal(err)
	}
	if err := s.RegisterHeartbeat(t.Context()); !errors.Is(err, ErrFenced) {
		t.Fatalf("registration during restore = %v, want ErrFenced", err)
	}
	var count int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM server_heartbeats WHERE id = $1`, s.instance).Scan(&count); err != nil || count != 0 {
		t.Fatalf("registered while fenced: rows %d, err %v", count, err)
	}
}

func TestRegistrationWaitsForFenceCommit(t *testing.T) {
	s, pool, _ := newTestStore(t)
	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(t.Context(), `SELECT pg_advisory_xact_lock($1)`, serverMembershipLockKey); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(t.Context(), `INSERT INTO restore_drills (id, kind, status, fenced)
		VALUES ($1, 'restore', 'running', true)`, uuid.New()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- s.RegisterHeartbeat(ctx) }()
	deadline := time.Now().Add(3 * time.Second)
	for {
		var waiting bool
		if err := pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM pg_locks
			WHERE locktype = 'advisory' AND classid = $1::oid AND objid = $2::oid AND NOT granted)`,
			serverMembershipLockKey>>32, serverMembershipLockKey&0xffffffff).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("registration escaped an uncommitted fence: %v", err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("registration did not wait for the membership lock")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, ErrFenced) {
		t.Fatalf("registration after fence commit = %v, want ErrFenced", err)
	}
}

func TestHeartbeatReportsBlockedRefreshBeforeItCanExpire(t *testing.T) {
	s, pool, _ := newTestStore(t)
	if err := s.RegisterHeartbeat(t.Context()); err != nil {
		t.Fatal(err)
	}
	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(t.Context(), `LOCK TABLE server_heartbeats IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	errs := make(chan error, 2)
	go func() {
		defer close(done)
		if err := s.Heartbeat(ctx, func(err error) { errs <- err }); err != nil {
			errs <- err
		}
	}()
	defer func() {
		cancel()
		_ = tx.Rollback(context.Background())
		<-done
	}()
	select {
	case err := <-errs:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("blocked refresh = %v, want deadline exceeded", err)
		}
	case <-time.After(7 * time.Second):
		t.Fatal("a blocked heartbeat did not report failure before its registration could expire")
	}
}

func TestHeartbeatCleanupFailureDoesNotReportARefreshFailure(t *testing.T) {
	s, pool, _ := newTestStore(t)
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM server_heartbeats WHERE id = $1`, s.instance)
	})
	if err := s.RegisterHeartbeat(t.Context()); err != nil {
		t.Fatal(err)
	}
	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(t.Context(), `LOCK TABLE server_heartbeats IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err = s.Heartbeat(ctx, func(err error) { t.Errorf("cleanup failure reported as a live refresh failure: %v", err) })
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("cleanup error = %v, want deadline exceeded", err)
	}
}

func TestOtherServersCountsOnlyFreshHeartbeatsOfOtherServers(t *testing.T) {
	s, pool, _ := newTestStore(t)
	if _, err := pool.Exec(t.Context(), `DELETE FROM server_heartbeats`); err != nil {
		t.Fatal(err)
	}
	insertHeartbeat(t, pool, s.instance, "self-host", 0)
	insertHeartbeat(t, pool, uuid.New(), "stale-host", heartbeatFresh+time.Second)
	if got, err := s.otherServers(t.Context(), pool); err != nil || got != "" {
		t.Fatalf("with only self and a stale server = %q, err %v; want none", got, err)
	}
	insertHeartbeat(t, pool, uuid.New(), "fresh-host", HeartbeatInterval)
	got, err := s.otherServers(t.Context(), pool)
	if err != nil || !strings.Contains(got, "another API server is running") || !strings.Contains(got, "fresh-host") ||
		strings.Contains(got, "stale-host") || strings.Contains(got, "self-host") {
		t.Fatalf("with a fresh server = %q, err %v", got, err)
	}
}

func TestHeartbeatRecordsThisServerAndDeletesItOnExit(t *testing.T) {
	s, pool, _ := newTestStore(t)
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM server_heartbeats WHERE id = $1`, s.instance)
	})
	forgotten := uuid.New()
	insertHeartbeat(t, pool, forgotten, "crashed", heartbeatForget+time.Minute)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	errs := make(chan error, 10)
	go func() {
		defer close(done)
		if err := s.Heartbeat(ctx, func(err error) { errs <- err }); err != nil {
			errs <- err
		}
	}()
	seen := func(id uuid.UUID) bool {
		var n int
		if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM server_heartbeats WHERE id = $1`, id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n == 1
	}
	deadline := time.Now().Add(5 * time.Second)
	for !seen(s.instance) || seen(forgotten) {
		if time.Now().After(deadline) {
			t.Fatal("heartbeat not recorded, or the forgotten row not deleted")
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	<-done
	if seen(s.instance) {
		t.Fatal("heartbeat still recorded after a clean exit")
	}
	select {
	case err := <-errs:
		t.Fatalf("heartbeat error: %v", err)
	default:
	}
}
