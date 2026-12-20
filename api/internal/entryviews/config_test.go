package entryviews_test

import (
	"testing"

	"gocms/api/internal/entryviews"
)

// encoding/json matches keys case-insensitively, so a config key must be
// checked against the declared names before decoding.
func TestParseConfigKeysAreCaseSensitive(t *testing.T) {
	for _, cfg := range []string{
		`{"STATUS":"published"}`,
		`{"Status":"published"}`,
		`{"Columns":[{"id":"author","shown":true}]}`,
		`{"columns":[{"ID":"author","Shown":true}]}`,
	} {
		if _, err := entryviews.ParseConfig([]byte(cfg)); err == nil {
			t.Errorf("ParseConfig(%s) accepted, want an error", cfg)
		}
	}
	if _, err := entryviews.ParseConfig([]byte(`{"status":"published","columns":[{"id":"author","shown":true}]}`)); err != nil {
		t.Errorf("exact keys refused: %v", err)
	}
}
