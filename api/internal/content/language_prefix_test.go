package content_test

import (
	"errors"
	"testing"
	"time"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/testdb"
)

func TestPageSlugWaitsForLanguagePrefixWrite(t *testing.T) {
	pool := testdb.Open(t)
	testdb.RemoveLanguages(t, pool, "sv")
	t.Cleanup(func() { testdb.RemoveLanguages(t, pool, "sv") })
	store := content.NewStore(pool, &testdb.Notifier{})
	ctx := t.Context()
	editor := &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}

	// A language write in progress: it holds the languages lock and has
	// added a prefix it has not committed yet.
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `LOCK TABLE languages IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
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

	waiting := false
	for deadline := time.Now().Add(10 * time.Second); !waiting; {
		select {
		case err := <-created:
			t.Fatalf("page saved while a language write was open: err = %v", err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("page save never waited for the language write")
		}
		if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'
			AND query LIKE 'LOCK TABLE languages%')`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	var v content.ValidationError
	if err := <-created; !errors.As(err, &v) || v.Field != "slug" {
		t.Fatalf("create after the language committed: err = %v, want a slug validation error", err)
	}
}
