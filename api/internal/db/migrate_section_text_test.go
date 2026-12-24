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

// TestMigration140ForgetsHiddenSectionText stores an entry under the search
// function of migration 110, then runs migration 140 over it twice.
func TestMigration140ForgetsHiddenSectionText(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	t.Cleanup(func() {
		if err := db.Migrate(context.Background(), pool); err != nil {
			t.Errorf("restore migrations: %v", err)
		}
	})
	before, err := os.ReadFile("migrations/00110_section_search.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, strings.ReplaceAll(string(before), "-- +goose", "--")); err != nil {
		t.Fatal(err)
	}
	id := uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO entries (id, type, slug, lang, translation_group, status, title, body)
		VALUES ($1, 'page', 'hidden-section', 'en', $1, 'published', 'Page',
			'[{"_type":"sectionInstall","settings":{"hidden":true},"children":[{"text":"zebra"}]},{"_type":"block","children":[{"text":"giraffe"}]}]')`, id); err != nil {
		t.Fatal(err)
	}
	read := func() (search string) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT search::text FROM entries WHERE id = $1`, id).Scan(&search); err != nil {
			t.Fatal(err)
		}
		return search
	}
	if got := read(); !strings.Contains(got, "zebra") {
		t.Fatalf("search before the migration = %s, want the hidden word in it", got)
	}
	for _, run := range []string{"first run", "rerun"} {
		if _, err := pool.Exec(ctx, `DELETE FROM goose_db_version WHERE version_id = 140`); err != nil {
			t.Fatal(err)
		}
		if err := db.Migrate(ctx, pool); err != nil {
			t.Fatalf("%s: %v", run, err)
		}
		if got := read(); strings.Contains(got, "zebra") || !strings.Contains(got, "giraff") {
			t.Errorf("search after the %s = %s, want only the visible word", run, got)
		}
	}
}
