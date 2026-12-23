package db_test

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/testdb"
)

// TestMigration117DeniesAccountsToExistingImports checks that import runs from
// before the column get no account creation, that a run inserted without the
// column gets none either, and that a rerun keeps a stored decision.
func TestMigration117DeniesAccountsToExistingImports(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	up := migrationUp(t, "00117_wordpress_import_account_creation.sql")
	// t.Context is already cancelled when cleanups run.
	t.Cleanup(func() {
		if _, err := pool.Exec(context.Background(), up); err != nil {
			t.Errorf("restore the column: %v", err)
		}
	})
	if _, err := pool.Exec(ctx, `ALTER TABLE wordpress_import_runs DROP COLUMN create_accounts`); err != nil {
		t.Fatal(err)
	}
	insert := func(status string) uuid.UUID {
		t.Helper()
		id := uuid.New()
		if _, err := pool.Exec(ctx, `INSERT INTO wordpress_import_runs (id, mode, source, source_ref, filename, storage_key, sha256, size_bytes, status)
			VALUES ($1, 'import', 'wxr', 'site', 'export.xml', $2, repeat('0', 64), 1, $3)`, id, id.String(), status); err != nil {
			t.Fatalf("insert %s run: %v", status, err)
		}
		return id
	}
	want := map[uuid.UUID]bool{}
	for _, status := range []string{"queued", "running", "failed"} {
		want[insert(status)] = false
	}
	for run := 1; run <= 2; run++ {
		if _, err := pool.Exec(ctx, up); err != nil {
			t.Fatalf("run %d: %v", run, err)
		}
		for id, allowed := range want {
			var got bool
			var status string
			if err := pool.QueryRow(ctx, `SELECT create_accounts, status FROM wordpress_import_runs WHERE id = $1`, id).Scan(&got, &status); err != nil {
				t.Fatal(err)
			}
			if got != allowed {
				t.Errorf("run %d: %s import create_accounts = %v, want %v", run, status, got, allowed)
			}
		}
		want[insert("queued")] = false
		decided := insert("queued")
		if _, err := pool.Exec(ctx, `UPDATE wordpress_import_runs SET create_accounts = true WHERE id = $1`, decided); err != nil {
			t.Fatal(err)
		}
		want[decided] = true
	}
}
