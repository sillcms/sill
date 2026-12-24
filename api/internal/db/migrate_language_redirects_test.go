package db_test

import (
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/testdb"
)

// TestMigration142RemovesRedirectsOutsideASwitchedOffLanguage runs the
// migration's statement twice and checks it removes only redirects that neither
// start nor end under the prefix of their entry's switched-off language.
func TestMigration142RemovesRedirectsOutsideASwitchedOffLanguage(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	t.Cleanup(func() { testdb.RemoveLanguages(t, pool, "de", "fr") })
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO languages (code, url_prefix, active) VALUES ('de', 'de', false), ('fr', 'fr', true)
		ON CONFLICT (code) DO UPDATE SET url_prefix = EXCLUDED.url_prefix, active = EXCLUDED.active`)
	entries := map[string]*uuid.UUID{"": nil}
	for _, lang := range []string{"en", "de", "fr"} {
		id := uuid.New()
		entries[lang] = &id
		exec(`INSERT INTO entries (id, type, slug, lang, translation_group, title) VALUES ($1, 'page', 'team', $2, $1, 'Team')`, id, lang)
	}
	want := []string{}
	for _, r := range []struct {
		entry, source, target string
		removed               bool
	}{
		{"de", "/", "/home-moved/", true},
		{"de", "/about/", "/team/", true},
		{"de", "/demo/", "/design/", true}, // begins with the letters of the prefix
		{"de", "/de/about/", "/de/team/", false},
		{"de", "/ueber/", "/de/team/", false}, // the entry was English, or German the default
		{"fr", "/equipe/", "/team-fr/", false},
		{"en", "/our-team/", "/team/", false},
		{"", "/managed/", "/team/", false},
	} {
		exec(`INSERT INTO redirects (id, source_path, target, status, entry_id) VALUES ($1, $2, $3, 301, $4)`,
			uuid.New(), r.source, r.target, entries[r.entry])
		if !r.removed {
			want = append(want, r.source)
		}
	}
	slices.Sort(want)

	up := migrationUp(t, "00142_redirects_of_switched_off_languages.sql")
	for run := 1; run <= 2; run++ {
		exec(up)
		rows, err := pool.Query(ctx, `SELECT source_path FROM redirects`)
		if err != nil {
			t.Fatal(err)
		}
		got, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("run %d left redirects at %v, want %v", run, got, want)
		}
	}
}
