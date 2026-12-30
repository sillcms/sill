package content_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/comments"
	"gocms/api/internal/content"
	"gocms/api/internal/deploy"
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

func TestPurgeTrashWaitsForModeration(t *testing.T) {
	pool := testdb.Open(t)
	purgePool := testdb.OpenWithParam(t, pool, "application_name", "purge_moderation_lock_test")
	store := content.NewStore(purgePool, &testdb.Notifier{})
	author := &auth.User{ID: testdb.User(t, pool, "administrator"), Role: auth.RoleAdministrator}
	entry, err := store.Create(t.Context(), validInput("purge-moderation-lock", "en"), author)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO comments (id, entry_id, name, body)
		VALUES (gen_random_uuid(), $1, 'A visitor', 'Text')`, entry.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetStatus(t.Context(), entry.ID, "trash"); err != nil {
		t.Fatal(err)
	}
	testdb.BackdateTrash(t, pool, entry.ID, 31)

	holder, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holder.Rollback(context.WithoutCancel(t.Context())) }()
	if _, err := holder.Exec(t.Context(), `SELECT pg_advisory_xact_lock(hashtext('comment_moderation'))`); err != nil {
		t.Fatal(err)
	}
	purged := make(chan error, 1)
	go func() { purged <- store.PurgeTrash(t.Context()) }()

	waiting := false
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		select {
		case err := <-purged:
			t.Fatalf("PurgeTrash finished while moderation held its lock: %v", err)
		default:
		}
		if err := pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM pg_stat_activity
			WHERE datname = current_database() AND application_name = $1 AND pid <> pg_backend_pid() AND state = 'active'
			AND wait_event_type = 'Lock' AND wait_event = 'advisory'
			AND query LIKE '%pg_advisory_xact_lock%')`, "purge_moderation_lock_test").Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("PurgeTrash never waited for the moderation lock")
		}
	}
	if err := holder.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := <-purged; err != nil {
		t.Fatalf("PurgeTrash: %v", err)
	}
	var exists bool
	if err := pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM entries WHERE id = $1)`, entry.ID).Scan(&exists); err != nil {
		t.Fatal(err)
	}
	if exists {
		t.Fatal("the expired trash entry stayed after moderation released the lock")
	}
}

// Deleting an entry for good cascades to its comments in the order PostgreSQL
// finds them, while moderation locks them in id order. The deletion takes the
// moderation lock first, so the two cannot hold one comment each while asking
// for the other.
func TestDeleteAndModerationDoNotDeadlock(t *testing.T) {
	pool := testdb.Open(t)
	deletePool := testdb.OpenWithParam(t, pool, "application_name", "delete_deadlock_test")
	store := content.NewStore(deletePool, &testdb.Notifier{})
	author := &auth.User{ID: testdb.User(t, pool, "administrator"), Role: auth.RoleAdministrator}
	entry, err := store.Create(t.Context(), validInput("delete-with-comments", "en"), author)
	if err != nil {
		t.Fatal(err)
	}
	low, high := uuid.MustParse("00000000-0000-4000-8000-000000000001"), uuid.MustParse("ffffffff-0000-4000-8000-000000000001")
	// The high id is written first and is newer, so a scan of the table and one
	// of the comments of the entry both reach it before the low id.
	for _, row := range []struct {
		id        uuid.UUID
		createdAt string
	}{
		{high, "2024-01-02 00:00:00+00"},
		{low, "2024-01-01 00:00:00+00"},
	} {
		if _, err := pool.Exec(t.Context(), `INSERT INTO comments (id, entry_id, name, body, created_at)
			VALUES ($1, $2, 'A visitor', 'Text', $3)`, row.id, entry.ID, row.createdAt); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := pool.Exec(t.Context(), `CREATE FUNCTION test_sleep_on_comment_delete() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF OLD.id = '`+high.String()+`' THEN PERFORM pg_sleep(0.5); END IF;
			RETURN OLD;
		END $$`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `CREATE TRIGGER test_sleep_on_comment_delete BEFORE DELETE ON comments
		FOR EACH ROW EXECUTE FUNCTION test_sleep_on_comment_delete()`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DROP TRIGGER IF EXISTS test_sleep_on_comment_delete ON comments`)
		_, _ = pool.Exec(context.Background(), `DROP FUNCTION IF EXISTS test_sleep_on_comment_delete()`)
	})

	deleted, moderated := make(chan error, 1), make(chan error, 1)
	go func() {
		_, err := store.Delete(t.Context(), entry.ID, nil)
		deleted <- err
	}()
	waitForPgSleep(t, pool, "delete_deadlock_test")
	moderation := comments.NewStore(pool, deploy.NotifierFunc(deploy.RecordTagsTx))
	go func() {
		_, err := moderation.BulkModerate(t.Context(), []comments.VersionedItem{{ID: low, Version: 1}, {ID: high, Version: 1}}, comments.StateApproved)
		moderated <- err
	}()

	if err := <-deleted; err != nil {
		t.Errorf("Delete: %v", err)
	}
	if err := <-moderated; !errors.Is(err, comments.ErrNotFound) {
		t.Errorf("BulkModerate: %v, want ErrNotFound after the entry's comments were deleted", err)
	}
}

