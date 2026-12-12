package testdb

import (
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// BackdateTrash sets an entry's trashed_at to days ago. The trigger on
// entries never lets a write move trashed_at earlier, so this turns it off
// for the one update inside a transaction; no other session sees it off.
func BackdateTrash(t *testing.T, pool *pgxpool.Pool, id uuid.UUID, days int) {
	t.Helper()
	err := pgx.BeginFunc(t.Context(), pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(t.Context(), `ALTER TABLE entries DISABLE TRIGGER entries_trashed_at_sync`); err != nil {
			return err
		}
		if _, err := tx.Exec(t.Context(), `UPDATE entries SET trashed_at = now() - make_interval(days => $2) WHERE id = $1`, id, days); err != nil {
			return err
		}
		_, err := tx.Exec(t.Context(), `ALTER TABLE entries ENABLE TRIGGER entries_trashed_at_sync`)
		return err
	})
	if err != nil {
		t.Fatalf("backdate trash: %v", err)
	}
}
