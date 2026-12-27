package terms_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/content"
	"gocms/api/internal/terms"
	"gocms/api/internal/testdb"
)

// An entry can get a term while a write that removes the term waits for its
// locks. A publish of that entry at a new address then holds it and takes the
// redirects, and neither write may fail.
func TestAnEntryTaggedWhileATermWriteWaits(t *testing.T) {
	for name, write := range map[string]func(context.Context, *terms.Store, uuid.UUID, uuid.UUID) error{
		"merge": func(ctx context.Context, s *terms.Store, id, into uuid.UUID) error {
			_, err := s.Merge(ctx, id, into, true)
			return err
		},
		"delete": func(ctx context.Context, s *terms.Store, id, _ uuid.UUID) error {
			_, err := s.Delete(ctx, id, true)
			return err
		},
		"bulk delete": func(ctx context.Context, s *terms.Store, id, into uuid.UUID) error {
			return s.BulkDelete(ctx, []uuid.UUID{id, into}, true)
		},
	} {
		t.Run(name, func(t *testing.T) {
			pool := testdb.Open(t)
			ctx := t.Context()
			notify := &testdb.Notifier{}
			store := terms.NewStore(pool, notify)
			// The write locks both or neither: it locks by id, and the older
			// term is the one held here.
			held := createTerm(t, store, tagInput(uniqueSlug("held"), "en")).ID
			id := createTerm(t, store, tagInput(uniqueSlug("gone"), "en")).ID
			if name == "delete" {
				held = id
			}
			entry := createEntry(t, pool, content.NewStore(pool, &testdb.Notifier{}), uniqueSlug("late")).ID
			before := len(notify.Calls())

			holder := begin(t, pool)
			// NO KEY UPDATE lets the entry take the term while the write waits.
			exec(t, holder, `SELECT FROM terms WHERE id = $1 FOR NO KEY UPDATE`, held)
			done := make(chan error, 1)
			go func() { done <- write(ctx, store, id, held) }()
			waitForBlocked(t, pool, holder)

			publish := begin(t, pool)
			exec(t, publish, `INSERT INTO entry_terms (entry_id, term_id) VALUES ($1, $2)`, entry, id)
			if err := publish.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			publish = begin(t, pool)
			exec(t, publish, `SELECT FROM entries WHERE id = $1 FOR UPDATE`, entry)
			if err := holder.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			waitForBlocked(t, pool, publish)
			// What a publish at a new address does next.
			if _, err := publish.Exec(ctx, `LOCK TABLE redirects IN SHARE ROW EXCLUSIVE MODE`); err != nil {
				t.Errorf("the publish: %v", err)
			} else if err := publish.Commit(ctx); err != nil {
				t.Errorf("the publish: %v", err)
			}
			_ = publish.Rollback(ctx)
			if err := <-done; err != nil {
				t.Errorf("the %s: %v", name, err)
			}
			if got := len(notify.Calls()) - before; got != 1 {
				t.Errorf("the %s queued %d publishes, want 1", name, got)
			}
		})
	}
}

func TestDeletingATermWhileItsChildIsRenamed(t *testing.T) {
	for name, write := range map[string]func(context.Context, *terms.Store, uuid.UUID) error{
		"delete": func(ctx context.Context, s *terms.Store, id uuid.UUID) error {
			_, err := s.Delete(ctx, id, true)
			return err
		},
		"bulk delete": func(ctx context.Context, s *terms.Store, id uuid.UUID) error {
			return s.BulkDelete(ctx, []uuid.UUID{id}, true)
		},
	} {
		t.Run(name, func(t *testing.T) {
			pool := testdb.Open(t)
			store := terms.NewStore(pool, &testdb.Notifier{})
			parent := createTerm(t, store, validInput(uniqueSlug("parent"), "en")).ID
			in := validInput(uniqueSlug("child"), "en")
			in.ParentID = &parent
			child := createTerm(t, store, in).ID
			// A rename holds its term, then adds the redirect from the old address.
			testdb.LocksInOrder(t, pool, func() error { return write(t.Context(), store, parent) },
				`SELECT FROM terms WHERE id = $1 FOR UPDATE`, child,
				`INSERT INTO redirects (id, source_path, target, status) VALUES ($1, '/category/old/', '/category/new/', 301)`, uuid.New())
		})
	}
}

