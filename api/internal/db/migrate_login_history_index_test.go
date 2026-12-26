package db_test

import (
	"context"
	"strings"
	"testing"

	"gocms/api/internal/testdb"
)

// TestMigration171IndexesLoginHistoryByCreation runs the migration twice, as a
// partial migration can leave the index behind, and checks its leading columns.
func TestMigration171IndexesLoginHistoryByCreation(t *testing.T) {
	pool := testdb.Open(t)
	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	up := migrationUp(t, "00171_login_history_created_at.sql")
	for run := 1; run <= 2; run++ {
		if _, err := tx.Exec(t.Context(), up); err != nil {
			t.Fatalf("run %d: %v", run, err)
		}
	}
	var definition string
	if err := tx.QueryRow(t.Context(), `SELECT indexdef FROM pg_indexes
		WHERE schemaname = 'public' AND indexname = 'login_history_created_idx'`).Scan(&definition); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(definition, "(created_at DESC, id)") {
		t.Fatalf("login_history_created_idx = %q, want created_at DESC first", definition)
	}
}
