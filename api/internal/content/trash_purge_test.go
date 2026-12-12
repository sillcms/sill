package content_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/testdb"
)

func TestTrashSetsAndClearsTrashedAt(t *testing.T) {
	pool := testdb.Open(t)
	store := content.NewStore(pool, &testdb.Notifier{})
	author := &auth.User{ID: testdb.User(t, pool, "administrator"), Role: auth.RoleAdministrator}
	entry, err := store.Create(t.Context(), validInput("trash-stamp", "en"), author)
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	if _, err := store.SetStatus(t.Context(), entry.ID, "trash"); err != nil {
		t.Fatalf("trash: %v", err)
	}
	got, err := store.Get(t.Context(), entry.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.TrashedAt == nil || time.Since(*got.TrashedAt) > time.Minute {
		t.Fatalf("trashed_at = %v, want about now", got.TrashedAt)
	}
	if got.PurgeAt == nil || !got.PurgeAt.Equal(got.TrashedAt.Add(30*24*time.Hour)) {
		t.Fatalf("purge_at = %v, want trashed_at plus 30 days", got.PurgeAt)
	}

	got, err = store.SetStatus(t.Context(), entry.ID, "draft")
	if err != nil {
		t.Fatalf("restore: %v", err)
	}
	if got.TrashedAt != nil || got.PurgeAt != nil {
		t.Fatalf("after restore trashed_at = %v, purge_at = %v; want both nil", got.TrashedAt, got.PurgeAt)
	}
}

func TestPurgeTrashDeletesOnlyExpiredTrash(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	store := content.NewStore(pool, &testdb.Notifier{})
	author := &auth.User{ID: testdb.User(t, pool, "administrator"), Role: auth.RoleAdministrator}
	termID := uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO terms (id, taxonomy, lang, slug, name, translation_group)
		VALUES ($1, 'tag', 'en', 'purge-tag', 'Purge', $1)`, termID); err != nil {
		t.Fatalf("insert term: %v", err)
	}
	trashed := func(slug string, daysAgo int) uuid.UUID {
		t.Helper()
		e, err := store.Create(ctx, validInput(slug, "en"), author)
		if err != nil {
			t.Fatalf("create %s: %v", slug, err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO entry_terms (entry_id, term_id) VALUES ($1, $2)`, e.ID, termID); err != nil {
			t.Fatalf("tag %s: %v", slug, err)
		}
		if _, err := store.SetStatus(ctx, e.ID, "trash"); err != nil {
			t.Fatalf("trash %s: %v", slug, err)
		}
		testdb.BackdateTrash(t, pool, e.ID, daysAgo)
		return e.ID
	}
	expired := trashed("purge-old", 31)
	recent := trashed("purge-recent", 29)
	restored := trashed("purge-restored", 31)
	if _, err := store.SetStatus(ctx, restored, "draft"); err != nil {
		t.Fatalf("restore: %v", err)
	}

	if err := store.PurgeTrash(ctx); err != nil {
		t.Fatalf("purge: %v", err)
	}

	count := func(query string, id uuid.UUID) int {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, query, id).Scan(&n); err != nil {
			t.Fatalf("count: %v", err)
		}
		return n
	}
	for _, q := range []string{
		`SELECT count(*) FROM entries WHERE id = $1`,
		`SELECT count(*) FROM entry_revisions WHERE entry_id = $1`,
		`SELECT count(*) FROM entry_terms WHERE entry_id = $1`,
	} {
		if n := count(q, expired); n != 0 {
			t.Errorf("%s for the entry trashed 31 days ago = %d, want 0", q, n)
		}
	}
	for name, id := range map[string]uuid.UUID{"trashed 29 days ago": recent, "restored": restored} {
		if n := count(`SELECT count(*) FROM entries WHERE id = $1`, id); n != 1 {
			t.Errorf("entry %s was deleted", name)
		}
	}
}

