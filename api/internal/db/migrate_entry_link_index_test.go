package db_test

import (
	"context"
	"testing"

	"gocms/api/internal/testdb"
)

// TestMigration164DropsTheUnusedLinkKeyIndex runs the drop twice, as a partial
// migration can leave it, and checks the unused lookup index is gone.
func TestMigration164DropsTheUnusedLinkKeyIndex(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	if _, err := pool.Exec(ctx, `CREATE INDEX entry_links_key_md5 ON entry_links (md5(key))`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := pool.Exec(context.Background(), `DROP INDEX IF EXISTS entry_links_key_md5`); err != nil {
			t.Errorf("drop the test index: %v", err)
		}
	})
	exists := func() bool {
		t.Helper()
		var index *string
		if err := pool.QueryRow(ctx, `SELECT to_regclass('entry_links_key_md5')::text`).Scan(&index); err != nil {
			t.Fatal(err)
		}
		return index != nil
	}
	up := migrationUp(t, "00164_drop_entry_links_key_md5.sql")
	if _, err := pool.Exec(ctx, up); err != nil {
		t.Fatalf("first run: %v", err)
	}
	if exists() {
		t.Fatal("entry_links_key_md5 still exists after the first run")
	}
	if _, err := pool.Exec(ctx, up); err != nil {
		t.Fatalf("rerun: %v", err)
	}
	if exists() {
		t.Fatal("entry_links_key_md5 exists after the rerun")
	}
}
