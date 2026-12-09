package content_test

import (
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/redirects"
	"gocms/api/internal/testdb"
)

// beginLanguageWrite opens a transaction holding the lock language writes
// take, as languages.Store does before it checks or moves anything.
func beginLanguageWrite(t *testing.T, pool *pgxpool.Pool) pgx.Tx {
	t.Helper()
	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(t.Context()) })
	if _, err := tx.Exec(t.Context(), `LOCK TABLE languages IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	return tx
}

// waitForLanguageLock fails the test unless a write started in the background
// is waiting on the languages lock before it finishes.
func waitForLanguageLock(t *testing.T, pool *pgxpool.Pool, done <-chan error) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; {
		select {
		case err := <-done:
			t.Fatalf("write finished while a language write was open: err = %v", err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("write never waited for the language write")
		}
		var waiting bool
		if err := pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'
			AND query LIKE 'LOCK TABLE languages%')`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestPageSlugWaitsForLanguagePrefixWrite(t *testing.T) {
	pool := testdb.Open(t)
	testdb.RemoveLanguages(t, pool, "sv")
	t.Cleanup(func() { testdb.RemoveLanguages(t, pool, "sv") })
	store := content.NewStore(pool, &testdb.Notifier{})
	ctx := t.Context()
	editor := &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}

	tx := beginLanguageWrite(t, pool)
	if _, err := tx.Exec(ctx, `INSERT INTO languages (code, url_prefix) VALUES ('sv', 'sv')`); err != nil {
		t.Fatal(err)
	}

	in := validInput("sv", "en")
	in.Type = "page"
	created := make(chan error, 1)
	go func() {
		_, err := store.Create(ctx, in, editor)
		created <- err
	}()
	waitForLanguageLock(t, pool, created)
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	var v content.ValidationError
	if err := <-created; !errors.As(err, &v) || v.Field != "slug" {
		t.Fatalf("create after the language committed: err = %v, want a slug validation error", err)
	}
}

func TestDraftPublishWaitsForLanguageMove(t *testing.T) {
	pool := testdb.Open(t)
	t.Cleanup(func() { testdb.RemoveLanguages(t, pool, "de") })
	store := content.NewStore(pool, &testdb.Notifier{})
	ctx := t.Context()
	if _, err := pool.Exec(ctx, `INSERT INTO languages (code, url_prefix) VALUES ('de', 'de')
		ON CONFLICT (code) DO UPDATE SET url_prefix = 'de', active = true`); err != nil {
		t.Fatal(err)
	}
	editor := &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}
	e, err := store.Create(ctx, validInput("old", "de"), editor)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetStatus(ctx, e.ID, "published"); err != nil {
		t.Fatal(err)
	}
	e, err = store.Update(ctx, e.ID, validInput("new", "de"), nil)
	if err != nil {
		t.Fatal(err)
	}

	// A language move from /de/ to /deu/ in progress: it has read the entry
	// at its old slug and not yet committed.
	tx := beginLanguageWrite(t, pool)
	before, err := redirects.ActiveLanguages(ctx, tx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE languages SET url_prefix = 'deu' WHERE code = 'de'`); err != nil {
		t.Fatal(err)
	}
	after, err := redirects.ActiveLanguages(ctx, tx)
	if err != nil {
		t.Fatal(err)
	}

	published := make(chan error, 1)
	go func() {
		_, err := store.PublishDraft(ctx, e.ID, e.Version, nil)
		published <- err
	}()
	waitForLanguageLock(t, pool, published)
	if err := redirects.RecordLanguageMoveTx(ctx, tx, before, after); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-published; err != nil {
		t.Fatal(err)
	}

	for _, source := range []string{"/de/blog/old/", "/deu/blog/old/"} {
		var target string
		if err := pool.QueryRow(ctx, `SELECT target FROM redirects WHERE source_path = $1`, source).Scan(&target); err != nil {
			t.Fatalf("redirect at %s: %v", source, err)
		}
		if target != "/deu/blog/new/" {
			t.Errorf("redirect at %s = %q, want /deu/blog/new/", source, target)
		}
	}
}