func TestTrashedEntryAlwaysHasTrashedAt(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	store := content.NewStore(pool, &testdb.Notifier{})
	author := &auth.User{ID: testdb.User(t, pool, "administrator"), Role: auth.RoleAdministrator}
	e, err := store.Create(ctx, validInput("trash-raw", "en"), author)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	// A write outside the store, like the rows the migration backfills,
	// still starts the 30 days now, so the day's purge keeps the entry.
	if _, err := pool.Exec(ctx, `UPDATE entries SET status = 'trash' WHERE id = $1`, e.ID); err != nil {
		t.Fatalf("trash: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE entries SET trashed_at = NULL WHERE id = $1`, e.ID); err != nil {
		t.Fatalf("clear trashed_at: %v", err)
	}
	if err := store.PurgeTrash(ctx); err != nil {
		t.Fatalf("purge: %v", err)
	}
	got, err := store.Get(ctx, e.ID)
	if err != nil {
		t.Fatalf("get after purge: %v", err)
	}
	if got.TrashedAt == nil || time.Since(*got.TrashedAt) > time.Minute {
		t.Fatalf("trashed_at = %v, want about now", got.TrashedAt)
	}
}

func TestTrashedAtIsSetByTheDatabase(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	store := content.NewStore(pool, &testdb.Notifier{})
	author := &auth.User{ID: testdb.User(t, pool, "administrator"), Role: auth.RoleAdministrator}
	trashedAt := func(id uuid.UUID) time.Time {
		t.Helper()
		var at *time.Time
		if err := pool.QueryRow(ctx, `SELECT trashed_at FROM entries WHERE id = $1`, id).Scan(&at); err != nil {
			t.Fatalf("read trashed_at: %v", err)
		}
		if at == nil {
			t.Fatal("trashed_at is NULL for an entry in the trash")
		}
		return *at
	}
	recent := func(name string, at time.Time) {
		t.Helper()
		if time.Since(at) > time.Minute || time.Until(at) > time.Minute {
			t.Errorf("%s: trashed_at = %v, want about now", name, at)
		}
	}

	// An insert straight into the trash, as an import or a copy of every
	// entry column would write it, gets now() and not the old value.
	inserted := uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO entries (id, type, slug, lang, translation_group, status, title, trashed_at)
		VALUES ($1, 'post', 'trash-insert', 'en', $1, 'trash', 'Old', now() - interval '90 days')`, inserted); err != nil {
		t.Fatalf("insert: %v", err)
	}
	recent("insert into trash", trashedAt(inserted))

	// Moving an entry into the trash ignores a supplied trashed_at too.
	moved, err := store.Create(ctx, validInput("trash-move", "en"), author)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE entries SET status = 'trash', trashed_at = now() - interval '90 days' WHERE id = $1`, moved.ID); err != nil {
		t.Fatalf("trash: %v", err)
	}
	recent("move into trash", trashedAt(moved.ID))

	// An entry that stays in the trash cannot be back-dated, and the purge
	// keeps it.
	before := trashedAt(moved.ID)
	if _, err := pool.Exec(ctx, `UPDATE entries SET trashed_at = now() - interval '90 days' WHERE id = $1`, moved.ID); err != nil {
		t.Fatalf("backdate: %v", err)
	}
	if got := trashedAt(moved.ID); !got.Equal(before) {
		t.Errorf("back-dated trashed_at = %v, want it kept at %v", got, before)
	}
	if err := store.PurgeTrash(ctx); err != nil {
		t.Fatalf("purge: %v", err)
	}
	for name, id := range map[string]uuid.UUID{"inserted": inserted, "moved": moved.ID} {
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM entries WHERE id = $1`, id).Scan(&n); err != nil || n != 1 {
			t.Errorf("%s entry purged (count %d, err %v)", name, n, err)
		}
	}
}

func TestPurgeTrashSkipsAnEntryItCannotDelete(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	store := content.NewStore(pool, &testdb.Notifier{})
	author := &auth.User{ID: testdb.User(t, pool, "administrator"), Role: auth.RoleAdministrator}
	trashed := func(slug string, daysAgo int) uuid.UUID {
		t.Helper()
		e, err := store.Create(ctx, validInput(slug, "en"), author)
		if err != nil {
			t.Fatalf("create %s: %v", slug, err)
		}
		if _, err := store.SetStatus(ctx, e.ID, "trash"); err != nil {
			t.Fatalf("trash %s: %v", slug, err)
		}
		testdb.BackdateTrash(t, pool, e.ID, daysAgo)
		return e.ID
	}
	// The oldest candidate goes first, so a stop on its error would keep
	// the other one.
	stuck := trashed("purge-stuck", 40)
	next := trashed("purge-next", 31)
	if _, err := pool.Exec(ctx, `CREATE FUNCTION test_refuse_purge() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN RAISE EXCEPTION 'refused'; END; $$`); err != nil {
		t.Fatalf("create function: %v", err)
	}
	if _, err := pool.Exec(ctx, `CREATE TRIGGER test_refuse_purge BEFORE DELETE ON entries
		FOR EACH ROW WHEN (OLD.id = '`+stuck.String()+`') EXECUTE FUNCTION test_refuse_purge()`); err != nil {
		t.Fatalf("create trigger: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DROP TRIGGER IF EXISTS test_refuse_purge ON entries`)
		_, _ = pool.Exec(context.Background(), `DROP FUNCTION IF EXISTS test_refuse_purge()`)
	})

	err := store.PurgeTrash(ctx)
	if err == nil || !strings.Contains(err.Error(), stuck.String()) {
		t.Errorf("purge error = %v, want one naming %s", err, stuck)
	}
	count := func(id uuid.UUID) int {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM entries WHERE id = $1`, id).Scan(&n); err != nil {
			t.Fatalf("count: %v", err)
		}
		return n
	}
	if count(stuck) != 1 {
		t.Error("the entry the database refused to delete is gone")
	}
	if count(next) != 0 {
		t.Error("the entry after the failing one was not purged")
	}
}
