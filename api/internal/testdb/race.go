package testdb

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// ChangeDuring runs op while another transaction holds the change sql makes,
// commits it once a session waits for that transaction, and returns what op answered. An op that
// finishes or never waits fails the test, so it cannot pass without the overlap.
func ChangeDuring(t *testing.T, pool *pgxpool.Pool, op func() error, sql string, args ...any) error {
	t.Helper()
	return overlap(t, pool, op, sql, args, "", nil)
}

// LocksInOrder runs op while another transaction holds the row first locks,
// then has that transaction lock the row second names too. It fails the test
// when the two deadlock, which they do when op locks them the other way round.
func LocksInOrder(t *testing.T, pool *pgxpool.Pool, op func() error, first string, firstID any, second string, secondID any) {
	t.Helper()
	if err := overlap(t, pool, op, first, []any{firstID}, second, []any{secondID}); err != nil {
		t.Fatalf("the operation: %v", err)
	}
}

func overlap(t *testing.T, pool *pgxpool.Pool, op func() error, sql string, args []any, then string, thenArgs []any) error {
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
			WHERE wait_event_type = 'Lock' AND $1 = ANY(pg_blocking_pids(pid)))`, int32(other.Conn().PgConn().PID())).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		if len(done) > 0 || time.Now().After(deadline) {
			t.Fatal("the operation did not wait for the other transaction")
		}
	}
	if then != "" {
		if _, err := other.Exec(ctx, then, thenArgs...); err != nil {
			t.Fatalf("the other transaction: %v", err)
		}
	}
	if err := other.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	return <-done
}
