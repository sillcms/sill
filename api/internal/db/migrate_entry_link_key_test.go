package db_test

import (
	"context"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/db"
	"gocms/api/internal/testdb"
)

// TestMigration152RekeysLinks stores a link under the functions of migration
// 149, then runs migration 152 over it twice.
func TestMigration152RekeysLinks(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	t.Cleanup(func() {
		// Without this, Migrate leaves the functions of 149 in place, or those of
		// 152 that 154 replaces.
		if _, err := pool.Exec(context.Background(), `DELETE FROM goose_db_version WHERE version_id IN (152, 154)`); err != nil {
			t.Errorf("forget migrations 152 and 154: %v", err)
		}
		if err := db.Migrate(context.Background(), pool); err != nil {
			t.Errorf("restore migrations: %v", err)
		}
	})
	if _, err := pool.Exec(ctx, migrationSQL(t, "00149_entry_link_text.sql")); err != nil {
		t.Fatal(err)
	}
	id := uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO entries (id, type, slug, lang, translation_group, status, title, body)
		VALUES ($1, 'page', 'rekey', 'en', $1, 'published', 'Page', '[{"_type":"button","text":"Go","href":"/blog/%2F/../target/"}]')`, id); err != nil {
		t.Fatal(err)
	}
	read := func() (key string) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT key FROM entry_links WHERE entry_id = $1`, id).Scan(&key); err != nil {
			t.Fatal(err)
		}
		return key
	}
	if got := read(); got != "/blog/../target/" {
		t.Fatalf("key before the migration = %q", got)
	}
	for _, run := range []string{"first run", "rerun"} {
		if _, err := pool.Exec(ctx, `DELETE FROM goose_db_version WHERE version_id = 152`); err != nil {
			t.Fatal(err)
		}
		if err := db.Migrate(ctx, pool); err != nil {
			t.Fatalf("%s: %v", run, err)
		}
		if got := read(); got != "/blog/%2F/../target/" {
			t.Errorf("key after the %s = %q, want the slashes as they were", run, got)
		}
		var indexes string
		if err := pool.QueryRow(ctx, `SELECT string_agg(indexdef, ';') FROM pg_indexes WHERE tablename = 'entry_links' AND indexname LIKE 'entry_links_key%'`).Scan(&indexes); err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(indexes, "USING btree (md5(key))") || strings.Contains(indexes, ";") {
			t.Errorf("indexes after the %s = %s, want one index on md5(key)", run, indexes)
		}
	}
}

// migrationSQL returns a migration as statements to run without goose.
func migrationSQL(t *testing.T, file string) string {
	t.Helper()
	sql, err := os.ReadFile("migrations/" + file)
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(sql), "-- +goose", "--")
}

// beforeMigration154 puts the functions of migration 152 in place for one test.
func beforeMigration154(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool := testdb.Open(t)
	t.Cleanup(func() {
		forget154(t, pool)
		if err := db.Migrate(context.Background(), pool); err != nil {
			t.Errorf("restore migrations: %v", err)
		}
	})
	if _, err := pool.Exec(t.Context(), migrationSQL(t, "00152_entry_link_keys.sql")); err != nil {
		t.Fatal(err)
	}
	return pool
}

func forget154(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `DELETE FROM goose_db_version WHERE version_id = 154`); err != nil {
		t.Errorf("forget migration 154: %v", err)
	}
}

const insertLinkingPage = `INSERT INTO entries (id, type, slug, lang, translation_group, status, title, body)
	SELECT $1::uuid, 'page', 'rekey-' || $1::uuid, 'en', $1::uuid, 'published', 'Page', jsonb_agg(jsonb_build_object('_type', 'button', 'text', 'Go', 'href', href)) FROM unnest($2::text[]) href`

// Migration 154 writes the links whose key changes and no others.
func TestMigration154RekeysOnlyOddLinks(t *testing.T) {
	pool := beforeMigration154(t)
	// The keys before and after, by address.
	keys := map[string][2]string{
		"/blog/target/..%0a/../":              {"/blog/target/../../", "/blog/target/..%0a/../"},
		"/typo%09/":                           {"/typo/", "/typo%09/"},
		"/%2561/%2F../target/":                {"/%2561/../target/", "/%2561/%2F../target/"},
		"https://site.test/a/..%0D%5c../b/?x": {"//site.test/a/../../b/", "//site.test/a/..%0D%5c../b/"},
		"/blog/%2Ftarget/":                    {"/blog/target/", "/blog/target/"},
		"/blog/%2F/../target/":                {"/blog/%2F/../target/", "/blog/%2F/../target/"},
		"/blog/target/?next=%2F%0a":           {"/blog/target/", "/blog/target/"},
		"/blog//target/":                      {"/blog/target/", "/blog/target/"},
		"mailto:me@site.test?body=a%0ab":      {"", ""},
	}
	if _, err := pool.Exec(t.Context(), insertLinkingPage, uuid.New(), slices.Collect(maps.Keys(keys))); err != nil {
		t.Fatal(err)
	}
	// read returns the transaction that wrote each link, and checks its key.
	read := func(when string, key int) map[string]string {
		t.Helper()
		written := map[string]string{}
		rows, err := pool.Query(t.Context(), `SELECT href, COALESCE(key, ''), xmin::text FROM entry_links`)
		if err != nil {
			t.Fatal(err)
		}
		var href, got, xmin string
		if _, err := pgx.ForEachRow(rows, []any{&href, &got, &xmin}, func() error {
			written[href] = xmin
			if want := keys[href][key]; got != want {
				t.Errorf("%s: key of %s = %q, want %q", when, href, got, want)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if len(written) != len(keys) {
			t.Fatalf("%s: %d links, want %d", when, len(written), len(keys))
		}
		return written
	}
	before := read("before", 0)
	for _, run := range []string{"first run", "rerun"} {
		forget154(t, pool)
		if err := db.Migrate(t.Context(), pool); err != nil {
			t.Fatalf("%s: %v", run, err)
		}
		after := read(run, 1)
		for href, key := range keys {
			if want := run == "first run" && key[0] != key[1]; want != (after[href] != before[href]) {
				t.Errorf("%s wrote %s: %v, want %v", run, href, !want, want)
			}
		}
		before = after
	}
}

// A save on a connection that has the old function in a prepared plan waits for
// migration 154, and then writes the new key.
func TestASaveDuringMigration154(t *testing.T) {
	pool := beforeMigration154(t)
	conn, err := pool.Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	for range 6 {
		if _, err := conn.Exec(t.Context(), insertLinkingPage, uuid.New(), []string{"/before/"}); err != nil {
			t.Fatal(err)
		}
	}
	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(t.Context())) }()
	if _, err := tx.Exec(t.Context(), migrationSQL(t, "00154_entry_link_odd_addresses.sql")); err != nil {
		t.Fatal(err)
	}
	id, saved := uuid.New(), make(chan error, 1)
	go func() {
		_, err := conn.Exec(t.Context(), insertLinkingPage, id, []string{"/typo%09/"})
		saved <- err
	}()
	select {
	case err := <-saved:
		t.Fatalf("the save did not wait for the migration: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := <-saved; err != nil {
		t.Fatal(err)
	}
	var key string
	if err := pool.QueryRow(t.Context(), `SELECT key FROM entry_links WHERE entry_id = $1`, id).Scan(&key); err != nil {
		t.Fatal(err)
	}
	if key != "/typo%09/" {
		t.Errorf("key of a link saved during the migration = %q, want the one of the new function", key)
	}
}
