package content_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"gocms/api/internal/content"
	"gocms/api/internal/db"
	"gocms/api/internal/testdb"
)

// A lock wait counts toward the limit, so holding the table stands in for lists
// that are slow on their own.
func TestPublicEntryQueriesStopAtTheLimit(t *testing.T) {
	pool := testdb.Open(t)
	fallback := content.Fallback{Lang: "en", Types: []string{"post"}}
	list := func(fb content.Fallback) func(context.Context, *content.Store) error {
		return func(ctx context.Context, s *content.Store) error {
			_, _, err := s.ListPublishedKeyset(ctx, "de", "post", 10, 0, nil, fb)
			return err
		}
	}
	counts := func(fb content.Fallback) func(context.Context, *content.Store) error {
		return func(ctx context.Context, s *content.Store) error {
			_, err := s.PublishedCounts(ctx, "post", fb)
			return err
		}
	}
	queries := map[string]func(context.Context, *content.Store) error{
		"ListPublishedKeyset":               list(content.Fallback{}),
		"ListPublishedKeyset with fallback": list(fallback),
		"PublishedCounts":                   counts(content.Fallback{}),
		"PublishedCounts with fallback":     counts(fallback),
		"HasPublishedCursor": func(ctx context.Context, s *content.Store) error {
			_, err := s.HasPublishedCursor(ctx, content.PublishedCursor{PublishedAt: time.Now().Truncate(time.Second), ID: uuid.New()})
			return err
		},
	}
	// One connection each. The call before the lock prepares the query on the
	// used one, so only the new one prepares it under the lock.
	type connections struct{ used, fresh *content.Store }
	stores := map[string]connections{}
	for name, query := range queries {
		open := func() *content.Store {
			return content.NewStore(testdb.OpenWithParam(t, pool, "pool_max_conns", "1"), &testdb.Notifier{})
		}
		stores[name] = connections{used: open(), fresh: open()}
		if err := query(t.Context(), stores[name].used); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(t.Context()) }()
	if _, err := tx.Exec(t.Context(), `LOCK TABLE entries IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for name, query := range queries {
		for conn, store := range map[string]*content.Store{"a used": stores[name].used, "a new": stores[name].fresh} {
			wg.Go(func() {
				if err := query(t.Context(), store); !errors.Is(err, db.ErrTimeout) {
					t.Errorf("%s on %s connection under a held lock: %v, want db.ErrTimeout", name, conn, err)
				}
			})
		}
	}
	wg.Wait()
}
