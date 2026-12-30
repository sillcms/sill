// Package testdb gives integration tests a migrated, clean PostgreSQL database.
package testdb

import (
	"context"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/db"
)

// Open opens TEST_DATABASE_URL, applies the CMS and River migrations, clears
// mutable tables, and closes the pool when the test finishes. When
// TEST_DATABASE_URL is unset the test skips, except when CI is set, where it
// fails so a missing database cannot silently skip every permission test.
func Open(t *testing.T) *pgxpool.Pool {
	t.Helper()
	databaseURL := os.Getenv("TEST_DATABASE_URL")
	if databaseURL == "" {
		if missingURLFails(os.Getenv("CI")) {
			t.Fatal("TEST_DATABASE_URL is not set but CI is set: database tests must not skip in CI; set TEST_DATABASE_URL")
		}
		t.Skip("TEST_DATABASE_URL is not set")
	}

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	// No test survives a crash of PostgreSQL, so none has to wait for the disk.
	pool, err := db.Open(ctx, withParam(t, databaseURL, "synchronous_commit", "off"))
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	t.Cleanup(pool.Close)
	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatalf("migrate test database: %v", err)
	}
	Reset(t, pool)
	return pool
}

// OpenWithParam opens another pool to pool's database with one connection
// parameter changed. The new pool shares the migrated data pool already has;
// it does not migrate or reset the database again.
func OpenWithParam(t *testing.T, pool *pgxpool.Pool, name, value string) *pgxpool.Pool {
	t.Helper()
	changed, err := db.Open(t.Context(), withParam(t, pool.Config().ConnString(), name, value))
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	t.Cleanup(changed.Close)
	return changed
}

func withParam(t *testing.T, databaseURL, name, value string) string {
	t.Helper()
	// The two prefixes by which pgx knows a URL from keywords.
	if !strings.HasPrefix(databaseURL, "postgres://") && !strings.HasPrefix(databaseURL, "postgresql://") {
		return databaseURL + " " + name + "=" + value
	}
	u, err := url.Parse(databaseURL)
	if err != nil {
		t.Fatal("parse test database URL")
	}
	q := u.Query()
	q.Set(name, value)
	u.RawQuery = q.Encode()
	return u.String()
}

// missingURLFails reports whether a missing TEST_DATABASE_URL is an error for
// the given value of the CI environment variable.
func missingURLFails(ci string) bool {
	return ci != ""
}

// emptyTables leaves the listed tables, and every table that refers to them, as
// TRUNCATE ... RESTART IDENTITY CASCADE does. It deletes the few rows of a test
// instead, because a TRUNCATE writes new files for each table and index, empty
// ones too, and that took half the time of a test. As a replica the session
// runs no triggers or foreign key checks, so the order of the tables is free.
// A user who may not set that, as only a superuser or a role granted the
// parameter may, gets the TRUNCATE.
const emptyTables = `DO $$
DECLARE
	tables regclass[];
	t regclass;
	used boolean;
BEGIN
	WITH RECURSIVE reached(id) AS (
		SELECT unnest(ARRAY[
			'release_entries', 'releases', 'entry_revisions', 'entries', 'preview_links', 'terms',
			'entry_terms', 'deploys', 'deploy_hook_settings', 'river_job', 'users', 'redirects',
			'redirect_hit_days', 'signed_bots', 'signed_bot_flushes', 'not_found_log',
			'not_found_events', 'pending_publish_tags', 'pending_publish_changes', 'purge_generations',
			'published_content_model', 'media', 'media_folders', 'menus', 'menu_items',
			'site_settings', 'webhook_endpoints', 'webhook_deliveries', 'idempotency_keys',
			'session_policy', 'password_policy', 'two_factor_policy', 'user_preferences',
			'email_changes', 'email_settings', 'email_texts', 'sent_mails', 'marked_addresses', 'integrations', 'analytics_daily', 'analytics_top_pages',
			'analytics_sync', 'backups', 'restore_drills', 'oidc_policy', 'oidc_sign_in_states',
			'cache_clear_state', 'cache_hit_hours', 'trash_restore_marker', 'deleted_entries',
			'entry_link_index', 'media_field_keys', 'wordpress_import_runs',
			'wordpress_import_checkpoints', 'wordpress_import_map', 'host_connections'
		]::regclass[])::oid
		UNION
		SELECT c.conrelid FROM pg_constraint c JOIN reached r ON c.confrelid = r.id WHERE c.contype = 'f'
	)
	SELECT array_agg(id::regclass) INTO tables FROM reached;
	BEGIN
		SET LOCAL session_replication_role = replica;
	EXCEPTION WHEN insufficient_privilege THEN
		EXECUTE format('TRUNCATE %s RESTART IDENTITY CASCADE', array_to_string(tables, ', '));
		RETURN;
	END;
	FOREACH t IN ARRAY tables LOOP
		EXECUTE format('SELECT EXISTS (SELECT 1 FROM %s)', t) INTO used;
		IF used THEN
			EXECUTE format('DELETE FROM %s', t);
		END IF;
	END LOOP;
	PERFORM setval(s.seqrelid, s.seqstart, false)
		FROM pg_sequence s JOIN pg_depend d ON d.objid = s.seqrelid
		WHERE d.classid = 'pg_class'::regclass AND d.deptype IN ('a', 'i')
		AND d.refobjid = ANY (tables);
END $$`

// Reset removes rows written by a test and returns singleton rows to their
// initial values. river_job is included so queued deploys cannot leak from one
// test into another.
func Reset(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if _, err := pool.Exec(ctx, emptyTables); err != nil {
		t.Fatalf("empty test tables: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO session_policy (id) VALUES (true)`); err != nil {
		t.Fatalf("reset session_policy: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO password_policy (id) VALUES (true)`); err != nil {
		t.Fatalf("reset password_policy: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO two_factor_policy (id) VALUES (true)`); err != nil {
		t.Fatalf("reset two_factor_policy: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE purge_generation_state SET generation = 1 WHERE id = true`); err != nil {
		t.Fatalf("reset purge_generation_state: %v", err)
	}
	// The migration made the built-in roles, and no code can change them.
	if _, err := pool.Exec(ctx, `DELETE FROM roles WHERE key NOT IN ('administrator', 'editor', 'author', 'contributor')`); err != nil {
		t.Fatalf("reset roles: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO oidc_policy (id) VALUES (true)`); err != nil {
		t.Fatalf("reset oidc_policy: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO cache_clear_state (id) VALUES (true)`); err != nil {
		t.Fatalf("reset cache_clear_state: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE site_state SET content_changed_at = now() WHERE id = 1`); err != nil {
		t.Fatalf("reset site_state: %v", err)
	}
}

// User inserts a user with the given role and returns its id.
func User(t *testing.T, pool *pgxpool.Pool, role string) uuid.UUID {
	t.Helper()
	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO users (id, email, name, role) VALUES ($1, $2, 'Test', $3)`,
		id, id.String()+"@example.test", role); err != nil {
		t.Fatalf("create test user: %v", err)
	}
	return id
}
