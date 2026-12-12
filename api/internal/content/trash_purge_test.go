package content_test

import (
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
		if _, err := pool.Exec(ctx, `UPDATE entries SET trashed_at = now() - make_interval(days => $2) WHERE id = $1`, e.ID, daysAgo); err != nil {
			t.Fatalf("age %s: %v", slug, err)
		}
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
