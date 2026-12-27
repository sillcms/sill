package db_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pressly/goose/v3/lock"

	"gocms/api/internal/db"
	"gocms/api/internal/testdb"
)

func withParam(t *testing.T, databaseURL, name, value string) string {
	t.Helper()
	u, err := url.Parse(databaseURL)
	if err != nil {
		t.Fatal("parse test database URL")
	}
	q := u.Query()
	q.Set(name, value)
	u.RawQuery = q.Encode()
	return u.String()
}

func open(t *testing.T, databaseURL string) *pgxpool.Pool {
	t.Helper()
	pool, err := db.Open(t.Context(), databaseURL)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// altersEntries is a migration that alters entries and can run again.
const altersEntries = 116

// readEntries marks altersEntries unapplied and holds a read of entries open,
// which that migration has to wait for, until end is called.
func readEntries(t *testing.T, pool *pgxpool.Pool) (end func()) {
	t.Helper()
	reader, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	// t.Context is already cancelled when cleanups run.
	end = func() { _ = reader.Rollback(context.Background()) }
	t.Cleanup(func() {
		end()
		if err := db.Migrate(context.Background(), pool); err != nil {
			t.Errorf("restore migrations: %v", err)
		}
	})
	if _, err := reader.Exec(t.Context(), `SELECT count(*) FROM entries`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `DELETE FROM goose_db_version WHERE version_id = $1`, altersEntries); err != nil {
		t.Fatal(err)
	}
	return end
}

func timesApplied(t *testing.T, pool *pgxpool.Pool) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM goose_db_version WHERE version_id = $1`, altersEntries).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestMigrateRunsOneReplicaAtATime starts three servers at once. The open read
// lines them up on the same migration.
func TestMigrateRunsOneReplicaAtATime(t *testing.T) {
	pool := testdb.Open(t)
	endRead := readEntries(t, pool)
	const replicas = 3
	done := make(chan error, replicas)
	for range replicas {
		go func() { done <- db.Migrate(t.Context(), pool) }()
	}
	time.Sleep(time.Second)
	endRead()
	for range replicas {
		if err := <-done; err != nil {
			t.Errorf("concurrent migrate: %v", err)
		}
	}
	if n := timesApplied(t, pool); n != 1 {
		t.Errorf("migration %d was applied %d times, want once", altersEntries, n)
	}
}

func TestMigrateDoesNotQueueBehindALongRead(t *testing.T) {
	// A shorter timeout than the default keeps the test quick.
	pool := open(t, withParam(t, testdb.Open(t).Config().ConnString(), "lock_timeout", "200"))
	endRead := readEntries(t, pool)
	done := make(chan error, 1)
	go func() { done <- db.Migrate(t.Context(), pool) }()
	select {
	case err := <-done:
		if db.SQLState(err) != "55P03" {
			t.Fatalf("migrate while entries is read = %v, want a lock timeout", err)
		}
	case <-time.After(15 * time.Second):
		endRead()
		t.Fatalf("migrate waited for the read, and every query on entries behind it: err = %v", <-done)
	}

	// A read that ends while the migration retries does not fail the start.
	go func() { done <- db.Migrate(t.Context(), pool) }()
	time.Sleep(500 * time.Millisecond)
	endRead()
	if err := <-done; err != nil {
		t.Fatalf("migrate after the read ended: %v", err)
	}
	if n := timesApplied(t, pool); n != 1 {
		t.Errorf("migration %d was applied %d times, want once", altersEntries, n)
	}
}

// TestMigrateKeepsItsLockThroughALongMigration has PostgreSQL end idle sessions
// while a migration waits longer than that for a table.
func TestMigrateKeepsItsLockThroughALongMigration(t *testing.T) {
	watcher := testdb.Open(t)
	pool := open(t, withParam(t, watcher.Config().ConnString(), "idle_session_timeout", "500"))
	endRead := readEntries(t, watcher)
	done := make(chan error, 1)
	go func() { done <- db.Migrate(t.Context(), pool) }()
	time.Sleep(1500 * time.Millisecond)

	var held bool
	if err := watcher.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM pg_locks l JOIN pg_locks w USING (pid)
		WHERE l.locktype = 'advisory' AND l.granted AND (l.classid::bigint << 32) | l.objid::bigint = $1
			AND w.relation = 'entries'::regclass AND NOT w.granted)`, lock.DefaultLockID).Scan(&held); err != nil {
		t.Fatal(err)
	}
	if !held {
		t.Error("the session that waits to alter entries does not hold the migration lock")
	}
	endRead()
	if err := <-done; err != nil {
		t.Errorf("migrate: %v", err)
	}
}

