package testdb

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/db"
)

// ChangeDuring runs op while another transaction holds the change sql makes,
// commits it once a session waits for that transaction, and returns what op answered. An op that
// finishes or never waits fails the test, so it cannot pass without the overlap.
func ChangeDuring(t *testing.T, pool *pgxpool.Pool, op func() error, sql string, args ...any) error {
	t.Helper()
	return overlap(t, pool, []func() error{op}, sql, args, "", nil)[0]
}

// Queue starts ops one after another while another transaction holds the row
// lock names, each once the ones before it wait for that transaction or for one
// another, then lets go and returns what each answered.
func Queue(t *testing.T, pool *pgxpool.Pool, lock string, id any, ops ...func() error) []error {
	t.Helper()
	return overlap(t, pool, ops, lock, []any{id}, "", nil)
}

// QueueBehindTable is Queue behind a transaction that lets nobody write to table.
func QueueBehindTable(t *testing.T, pool *pgxpool.Pool, table string, ops ...func() error) []error {
	t.Helper()
	return overlap(t, pool, ops, `LOCK TABLE `+pgx.Identifier{table}.Sanitize()+` IN SHARE MODE`, nil, "", nil)
}

// LocksInOrder runs op while another transaction holds the row first locks,
// then has that transaction lock the row second names too. It fails the test
// when the two deadlock, which they do when op locks them the other way round.
func LocksInOrder(t *testing.T, pool *pgxpool.Pool, op func() error, first string, firstID any, second string, secondID any) {
	t.Helper()
	if err := overlap(t, pool, []func() error{op}, first, []any{firstID}, second, []any{secondID})[0]; err != nil {
		t.Fatalf("the operation: %v", err)
	}
}

// LocksAgainstOrder is LocksInOrder for an op that locks the rows the other way
// round. It reports whether PostgreSQL ended op to break the deadlock. On a
// slow machine it can end the other transaction instead, and op then succeeds
// undisturbed, so the test has to set up and try again.
func LocksAgainstOrder(t *testing.T, pool *pgxpool.Pool, op func() error, first string, firstID any, second string, secondID any) bool {
	t.Helper()
	errs, err := overlapThen(t, pool, []func() error{op}, first, []any{firstID}, second, []any{secondID})
	if err != nil && !db.IsDeadlock(err) {
		t.Fatalf("the other transaction: %v", err)
	}
	if errs[0] != nil {
		t.Fatalf("the operation: %v", errs[0])
	}
	return err == nil
}

func overlap(t *testing.T, pool *pgxpool.Pool, ops []func() error, sql string, args []any, then string, thenArgs []any) []error {
	t.Helper()
	errs, err := overlapThen(t, pool, ops, sql, args, then, thenArgs)
	if err != nil {
		t.Fatalf("the other transaction: %v", err)
	}
	return errs
}

// overlapThen returns what each op answered and the error of the statement then.
func overlapThen(t *testing.T, pool *pgxpool.Pool, ops []func() error, sql string, args []any, then string, thenArgs []any) ([]error, error) {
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
	holder := int32(other.Conn().PgConn().PID())
	done := make([]chan error, len(ops))
	for i, op := range ops {
		done[i] = make(chan error, 1)
		go func() { done[i] <- op() }()
		for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			// A session queued behind another waiter is blocked by that waiter.
			var waiting int
			if err := pool.QueryRow(ctx, `WITH RECURSIVE queue (pid) AS (SELECT $1::int
				UNION SELECT a.pid FROM pg_stat_activity a JOIN queue ON queue.pid = ANY(pg_blocking_pids(a.pid))
					WHERE a.wait_event_type = 'Lock')
				SELECT count(*) - 1 FROM queue`, holder).Scan(&waiting); err != nil {
				t.Fatal(err)
			}
			if waiting > i {
				break
			}
			if len(done[i]) > 0 || time.Now().After(deadline) {
				t.Fatalf("operation %d did not wait for the other transaction", i+1)
			}
		}
	}
	var thenErr error
	if then != "" {
		_, thenErr = other.Exec(ctx, then, thenArgs...)
	}
	if thenErr != nil {
		_ = other.Rollback(ctx)
	} else if err := other.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	errs := make([]error, len(ops))
	for i := range done {
		errs[i] = <-done[i]
	}
	return errs, thenErr
}
