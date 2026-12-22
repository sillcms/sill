package testdb

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// ChangeDuring runs op while another transaction holds the change sql makes,
// commits it once op waits on a lock, and returns what op answered. An op that
// finishes or never waits fails the test, so it cannot pass without the overlap.
func ChangeDuring(t *testing.T, pool *pgxpool.Pool, op func() error, sql string, args ...any) error {
	t.Helper()
	ctx := t.Context()
	other, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Rollback(ctx) }()
	if _, err := other.Exec(ctx, sql, args...); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- op() }()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		var waiting bool
		if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock')`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		if len(done) > 0 || time.Now().After(deadline) {
			t.Fatal("the operation did not wait for the other transaction")
		}
	}
	if err := other.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	return <-done
}
