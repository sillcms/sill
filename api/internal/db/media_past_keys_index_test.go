package db_test

import (
	"testing"

	"gocms/api/internal/testdb"
)

// Deleting a media row cascades to media_past_keys by media_id, so that
// column needs an index of its own, as every foreign key column does.
func TestMediaPastKeysMediaIDIsIndexed(t *testing.T) {
	pool := testdb.Open(t)
	var indexed bool
	if err := pool.QueryRow(t.Context(), `SELECT EXISTS (
		SELECT 1 FROM pg_index i
		JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = i.indkey[0]
		WHERE i.indrelid = 'media_past_keys'::regclass AND a.attname = 'media_id')`).Scan(&indexed); err != nil {
		t.Fatal(err)
	}
	if !indexed {
		t.Fatal("media_past_keys.media_id has no index leading on it")
	}
}
