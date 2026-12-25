package content

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"

	"gocms/api/internal/db"
)

// The store has no pool, so a query that still ran would panic.
func TestReadsWithinRunsNoQueryPastTheLimit(t *testing.T) {
	read := (&Store{}).readsWithin(t.Context(), 0)
	if err := read(func(pgx.Rows, error) error { return nil }, `SELECT 1`); !errors.Is(err, db.ErrTimeout) {
		t.Errorf("got %v, want %v", err, db.ErrTimeout)
	}
}
