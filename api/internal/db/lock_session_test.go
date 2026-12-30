package db_test

import (
	"testing"

	"gocms/api/internal/db"
	"gocms/api/internal/testdb"
)

// PostgreSQL ends a closed session a moment later, so a lock that only the end
// of the session frees would still refuse whoever tries it next.
func TestCloseSessionFreesTheLockBeforeItReturns(t *testing.T) {
	pool := testdb.Open(t)
	const key = 7_312_260_419
	next, err := pool.Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer next.Release()
	for range 200 {
		conn, err := db.LockSession(t.Context(), pool, key)
		if err != nil {
			t.Fatal(err)
		}
		db.CloseSession(conn)
		var free bool
		if err := next.QueryRow(t.Context(), `SELECT pg_try_advisory_lock($1)`, key).Scan(&free); err != nil {
			t.Fatal(err)
		}
		if !free {
			t.Fatal("the lock was still held after CloseSession")
		}
		if _, err := next.Exec(t.Context(), `SELECT pg_advisory_unlock($1)`, key); err != nil {
			t.Fatal(err)
		}
	}
}
