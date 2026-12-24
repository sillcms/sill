package db_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"gocms/api/internal/db"
	"gocms/api/internal/testdb"
)

func readString(rows pgx.Rows, err error) (string, error) {
	if err != nil {
		return "", err
	}
	return pgx.CollectExactlyOneRow(rows, pgx.RowTo[string])
}

func TestReadWithinEndsASlowQueryAndLeavesTheConnectionAsItWas(t *testing.T) {
	pool := testdb.OpenWithParam(t, testdb.Open(t), "pool_max_conns", "1")
	ctx := t.Context()
	setting := func() string {
		t.Helper()
		var v string
		if err := pool.QueryRow(ctx, `SELECT current_setting('statement_timeout')`).Scan(&v); err != nil {
			t.Fatalf("the connection does not answer: %v", err)
		}
		return v
	}
	before := setting()

	during, err := db.ReadWithin(ctx, pool, 1500*time.Millisecond, readString, `SELECT current_setting('statement_timeout')`)
	if err != nil || during != "1500ms" {
		t.Fatalf("limit while the query runs = %q, %v; want 1500ms", during, err)
	}
	if after := setting(); after != before {
		t.Fatalf("limit after a read = %q, want %q as before", after, before)
	}

	start := time.Now()
	_, err = db.ReadWithin(ctx, pool, 50*time.Millisecond, readString, `SELECT pg_sleep($1)::text`, 5.0)
	if !errors.Is(err, db.ErrTimeout) || time.Since(start) > 3*time.Second {
		t.Fatalf("slow query = %v after %v, want ErrTimeout at its limit", err, time.Since(start))
	}
	if after := setting(); after != before {
		t.Fatalf("limit after a timeout = %q, want %q as before", after, before)
	}
}

func TestReadWithinReportsOtherErrorsAsTheyAre(t *testing.T) {
	pool := testdb.Open(t)
	if _, err := db.ReadWithin(t.Context(), pool, time.Second, readString, `SELECT ('x' || $1)::int::text`, "y"); db.SQLState(err) != "22P02" {
		t.Errorf("failing query: err = %v, want PostgreSQL's own", err)
	}
	if _, err := db.ReadWithin(t.Context(), pool, time.Second, readString, `SELECT 'x' WHERE false`); !errors.Is(err, pgx.ErrNoRows) {
		t.Errorf("no row: err = %v, want pgx.ErrNoRows", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, err := db.ReadWithin(ctx, pool, 5*time.Second, readString, `SELECT pg_sleep(5)::text`); err == nil || errors.Is(err, db.ErrTimeout) {
		t.Errorf("a caller that gave up: err = %v, want its own error", err)
	}
}
