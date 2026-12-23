package db_test

import (
	"context"
	"net/url"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/db"
	"gocms/api/internal/testdb"
)

func withParam(t *testing.T, databaseURL, name, value string) string {
	t.Helper()
	u, err := url.Parse(databaseURL)
	if err != nil {
		t.Fatal("parse test database URL")
	}
	q := u.Query()
	q.Set(name, value)
	u.RawQuery = q.Encode()
	return u.String()
}

func open(t *testing.T, databaseURL string) *pgxpool.Pool {
	t.Helper()
	pool, err := db.Open(t.Context(), databaseURL)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// altersEntries is a migration that alters entries and can run again.
const altersEntries = 116

// readEntries marks altersEntries unapplied and holds a read of entries open,
// which that migration has to wait for, until end is called.
func readEntries(t *testing.T, pool *pgxpool.Pool) (end func()) {
	t.Helper()
	reader, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	// t.Context is already cancelled when cleanups run.
	end = func() { _ = reader.Rollback(context.Background()) }
	t.Cleanup(end)
	if _, err := reader.Exec(t.Context(), `SELECT count(*) FROM entries`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `DELETE FROM goose_db_version WHERE version_id = $1`, altersEntries); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Migrate(context.Background(), pool); err != nil {
			t.Errorf("restore migrations: %v", err)
		}
	})
	return end
}

func timesApplied(t *testing.T, pool *pgxpool.Pool) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM goose_db_version WHERE version_id = $1`, altersEntries).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestMigrateRunsOneReplicaAtATime starts three servers at once. The open read
// lines them up on the same migration.
func TestMigrateRunsOneReplicaAtATime(t *testing.T) {
	pool := testdb.Open(t)
	endRead := readEntries(t, pool)
	const replicas = 3
	done := make(chan error, replicas)
	for range replicas {
		go func() { done <- db.Migrate(t.Context(), pool) }()
	}
	time.Sleep(time.Second)
	endRead()
	for range replicas {
		if err := <-done; err != nil {
			t.Errorf("concurrent migrate: %v", err)
		}
	}
	if n := timesApplied(t, pool); n != 1 {
		t.Errorf("migration %d was applied %d times, want once", altersEntries, n)
	}
}

func TestMigrateDoesNotQueueBehindALongRead(t *testing.T) {
	// A shorter timeout than the default keeps the test quick.
	pool := open(t, withParam(t, testdb.Open(t).Config().ConnString(), "lock_timeout", "200"))
	endRead := readEntries(t, pool)
	done := make(chan error, 1)
	go func() { done <- db.Migrate(t.Context(), pool) }()
	select {
	case err := <-done:
		if db.SQLState(err) != "55P03" {
			t.Fatalf("migrate while entries is read = %v, want a lock timeout", err)
		}
	case <-time.After(15 * time.Second):
		endRead()
		t.Fatalf("migrate waited for the read, and every query on entries behind it: err = %v", <-done)
	}

	// A read that ends while the migration retries does not fail the start.
	go func() { done <- db.Migrate(t.Context(), pool) }()
	time.Sleep(500 * time.Millisecond)
	endRead()
	if err := <-done; err != nil {
		t.Fatalf("migrate after the read ended: %v", err)
	}
	if n := timesApplied(t, pool); n != 1 {
		t.Errorf("migration %d was applied %d times, want once", altersEntries, n)
	}
}

func TestEveryForeignKeyColumnLeadsAnIndex(t *testing.T) {
	pool := testdb.Open(t)
	rows, err := pool.Query(t.Context(), `SELECT c.conrelid::regclass::text, a.attname
		FROM pg_constraint c JOIN pg_attribute a ON a.attrelid = c.conrelid AND a.attnum = c.conkey[1]
		WHERE c.contype = 'f' AND c.connamespace = 'public'::regnamespace
			AND NOT EXISTS (SELECT 1 FROM pg_index i WHERE i.indrelid = c.conrelid AND i.indkey[0] = c.conkey[1])
		ORDER BY 1, 2`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var table, column string
		if err := rows.Scan(&table, &column); err != nil {
			t.Fatal(err)
		}
		t.Errorf("foreign key %s.%s has no index: add one in the migration that adds the key", table, column)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
}
