package db_test

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/db"
	"gocms/api/internal/testdb"
)

// TestMigration130KeepsExistingEntries runs migration 130 over a post and a
// page stored before it, twice as after a partial failure, and compares every
// value they had, their draft and their search vector.
func TestMigration130KeepsExistingEntries(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	t.Cleanup(func() {
		if err := db.Migrate(context.Background(), pool); err != nil {
			t.Errorf("restore migrations: %v", err)
		}
	})
	if _, err := pool.Exec(ctx, `DROP TRIGGER media_references_entry_fields_sync ON entries;
		DROP TRIGGER media_references_draft_fields_sync ON entry_drafts;
		ALTER TABLE entries DROP COLUMN search, DROP COLUMN fields, DROP COLUMN fields_text, DROP COLUMN fields_admin_text, DROP COLUMN source_fields, DROP COLUMN source_type;
		ALTER TABLE entry_drafts DROP COLUMN fields;
		ALTER TABLE entry_revisions DROP COLUMN fields, DROP COLUMN fields_type;
		ALTER TABLE release_entries DROP COLUMN fields;
		ALTER TABLE entries ADD COLUMN search tsvector GENERATED ALWAYS AS (
			setweight(to_tsvector(entry_search_config(lang), title), 'A') ||
			setweight(to_tsvector(entry_search_config(lang), entry_plain_text(body)), 'B')) STORED;
		ALTER TABLE entries ADD CONSTRAINT entries_type_check CHECK (type IN ('post', 'page'));
		ALTER TABLE entry_drafts ADD CONSTRAINT entry_drafts_type_check CHECK (type IN ('post', 'page'));
		DELETE FROM goose_db_version WHERE version_id = 130`); err != nil {
		t.Fatalf("return to the schema before migration 130: %v", err)
	}
	const body = `[{"_type":"block","children":[{"_type":"span","text":"Kept words"}]}]`
	for _, typ := range []string{"post", "page"} {
		id := uuid.New()
		if _, err := pool.Exec(ctx, `INSERT INTO entries (id, type, slug, lang, translation_group, status, title, body, seo, excerpt, version)
			VALUES ($1, $2, 'kept-' || $2, 'en', $3, 'published', 'Kept ' || $2, $4, '{"title":"Kept"}', 'Short', 7)`,
			id, typ, uuid.New(), body); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO entry_drafts (entry_id, type, slug, lang, title, body, seo)
			VALUES ($1, $2, 'kept-' || $2, 'en', 'Draft', $3, '{}')`, id, typ, body); err != nil {
			t.Fatal(err)
		}
	}
	const snapshot = `SELECT jsonb_agg(to_jsonb(e) - '{fields,fields_text,fields_admin_text,source_fields,source_type}'::text[]
			|| jsonb_build_object('draft', to_jsonb(d) - 'fields') ORDER BY e.slug)::text
		FROM entries e JOIN entry_drafts d ON d.entry_id = e.id`
	read := func() (out string) {
		t.Helper()
		if err := pool.QueryRow(ctx, snapshot).Scan(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	before := read()
	for _, run := range []string{"first run", "rerun"} {
		if _, err := pool.Exec(ctx, `DELETE FROM goose_db_version WHERE version_id = 130`); err != nil {
			t.Fatal(err)
		}
		if err := db.Migrate(ctx, pool); err != nil {
			t.Fatalf("%s: %v", run, err)
		}
		if after := read(); after != before {
			t.Errorf("%s changed the entries:\nbefore %s\nafter  %s", run, before, after)
		}
	}
	var empty bool
	if err := pool.QueryRow(ctx, `SELECT bool_and(e.fields = '{}' AND d.fields = '{}' AND e.fields_text = '')
		FROM entries e JOIN entry_drafts d ON d.entry_id = e.id`).Scan(&empty); err != nil {
		t.Fatal(err)
	}
	if !empty {
		t.Error("an entry from before the migration has custom field values")
	}
}
