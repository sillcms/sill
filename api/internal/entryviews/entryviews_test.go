package entryviews_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/content"
	"gocms/api/internal/db"
	"gocms/api/internal/entryviews"
	"gocms/api/internal/testdb"
)

// failDefaultLookup cancels the query that loads one view by id, so only the
// default-view lookup in List fails.
type failDefaultLookup struct{}

func (failDefaultLookup) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if strings.Contains(data.SQL, "WHERE v.id = $1") {
		c, cancel := context.WithCancel(ctx)
		cancel()
		return c
	}
	return ctx
}

func (failDefaultLookup) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestListReportsDefaultLookupFailure(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	a := entryviews.Actor{ID: testdb.User(t, pool, "editor"), ManageOwn: true}
	store := entryviews.NewStore(pool, content.DeclaredModel())
	v, err := store.Create(ctx, a, entryviews.Input{Name: "Mine", Config: []byte(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetDefault(ctx, a, &v.ID); err != nil {
		t.Fatal(err)
	}

	cfg := pool.Config().Copy()
	cfg.ConnConfig.Tracer = failDefaultLookup{}
	failing, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(failing.Close)
	if _, err := entryviews.NewStore(failing, content.DeclaredModel()).List(ctx, a, 0, 0); !errors.Is(err, context.Canceled) {
		t.Fatalf("List with a failing default lookup = %v, want the error", err)
	}

	// A default the caller can no longer see is not an error.
	if _, err := pool.Exec(ctx, `UPDATE entry_views SET owner_id = $1 WHERE id = $2`, testdb.User(t, pool, "editor"), v.ID); err != nil {
		t.Fatal(err)
	}
	l, err := store.List(ctx, a, 0, 0)
	if err != nil || l.DefaultView != nil {
		t.Fatalf("List with a hidden default = %+v, %v; want no default and no error", l.DefaultView, err)
	}
}

func TestSetDefaultOnAViewDeletedMeanwhileIsNotFound(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	a := entryviews.Actor{ID: testdb.User(t, pool, "editor"), ManageOwn: true}
	store := entryviews.NewStore(pool, content.DeclaredModel())
	v, err := store.Create(ctx, a, entryviews.Input{Name: "Mine", Config: []byte(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	// The delete stays open, so SetDefault still sees the view and then waits
	// for the row the foreign key points at. The open delete, SetDefault and
	// the lock check each need their own connection.
	race := testdb.OpenWithParam(t, pool, "pool_max_conns", "3")
	tx, err := race.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if _, err := tx.Exec(ctx, `DELETE FROM entry_views WHERE id = $1`, v.ID); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := entryviews.NewStore(race, content.DeclaredModel()).SetDefault(ctx, a, &v.ID)
		done <- err
	}()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		var waiting bool
		if err := race.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'
				AND query LIKE 'INSERT INTO entry_view_defaults%')`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("SetDefault never waited for the delete")
		}
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, db.ErrNotFound) {
		t.Fatalf("SetDefault = %v, want not found", err)
	}
}

func TestDeleteOfAViewThatIsBeingDeletedIsNotFound(t *testing.T) {
	pool := testdb.Open(t)
	a := entryviews.Actor{ID: testdb.User(t, pool, "editor"), ManageOwn: true}
	store := entryviews.NewStore(pool, content.DeclaredModel())
	v, err := store.Create(t.Context(), a, entryviews.Input{Name: "Mine", Config: []byte(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	err = testdb.ChangeDuring(t, pool, func() error {
		_, err := store.Delete(t.Context(), a, v.ID)
		return err
	}, `DELETE FROM entry_views WHERE id = $1`, v.ID)
	if !errors.Is(err, db.ErrNotFound) {
		t.Fatalf("second delete = %v, want ErrNotFound", err)
	}
}
