package entryviews_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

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
	store := entryviews.NewStore(pool)
	v, err := store.Create(ctx, a, entryviews.Input{Name: "Mine", Config: []byte(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetDefault(ctx, a, &v.ID); err != nil {
		t.Fatal(err)
	}

	cfg := pool.Config().Copy()
	cfg.ConnConfig.Tracer = failDefaultLookup{}
	failing, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(failing.Close)
	if _, err := entryviews.NewStore(failing).List(ctx, a, 0, 0); !errors.Is(err, context.Canceled) {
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
