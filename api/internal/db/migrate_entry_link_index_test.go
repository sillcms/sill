package db_test

import (
	"testing"

	"gocms/api/internal/testdb"
)

// TestMigration164DropsTheUnusedLinkKeyIndex runs the drop twice, as a partial
// migration can leave it, and checks the unused lookup index is gone.
func TestMigration164DropsTheUnusedLinkKeyIndex(t *testing.T) {
	pool := testdb.Open(t)
	up := migrationUp(t, "00164_drop_entry_links_key_md5.sql")
	for _, run := range []string{"first run", "rerun"} {
		if _, err := pool.Exec(t.Context(), up); err != nil {
			t.Fatalf("%s: %v", run, err)
		}
	}
	var index *string
	if err := pool.QueryRow(t.Context(), `SELECT to_regclass('entry_links_key_md5')::text`).Scan(&index); err != nil {
		t.Fatal(err)
	}
	if index != nil {
		t.Fatalf("entry_links_key_md5 still exists as %s", *index)
	}
}