// TestMigrateWithinAConnectionLimit uses roles that may open no more
// connections than the pool.
func TestMigrateWithinAConnectionLimit(t *testing.T) {
	admin := testdb.Open(t)
	for _, limit := range []int{1, 2} {
		t.Run(strconv.Itoa(limit), func(t *testing.T) {
			// The limit does not count for the superuser the tests connect as, so
			// log in as another role and switch to it.
			role := fmt.Sprintf("sill_test_limit_%d_%s", limit, uuid.NewString())
			roleID := pgx.Identifier{role}.Sanitize()
			owner := pgx.Identifier{admin.Config().ConnConfig.User}.Sanitize()
			createRole := fmt.Sprintf(`CREATE ROLE %s LOGIN PASSWORD 'limited' CONNECTION LIMIT %d IN ROLE %s`, roleID, limit, owner)
			if _, err := admin.Exec(t.Context(), createRole); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if _, err := admin.Exec(context.Background(), `DROP ROLE `+roleID); err != nil {
					t.Errorf("drop role: %v", err)
				}
			})
			for _, sql := range []string{
				fmt.Sprintf(`ALTER ROLE %s SET role = %s`, roleID, owner),
				fmt.Sprintf(`DELETE FROM goose_db_version WHERE version_id = %d`, altersEntries),
			} {
				if _, err := admin.Exec(t.Context(), sql); err != nil {
					t.Fatal(err)
				}
			}
			t.Cleanup(func() {
				if err := db.Migrate(context.Background(), admin); err != nil {
					t.Errorf("restore migrations: %v", err)
				}
			})

			u, err := url.Parse(withParam(t, admin.Config().ConnString(), "pool_max_conns", strconv.Itoa(limit)))
			if err != nil {
				t.Fatal("parse test database URL")
			}
			u.User = url.UserPassword(role, "limited")
			pool := open(t, u.String())
			if err := db.Migrate(t.Context(), pool); err != nil {
				t.Fatalf("migrate with %d connections: %v", limit, err)
			}
			if n := timesApplied(t, pool); n != 1 {
				t.Errorf("migration %d was applied %d times, want once", altersEntries, n)
			}
			var timeout string
			if err := pool.QueryRow(t.Context(), `SELECT current_setting('lock_timeout')`).Scan(&timeout); err != nil {
				t.Fatal(err)
			}
			if timeout != "10s" {
				t.Errorf("lock_timeout after the migrations = %s, want the pool's 10s", timeout)
			}
		})
	}
}

type logLine struct{ Event, File string }

// logLines collects what is logged until the test ends.
func logLines(t *testing.T) (lines func() []logLine) {
	t.Helper()
	var out bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&out, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return func() []logLine {
		var all []logLine
		for dec := json.NewDecoder(&out); dec.More(); {
			var line logLine
			if err := dec.Decode(&line); err != nil {
				t.Fatal(err)
			}
			all = append(all, line)
		}
		return all
	}
}

// migrationLog collects the files of db.migration_applied events until the test ends.
func migrationLog(t *testing.T) (files func() []string) {
	t.Helper()
	lines := logLines(t)
	return func() []string {
		var applied []string
		for _, line := range lines() {
			if line.Event == "db.migration_applied" {
				applied = append(applied, line.File)
			}
		}
		return applied
	}
}

// migrationEvents collects the db.migration events until the test ends.
func migrationEvents(t *testing.T) (events func() []string) {
	t.Helper()
	lines := logLines(t)
	return func() []string {
		var names []string
		for _, line := range lines() {
			if strings.HasPrefix(line.Event, "db.migration") {
				names = append(names, line.Event)
			}
		}
		return names
	}
}

func TestMigrateLogsWhatRanBeforeALockTimeout(t *testing.T) {
	pool := open(t, withParam(t, testdb.Open(t).Config().ConnString(), "lock_timeout", "200"))
	endRead := readEntries(t, pool)
	if _, err := pool.Exec(t.Context(), `DELETE FROM goose_db_version WHERE version_id = $1`, altersEntries-1); err != nil {
		t.Fatal(err)
	}
	files := migrationLog(t)
	done := make(chan error, 1)
	go func() { done <- db.Migrate(t.Context(), pool) }()
	time.Sleep(500 * time.Millisecond)
	endRead()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	want := []string{"00115_editor_focus_mode.sql", "00116_impersonations.sql"}
	if got := files(); !slices.Equal(got, want) {
		t.Errorf("logged migrations = %v, want %v", got, want)
	}
}

