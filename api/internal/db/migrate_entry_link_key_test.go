package db_test

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/db"
	"gocms/api/internal/testdb"
)

// TestMigration152RekeysLinks stores a link under the functions of migration
// 149, then runs migration 152 over it twice.
func TestMigration152RekeysLinks(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	t.Cleanup(func() {
		// Without this, Migrate leaves the functions of 149 in place.
		if _, err := pool.Exec(context.Background(), `DELETE FROM goose_db_version WHERE version_id = 152`); err != nil {
			t.Errorf("forget migration 152: %v", err)
		}
		if err := db.Migrate(context.Background(), pool); err != nil {
			t.Errorf("restore migrations: %v", err)
		}
	})
	before, err := os.ReadFile("migrations/00149_entry_link_text.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, strings.ReplaceAll(string(before), "-- +goose", "--")); err != nil {
		t.Fatal(err)
	}
	id := uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO entries (id, type, slug, lang, translation_group, status, title, body)
		VALUES ($1, 'page', 'rekey', 'en', $1, 'published', 'Page', '[{"_type":"button","text":"Go","href":"/blog/%2F/../target/"}]')`, id); err != nil {
		t.Fatal(err)
	}
	read := func() (key string) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT key FROM entry_links WHERE entry_id = $1`, id).Scan(&key); err != nil {
			t.Fatal(err)
		}
		return key
	}
	if got := read(); got != "/blog/../target/" {
		t.Fatalf("key before the migration = %q", got)
	}
	for _, run := range []string{"first run", "rerun"} {
		if _, err := pool.Exec(ctx, `DELETE FROM goose_db_version WHERE version_id = 152`); err != nil {
			t.Fatal(err)
		}
		if err := db.Migrate(ctx, pool); err != nil {
			t.Fatalf("%s: %v", run, err)
		}
		if got := read(); got != "/blog/%2F/../target/" {
			t.Errorf("key after the %s = %q, want the slashes as they were", run, got)
		}
		var indexes string
		if err := pool.QueryRow(ctx, `SELECT string_agg(indexdef, ';') FROM pg_indexes WHERE tablename = 'entry_links' AND indexname LIKE 'entry_links_key%'`).Scan(&indexes); err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(indexes, "USING btree (md5(key))") || strings.Contains(indexes, ";") {
			t.Errorf("indexes after the %s = %s, want one index on md5(key)", run, indexes)
		}
	}
}
