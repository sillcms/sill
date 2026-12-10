package backups

import (
	"context"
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
		s.Heartbeat(ctx, func(err error) { errs <- err })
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