func TestMigrateLogsEveryMigrationOfAnEmptyDatabase(t *testing.T) {
	admin := testdb.Open(t)
	name := "sill_test_empty_" + uuid.NewString()
	nameID := pgx.Identifier{name}.Sanitize()
	if _, err := admin.Exec(t.Context(), `CREATE DATABASE `+nameID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := admin.Exec(context.Background(), `DROP DATABASE `+nameID+` WITH (FORCE)`); err != nil {
			t.Errorf("drop database: %v", err)
		}
	})
	u, err := url.Parse(admin.Config().ConnString())
	if err != nil {
		t.Fatal("parse test database URL")
	}
	u.Path = "/" + name
	pool := open(t, u.String())
	files := migrationLog(t)
	if err := db.Migrate(t.Context(), pool); err != nil {
		t.Fatal(err)
	}
	var cms, river int
	if err := pool.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM goose_db_version WHERE version_id > 0),
		(SELECT count(*) FROM river_migration)`).Scan(&cms, &river); err != nil {
		t.Fatal(err)
	}
	var loggedCMS, loggedRiver int
	for _, file := range files() {
		if strings.HasPrefix(file, "river/") {
			loggedRiver++
		} else {
			loggedCMS++
		}
	}
	if loggedCMS != cms || loggedRiver != river || river == 0 {
		t.Errorf("logged %d CMS and %d River migrations, database has %d and %d", loggedCMS, loggedRiver, cms, river)
	}
}

// unindexedForeignKeys lists the foreign keys of schema that no index serves.
// An index serves a key when its first search-key columns are the key's, in
// any order, and it covers every row a lookup by the key can match.
func unindexedForeignKeys(t *testing.T, q interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, schema string) []string {
	t.Helper()
	rows, err := q.Query(t.Context(), `SELECT c.conrelid::regclass::text || ' ' || pg_get_constraintdef(c.oid)
		FROM pg_constraint c
		WHERE c.contype = 'f' AND c.connamespace = $1::regnamespace
			AND NOT EXISTS (SELECT 1 FROM pg_index i
				JOIN pg_class x ON x.oid = i.indexrelid
				JOIN pg_am am ON am.oid = x.relam
				WHERE i.indrelid = c.conrelid AND am.amname = 'btree' AND i.indisvalid
					AND i.indnkeyatts >= cardinality(c.conkey)
					-- indkey counts from 0.
					AND (i.indkey::int2[])[0:cardinality(c.conkey) - 1] @> c.conkey
					AND (i.indpred IS NULL OR pg_get_expr(i.indpred, i.indrelid) IN (
						SELECT format('(%I IS NOT NULL)', a.attname) FROM pg_attribute a
						WHERE a.attrelid = c.conrelid AND a.attnum = ANY (c.conkey))))
		ORDER BY 1`, schema)
	if err != nil {
		t.Fatal(err)
	}
	keys, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	return keys
}

func TestEveryForeignKeyHasAnIndex(t *testing.T) {
	for _, key := range unindexedForeignKeys(t, testdb.Open(t), "public") {
		t.Errorf("no index serves %s: add one in the migration that adds the key", key)
	}
}

func TestUnindexedForeignKeysSeesUnusableIndexes(t *testing.T) {
	tx, err := testdb.Open(t).Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	if _, err := tx.Exec(t.Context(), `CREATE SCHEMA fk_check;
		SET LOCAL search_path = fk_check;
		CREATE TABLE target (a int, b int, PRIMARY KEY (a, b), UNIQUE (a));
		CREATE TABLE first_column_only (a int, b int, FOREIGN KEY (a, b) REFERENCES target);
		CREATE INDEX ON first_column_only (a);
		CREATE TABLE included_payload (a int, b int, FOREIGN KEY (a, b) REFERENCES target);
		CREATE INDEX ON included_payload (a) INCLUDE (b);
		CREATE TABLE some_rows (a int REFERENCES target (a), b int);
		CREATE INDEX ON some_rows (a) WHERE b = 1;
		CREATE TABLE invalid (a int REFERENCES target (a));
		CREATE INDEX invalid_a ON invalid (a);
		UPDATE pg_index SET indisvalid = false WHERE indexrelid = 'invalid_a'::regclass;
		CREATE TABLE other_order (a int, b int, c int, FOREIGN KEY (a, b) REFERENCES target);
		CREATE INDEX ON other_order (b, a, c);
		CREATE TABLE not_null_rows (a int REFERENCES target (a));
		CREATE INDEX ON not_null_rows (a) WHERE a IS NOT NULL`); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"first_column_only FOREIGN KEY (a, b) REFERENCES target(a, b)",
		"included_payload FOREIGN KEY (a, b) REFERENCES target(a, b)",
		"invalid FOREIGN KEY (a) REFERENCES target(a)",
		"some_rows FOREIGN KEY (a) REFERENCES target(a)",
	}
	if got := unindexedForeignKeys(t, tx, "fk_check"); !slices.Equal(got, want) {
		t.Errorf("unindexed foreign keys = %q, want %q", got, want)
	}
}
