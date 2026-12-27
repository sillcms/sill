package content

import (
	"fmt"
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/testdb"
)

// PostgreSQL refuses a transaction that holds too many locks. A lock with a
// one-number key (objsubid 1) could be one of the server's own, so none counts.
func TestImportLocksAtMostAFixedNumberOfAddresses(t *testing.T) {
	pool := testdb.Open(t)
	for _, tc := range []struct{ entries, locks int }{
		{maxImportAddressLocks, 2 * maxImportAddressLocks},
		{maxImportAddressLocks + 1, 0},
	} {
		tx, err := pool.Begin(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		items := make([]ImportEntry, tc.entries)
		groups := make([]uuid.UUID, tc.entries)
		for i := range items {
			items[i].Input = Input{Type: "post", Lang: "en", Slug: fmt.Sprintf("entry-%d", i)}
			groups[i] = uuid.New()
		}
		if err := lockImportAddressesTx(t.Context(), tx, items, groups); err != nil {
			t.Fatal(err)
		}
		var locks int
		if err := tx.QueryRow(t.Context(), `SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND objsubid = 2 AND pid = pg_backend_pid()`).Scan(&locks); err != nil {
			t.Fatal(err)
		}
		if err := tx.Rollback(t.Context()); err != nil {
			t.Fatal(err)
		}
		if locks != tc.locks {
			t.Errorf("an import of %d entries holds %d address locks, want %d", tc.entries, locks, tc.locks)
		}
	}
}
