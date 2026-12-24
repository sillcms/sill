package terms

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/db"
	"gocms/api/internal/testdb"
)

// A lock wait counts toward statement_timeout, so holding the table stands in
// for lists that are slow on their own.
func TestPublicTermQueriesStopAtTheLimit(t *testing.T) {
	pool := testdb.Open(t)
	term := Term{ID: uuid.New(), Taxonomy: "tag", Lang: "en", TranslationGroup: uuid.New()}
	queries := map[string]func(context.Context, *Store) error{
		"ListEntriesKeyset": func(ctx context.Context, s *Store) error {
			_, _, err := s.ListEntriesKeyset(ctx, term.ID, 10, 0, nil)
			return err
		},
		"ListPublicKeyset": func(ctx context.Context, s *Store) error {
			_, _, err := s.ListPublicKeyset(ctx, "tag", "en", 10, nil)
			return err
		},
		"PublishedCount": func(ctx context.Context, s *Store) error {
			_, err := s.PublishedCount(ctx, term)
			return err
		},
		"Translations": func(ctx context.Context, s *Store) error {
			_, err := s.Translations(ctx, term)
			return err
		},
	}
	stores := map[string]*Store{}
	for name, query := range queries {
		// One connection each: the call before the lock prepares the query that
		// the call under the lock runs.
		stores[name] = NewStore(testdb.OpenWithParam(t, pool, "pool_max_conns", "1"), &testdb.Notifier{})
		if err := query(t.Context(), stores[name]); err != nil {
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
		wg.Go(func() {
			if err := query(t.Context(), stores[name]); !errors.Is(err, db.ErrTimeout) {
				t.Errorf("%s under a held lock: %v, want db.ErrTimeout", name, err)
			}
		})
	}
	wg.Wait()
}
