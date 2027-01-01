package db_test

import (
	"context"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/db"
	"gocms/api/internal/testdb"
)

// TestMigration157ListsPhoneLinks stores phone links under the function of
// migration 152, then runs migration 157 over them twice.
func TestMigration157ListsPhoneLinks(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	t.Cleanup(func() {
		forget(t, pool, 154, 157, 164)
		if err := db.Migrate(context.Background(), pool); err != nil {
			t.Errorf("restore migrations: %v", err)
		}
	})
	if _, err := pool.Exec(ctx, migrationSQL(t, "00152_entry_link_keys.sql")); err != nil {
		t.Fatal(err)
	}
	id := uuid.New()
	if _, err := pool.Exec(ctx, insertLinkingPage, id, []string{"/a/", "tel:+15550100", "/b/"}); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO entry_drafts (entry_id, type, lang, slug, title, body)
		VALUES ($1, 'page', 'en', 'phone', 'Page', '[{"_type":"button","text":"Call","href":"TEL:+15550199"}]')`, id); err != nil {
		t.Fatal(err)
	}
	other := uuid.New()
	if _, err := pool.Exec(ctx, insertLinkingPage, other, []string{"/tel:/"}); err != nil {
		t.Fatal(err)
	}
	// read lists the links of the page, the draft's last, and the transaction
	// that wrote the link of the other page.
	read := func() (links, untouched string) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT COALESCE((SELECT string_agg(position || ' ' || href, ', ' ORDER BY in_draft, position) FROM entry_links WHERE entry_id = $1), ''),
			(SELECT xmin::text FROM entry_links WHERE entry_id = $2)`, id, other).Scan(&links, &untouched); err != nil {
			t.Fatal(err)
		}
		return links, untouched
	}
	links, before := read()
	if links != "1 /a/, 2 /b/" {
		t.Fatalf("links before the migration = %s", links)
	}
	for _, run := range []string{"first run", "rerun"} {
		forget(t, pool, 157)
		if err := db.Migrate(ctx, pool); err != nil {
			t.Fatalf("%s: %v", run, err)
		}
		links, after := read()
		if want := "1 /a/, 2 tel:+15550100, 3 /b/, 1 TEL:+15550199"; links != want {
			t.Errorf("links after the %s = %s, want %s", run, links, want)
		}
		if after != before {
			t.Errorf("the %s wrote the links of a page without a phone number", run)
		}
	}
}

const lockEntry = `SELECT 1 FROM entries WHERE id = $1 FOR NO KEY UPDATE`

// twoPhonePages stores two pages that migration 157 locks and marks it unapplied.
func twoPhonePages(t *testing.T, pool *pgxpool.Pool) (low, high uuid.UUID) {
	t.Helper()
	low, high = uuid.MustParse("00000000-0000-4000-8000-000000000001"), uuid.MustParse("ffffffff-0000-4000-8000-000000000001")
	for _, id := range []uuid.UUID{high, low} {
		if _, err := pool.Exec(t.Context(), insertLinkingPage, id, []string{"tel:+15550100"}); err != nil {
			t.Fatal(err)
		}
	}
	forget(t, pool, 157)
	return low, high
}

// migratesWithoutDeadlock is testdb.LocksInOrder for the migrations. Migrate
// tries again after a deadlock, so only its log shows one.
func migratesWithoutDeadlock(t *testing.T, pool *pgxpool.Pool, first string, firstID any, second string, secondID any) {
	t.Helper()
	events := migrationEvents(t)
	testdb.LocksInOrder(t, pool, func() error { return db.Migrate(t.Context(), pool) }, first, firstID, second, secondID)
	if slices.Contains(events(), "db.migration_deadlock") {
		t.Error("the migration and the other transaction deadlocked")
	}
}

// The other transaction locks the entries against the order of the migration,
// which waits first, so PostgreSQL normally ends the migration and not the save.
func TestMigrateTriesAgainAfterADeadlock(t *testing.T) {
	pool := testdb.Open(t)
	low, high := twoPhonePages(t, pool)
	migrate := func() error { return db.Migrate(t.Context(), pool) }
	for range 5 {
		events := migrationEvents(t)
		if !testdb.LocksAgainstOrder(t, pool, migrate, lockEntry, high, lockEntry, low) {
			forget(t, pool, 157)
			continue
		}
		if got, want := events(), []string{"db.migration_deadlock", "db.migration_applied"}; !slices.Equal(got, want) {
			t.Errorf("logged events = %v, want %v", got, want)
		}
		return
	}
	t.Fatal("PostgreSQL ended the other transaction every time, never the migration")
}

// An old server may save two entries in one transaction during an upgrade. It
// locks them by id; these two are stored the other way round.
func TestMigration157LocksEntriesByID(t *testing.T) {
	pool := testdb.Open(t)
	low, high := twoPhonePages(t, pool)
	migratesWithoutDeadlock(t, pool, lockEntry, low, lockEntry, high)
}

// A save locks the entry and then its draft, also when only the draft has a
// phone link.
func TestMigration157LocksTheEntryOfADraftFirst(t *testing.T) {
	pool := testdb.Open(t)
	id := uuid.New()
	if _, err := pool.Exec(t.Context(), insertLinkingPage, id, []string{"/a/"}); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO entry_drafts (entry_id, type, lang, slug, title, body)
		VALUES ($1, 'page', 'en', 'phone', 'Page', '[{"_type":"button","text":"Call","href":"tel:+15550199"}]')`, id); err != nil {
		t.Fatal(err)
	}
	// The migration has to write the link, as on a site that stored it before.
	if _, err := pool.Exec(t.Context(), `DELETE FROM entry_links WHERE entry_id = $1 AND in_draft`, id); err != nil {
		t.Fatal(err)
	}
	forget(t, pool, 157)
	migratesWithoutDeadlock(t, pool,
		`SELECT 1 FROM entries WHERE id = $1 FOR UPDATE`, id, `SELECT 1 FROM entry_drafts WHERE entry_id = $1 FOR UPDATE`, id)
}
