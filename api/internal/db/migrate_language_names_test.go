package db_test

import (
	"testing"

	"gocms/api/internal/db"
	"gocms/api/internal/testdb"
)

func TestMigration038NamesEveryExistingLanguage(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	testdb.RemoveLanguages(t, pool, "pt-br")
	t.Cleanup(func() { testdb.RemoveLanguages(t, pool, "pt-br") })
	if _, err := pool.Exec(ctx, `ALTER TABLE languages DROP COLUMN name`); err != nil {
		t.Fatalf("drop name column: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO languages (code, url_prefix) VALUES ('pt-br', 'pt-br')`); err != nil {
		t.Fatalf("insert legacy language: %v", err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM goose_db_version WHERE version_id = 38`); err != nil {
		t.Fatalf("mark migration 38 unapplied: %v", err)
	}

	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatalf("rerun migrations: %v", err)
	}
	for code, want := range map[string]string{"en": "English", "pt-br": "PT-BR"} {
		var name string
		if err := pool.QueryRow(ctx, `SELECT name FROM languages WHERE code = $1`, code).Scan(&name); err != nil {
			t.Fatal(err)
		}
		if name != want {
			t.Errorf("%s name = %q, want %q", code, name, want)
		}
	}
}
