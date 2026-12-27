package db_test

import (
	"testing"

	"gocms/api/internal/db"
	"gocms/api/internal/testdb"
)

func TestLockTextTxHoldsOneTextOfOneKind(t *testing.T) {
	pool := testdb.Open(t)
	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(t.Context()) }()
	if err := db.LockTextTx(t.Context(), tx, "a kind", "a text"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		kind, text string
		free       bool
	}{{"a kind", "a text", false}, {"a kind", "another text", true}, {"another kind", "a text", true}} {
		var free bool
		if err := pool.QueryRow(t.Context(), `SELECT pg_try_advisory_xact_lock(hashtext($1), hashtext($2))`, tc.kind, tc.text).Scan(&free); err != nil {
			t.Fatal(err)
		}
		if free != tc.free {
			t.Errorf("lock %q %q free = %v, want %v", tc.kind, tc.text, free, tc.free)
		}
	}
}
