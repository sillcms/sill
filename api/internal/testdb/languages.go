package testdb

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// RemoveLanguages deletes the given languages with their entries and makes en
// the active default again. Reset leaves languages alone, because tests add
// them once and rely on them across a Reset, so a test that creates languages
// or moves the default registers this with t.Cleanup.
func RemoveLanguages(t *testing.T, pool *pgxpool.Pool, codes ...string) {
	t.Helper()
	// t.Context is already canceled when cleanups run.
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `DELETE FROM entries WHERE lang = ANY($1)`, codes); err != nil {
		t.Errorf("remove test entries: %v", err)
		return
	}
	if _, err := pool.Exec(ctx, `UPDATE languages SET is_default = false WHERE code <> 'en'`); err != nil {
		t.Errorf("reset default language: %v", err)
		return
	}
	if _, err := pool.Exec(ctx, `UPDATE languages SET name = 'English', url_prefix = '', is_default = true, active = true, direction = 'ltr'
		WHERE code = 'en'`); err != nil {
		t.Errorf("reset default language: %v", err)
		return
	}
	if _, err := pool.Exec(ctx, `DELETE FROM languages WHERE code = ANY($1) AND code <> 'en'`, codes); err != nil {
		t.Errorf("remove test languages: %v", err)
	}
}
