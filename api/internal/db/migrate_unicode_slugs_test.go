package db_test

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/testdb"
)

// TestMigration176KeepsOldSlugsAndReruns returns the three slug constraints to
// their old ASCII form, stores rows that satisfy it, and runs the migration
// twice as after a partial failure. The old rows are valid under the widened
// structural checks, so validation only scans them and changes nothing.
func TestMigration176KeepsOldSlugsAndReruns(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })

	oldRule := `CHECK (slug ~ '^[a-z0-9]+(-[a-z0-9]+)*$')`
	for _, table := range []string{"entries", "entry_drafts", "terms"} {
		if _, err := tx.Exec(ctx, `ALTER TABLE `+table+` DROP CONSTRAINT IF EXISTS `+table+`_slug_check`); err != nil {
			t.Fatalf("drop %s constraint: %v", table, err)
		}
		if _, err := tx.Exec(ctx, `ALTER TABLE `+table+` ADD CONSTRAINT `+table+`_slug_check `+oldRule); err != nil {
			t.Fatalf("restore old %s constraint: %v", table, err)
		}
	}

	entryID := uuid.New()
	if _, err := tx.Exec(ctx, `INSERT INTO entries (id, type, slug, lang, translation_group, title)
		VALUES ($1, 'post', 'old-ascii-slug', 'en', $2, 'Old ASCII')`, entryID, uuid.New()); err != nil {
		t.Fatalf("insert old-rule entry: %v", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO entry_drafts (entry_id, type, slug, lang, title)
		VALUES ($1, 'post', 'old-ascii-slug', 'en', 'Old ASCII draft')`, entryID); err != nil {
		t.Fatalf("insert old-rule draft: %v", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO terms (id, taxonomy, lang, slug, name, translation_group)
		VALUES ($1, 'tag', 'en', 'old-ascii-term', 'Old ASCII term', $2)`, uuid.New(), uuid.New()); err != nil {
		t.Fatalf("insert old-rule term: %v", err)
	}

	up := migrationUp(t, "00176_unicode_slugs.sql")
	for run := 1; run <= 2; run++ {
		if _, err := tx.Exec(ctx, up); err != nil {
			t.Fatalf("run %d: %v", run, err)
		}
	}

	var validated int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM pg_constraint
		WHERE conname IN ('entries_slug_check', 'entry_drafts_slug_check', 'terms_slug_check') AND convalidated`).Scan(&validated); err != nil {
		t.Fatal(err)
	}
	if validated != 3 {
		t.Fatalf("validated slug constraints = %d, want 3", validated)
	}
	var kept int
	if err := tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM entries WHERE slug = 'old-ascii-slug')
		+ (SELECT count(*) FROM entry_drafts WHERE slug = 'old-ascii-slug')
		+ (SELECT count(*) FROM terms WHERE slug = 'old-ascii-term')`).Scan(&kept); err != nil {
		t.Fatal(err)
	}
	if kept != 3 {
		t.Fatalf("old rows kept = %d, want 3", kept)
	}

	newID := uuid.New()
	if _, err := tx.Exec(ctx, `INSERT INTO entries (id, type, slug, lang, translation_group, title)
		VALUES ($1, 'post', 'café', 'en', $2, 'Café')`, newID, uuid.New()); err != nil {
		t.Fatalf("insert non-ASCII entry: %v", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO entry_drafts (entry_id, type, slug, lang, title)
		VALUES ($1, 'post', 'café', 'en', 'Café draft')`, newID); err != nil {
		t.Fatalf("insert non-ASCII draft: %v", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO terms (id, taxonomy, lang, slug, name, translation_group)
		VALUES ($1, 'tag', 'en', 'café', 'Café', $2)`, uuid.New(), uuid.New()); err != nil {
		t.Fatalf("insert non-ASCII term: %v", err)
	}
}