// A term can become a child while a write that removes its parent waits for its
// locks. A rename of the child then holds it and adds a redirect, and neither
// write may fail.
func TestAChildAddedWhileATermWriteWaits(t *testing.T) {
	for name, write := range map[string]func(context.Context, *terms.Store, uuid.UUID, uuid.UUID) error{
		"merge": func(ctx context.Context, s *terms.Store, id, into uuid.UUID) error {
			_, err := s.Merge(ctx, id, into, true)
			return err
		},
		"delete": func(ctx context.Context, s *terms.Store, id, _ uuid.UUID) error {
			_, err := s.Delete(ctx, id, true)
			return err
		},
		"bulk delete": func(ctx context.Context, s *terms.Store, id, into uuid.UUID) error {
			return s.BulkDelete(ctx, []uuid.UUID{id, into}, true)
		},
	} {
		t.Run(name, func(t *testing.T) {
			pool := testdb.Open(t)
			ctx := t.Context()
			notify := &testdb.Notifier{}
			store := terms.NewStore(pool, notify)
			held := createTerm(t, store, validInput(uniqueSlug("held"), "en")).ID
			id := createTerm(t, store, validInput(uniqueSlug("gone"), "en")).ID
			child := createTerm(t, store, validInput(uniqueSlug("child"), "en")).ID
			if name == "delete" {
				held = id
			}
			before := len(notify.Calls())

			holder := begin(t, pool)
			exec(t, holder, `SELECT FROM terms WHERE id = $1 FOR NO KEY UPDATE`, held)
			done := make(chan error, 1)
			go func() { done <- write(ctx, store, id, held) }()
			waitForBlocked(t, pool, holder)

			move := begin(t, pool)
			exec(t, move, `UPDATE terms SET parent_id = $1 WHERE id = $2`, id, child)
			if err := move.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			rename := begin(t, pool)
			exec(t, rename, `SELECT FROM terms WHERE id = $1 FOR UPDATE`, child)
			if err := holder.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			waitForBlocked(t, pool, rename)
			if _, err := rename.Exec(ctx, `INSERT INTO redirects (id, source_path, target, status)
				VALUES ($1, '/category/old/', '/category/new/', 301)`, uuid.New()); err != nil {
				t.Errorf("the rename: %v", err)
			} else if err := rename.Commit(ctx); err != nil {
				t.Errorf("the rename: %v", err)
			}
			_ = rename.Rollback(ctx)
			if err := <-done; err != nil {
				t.Errorf("the %s: %v", name, err)
			}
			if got := len(notify.Calls()) - before; got != 1 {
				t.Errorf("the %s queued %d publishes, want 1", name, got)
			}
		})
	}
}

func begin(t *testing.T, pool *pgxpool.Pool) pgx.Tx {
	t.Helper()
	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	return tx
}

func exec(t *testing.T, tx pgx.Tx, sql string, args ...any) {
	t.Helper()
	if _, err := tx.Exec(t.Context(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

// waitForBlocked waits until another session waits for a lock tx holds.
func waitForBlocked(t *testing.T, pool *pgxpool.Pool, tx pgx.Tx) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		var blocked bool
		if err := pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM pg_stat_activity
			WHERE $1::int = ANY(pg_blocking_pids(pid)))`, int32(tx.Conn().PgConn().PID())).Scan(&blocked); err != nil {
			t.Fatal(err)
		}
		if blocked {
			return
		}
	}
	t.Fatal("nothing waited for the transaction")
}