// The purge deletes an entry that is not on the site, but a redirect it takes
// along is, so the front door has to hear of it.
func TestPurgeTrashRemovesRedirectsAtTheRoot(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	notifier := &testdb.Notifier{}
	store := content.NewStore(pool, notifier)
	author := &auth.User{ID: testdb.User(t, pool, "administrator"), Role: auth.RoleAdministrator}
	e, err := store.Create(ctx, validInput("purge-root", "en"), author)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO redirects (id, source_path, target, status, entry_id)
		VALUES (gen_random_uuid(), '/', '/blog/purge-root/', 301, $1), (gen_random_uuid(), '/purge-old/', '/blog/purge-root/', 301, $1)`, e.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetStatus(ctx, e.ID, "trash"); err != nil {
		t.Fatal(err)
	}
	testdb.BackdateTrash(t, pool, e.ID, 31)
	notifier.Reset()
	if err := store.PurgeTrash(ctx); err != nil {
		t.Fatal(err)
	}

	rows, err := pool.Query(ctx, `SELECT source_path FROM redirects ORDER BY source_path`)
	if err != nil {
		t.Fatal(err)
	}
	left, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(left, []string{"/purge-old/"}) {
		t.Errorf("redirects after the purge = %v, want only /purge-old/", left)
	}
	if tags := notifier.Tags(); !slices.Equal(tags, []string{"redirects"}) {
		t.Errorf("tags of the purge = %v, want redirects", tags)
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

func trashedDaysAgo(t *testing.T, store *content.Store, pool *pgxpool.Pool, slug string, daysAgo int) uuid.UUID {
	t.Helper()
	author := &auth.User{ID: testdb.User(t, pool, "administrator"), Role: auth.RoleAdministrator}
	e, err := store.Create(t.Context(), validInput(slug, "en"), author)
	if err != nil {
		t.Fatalf("create %s: %v", slug, err)
	}
	if _, err := store.SetStatus(t.Context(), e.ID, "trash"); err != nil {
		t.Fatalf("trash %s: %v", slug, err)
	}
	testdb.BackdateTrash(t, pool, e.ID, daysAgo)
	return e.ID
}

func entryTrashedAt(t *testing.T, pool *pgxpool.Pool, id uuid.UUID) *time.Time {
	t.Helper()
	var at *time.Time
	if err := pool.QueryRow(t.Context(), `SELECT trashed_at FROM entries WHERE id = $1`, id).Scan(&at); err != nil {
		t.Fatalf("entry %s: %v", id, err)
	}
	return at
}

// A restore that stopped after pg_restore leaves the marker and the backup's
// trashed_at. The next purge must give that trash fresh days instead of
// deleting it, clear the marker, and purge normally from then on.
func TestPurgeTrashFinishesARestoreLeftUnfinished(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	store := content.NewStore(pool, &testdb.Notifier{})
	restored := trashedDaysAgo(t, store, pool, "restore-left", 45)
	if err := content.MarkRestore(ctx, pool); err != nil {
		t.Fatal(err)
	}

	if err := store.PurgeTrash(ctx); err != nil {
		t.Fatalf("purge: %v", err)
	}
	if at := entryTrashedAt(t, pool, restored); at == nil || time.Since(*at) > time.Minute {
		t.Errorf("restored trash trashed_at = %v, want about now", at)
	}
	var markers int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM trash_restore_marker`).Scan(&markers); err != nil || markers != 0 {
		t.Fatalf("marker rows after the purge = %d (%v), want 0", markers, err)
	}

	testdb.BackdateTrash(t, pool, restored, 45)
	if err := store.PurgeTrash(ctx); err != nil {
		t.Fatalf("second purge: %v", err)
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM entries WHERE id = $1`, restored).Scan(&n); err != nil || n != 0 {
		t.Errorf("expired trash left after the marker was cleared: %d (%v)", n, err)
	}
}

// A restore that starts while a purge runs writes its marker before
// pg_restore. Every delete the purge has not committed yet waits for the
// marker and then stops, so none can land on restored rows.
func TestPurgeTrashStopsWhenARestoreStarts(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	store := content.NewStore(pool, &testdb.Notifier{})
	expired := trashedDaysAgo(t, store, pool, "restore-race", 45)

	restore, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = restore.Rollback(context.WithoutCancel(ctx)) }()
	if _, err := restore.Exec(ctx, `INSERT INTO trash_restore_marker DEFAULT VALUES`); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- store.PurgeTrash(ctx) }()

	// Wait until the purge's delete is blocked on the marker table.
	deadline := time.Now().Add(10 * time.Second)
	for {
		var waiting bool
		if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_locks
			WHERE NOT granted AND relation = to_regclass('trash_restore_marker'))`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("purge finished without waiting for the restore: %v", err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("the purge never waited for the restore marker")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := restore.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	if err := <-done; err == nil {
		t.Error("purge returned nil after a restore started, want an error so it runs again")
	}
	if entryTrashedAt(t, pool, expired) == nil {
		t.Error("the purge deleted an entry after the restore marker was written")
	}
}

func waitForPgSleep(t *testing.T, pool *pgxpool.Pool, applicationName string) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		var sleeping bool
		if err := pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM pg_stat_activity
			WHERE datname = current_database() AND application_name = $1 AND wait_event = 'PgSleep')`, applicationName).Scan(&sleeping); err != nil {
			t.Fatal(err)
		}
		if sleeping {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("no session is in pg_sleep")
		}
	}
}
