package backups

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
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
			WHERE locktype = 'advisory' AND classid = $1::oid AND objid = $2::oid AND NOT granted
			AND database = (SELECT oid FROM pg_database WHERE datname = current_database()))`,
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

var quickHeartbeat = heartbeatTiming{
	interval: 50 * time.Millisecond,
	retry:    20 * time.Millisecond,
	timeout:  100 * time.Millisecond,
	budget:   800 * time.Millisecond,
}

// runHeartbeat starts a heartbeat with quickHeartbeat timing and returns a
// channel of the failures it reports.
func runHeartbeat(t *testing.T, s *Store) <-chan error {
	t.Helper()
	reports := make(chan error, 100)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = s.heartbeat(ctx, func(err error) {
			select {
			case reports <- err:
			default:
			}
		}, quickHeartbeat)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	return reports
}

func lockHeartbeats(t *testing.T, pool *pgxpool.Pool, lock string) pgx.Tx {
	t.Helper()
	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	if _, err := tx.Exec(t.Context(), lock); err != nil {
		t.Fatal(err)
	}
	return tx
}

func TestDefaultHeartbeatReportsBeforeTheRowGoesStale(t *testing.T) {
	d := defaultHeartbeat
	if last := d.budget + d.retry + d.timeout; last >= heartbeatFresh {
		t.Errorf("a failure is reported up to %v after the last refresh, but the row is stale after %v", last, heartbeatFresh)
	}
	if d.interval+d.timeout >= d.budget {
		t.Errorf("one slow refresh (%v + %v) uses the whole failure budget %v", d.interval, d.timeout, d.budget)
	}
	if d.retry < time.Second || d.retry > 2*time.Second {
		t.Errorf("retry = %v, want 1 to 2 seconds", d.retry)
	}
}

func TestHeartbeatRidesOutABriefRefreshFailure(t *testing.T) {
	s, pool, _ := newTestStore(t)
	if err := s.RegisterHeartbeat(t.Context()); err != nil {
		t.Fatal(err)
	}
	tx := lockHeartbeats(t, pool, `LOCK TABLE server_heartbeats IN ACCESS EXCLUSIVE MODE`)
	reports := runHeartbeat(t, s)
	// Long enough for several refreshes to time out, short of the budget.
	time.Sleep(quickHeartbeat.budget / 2)
	if err := tx.Rollback(t.Context()); err != nil {
		t.Fatal(err)
	}
	released := time.Now()
	time.Sleep(2 * quickHeartbeat.budget)
	select {
	case err := <-reports:
		t.Fatalf("a failure shorter than the budget was reported: %v", err)
	default:
	}
	var refreshed bool
	if err := pool.QueryRow(t.Context(), `SELECT last_seen > now() - make_interval(secs => $2) FROM server_heartbeats WHERE id = $1`,
		s.instance, time.Since(released).Seconds()).Scan(&refreshed); err != nil || !refreshed {
		t.Fatalf("heartbeat not refreshed after the failure ended: %v, err %v", refreshed, err)
	}
}

func TestHeartbeatReportsASustainedFailureBeforeTheRowGoesStale(t *testing.T) {
	s, pool, _ := newTestStore(t)
	if err := s.RegisterHeartbeat(t.Context()); err != nil {
		t.Fatal(err)
	}
	tx := lockHeartbeats(t, pool, `LOCK TABLE server_heartbeats IN ACCESS EXCLUSIVE MODE`)
	started := time.Now()
	reports := runHeartbeat(t, s)
	// Release the lock before the heartbeat stops and deletes its row.
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	q := quickHeartbeat
	select {
	case err := <-reports:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("blocked refresh = %v, want deadline exceeded", err)
		}
		// Registration counts as sent one timeout before the loop started.
		if took := time.Since(started); took < q.budget-q.timeout {
			t.Fatalf("failure reported after %v, before the %v budget was spent", took, q.budget)
		}
	case <-time.After(q.budget + q.retry + q.timeout + 500*time.Millisecond):
		t.Fatal("a sustained failure was not reported before the row could go stale")
	}
}

func TestHeartbeatOnlyLogsAFailedForget(t *testing.T) {
	s, pool, _ := newTestStore(t)
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM server_heartbeats WHERE id = $1`, s.instance)
	})
	forgotten := uuid.New()
	insertHeartbeat(t, pool, forgotten, "crashed", heartbeatForget+time.Minute)
	if err := s.RegisterHeartbeat(t.Context()); err != nil {
		t.Fatal(err)
	}
	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	if _, err := tx.Exec(t.Context(), `SELECT 1 FROM server_heartbeats WHERE id = $1 FOR UPDATE`, forgotten); err != nil {
		t.Fatal(err)
	}
	reports := runHeartbeat(t, s)
	time.Sleep(2 * quickHeartbeat.budget)
	select {
	case err := <-reports:
		t.Fatalf("a blocked cleanup of old rows was reported as a refresh failure: %v", err)
	default:
	}
	var refreshed bool
	if err := pool.QueryRow(t.Context(), `SELECT last_seen > now() - interval '1 second' FROM server_heartbeats WHERE id = $1`,
		s.instance).Scan(&refreshed); err != nil || !refreshed {
		t.Fatalf("heartbeat not refreshed while cleanup was blocked: %v, err %v", refreshed, err)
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

func TestNewStoreHeartbeatInstanceIsTimeOrdered(t *testing.T) {
	if v := NewStore(nil, nil, nil, Config{}).instance.Version(); v != 7 {
		t.Fatalf("heartbeat instance id version = %d, want 7", v)
	}
}
