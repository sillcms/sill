// Package testdb gives integration tests a migrated, clean PostgreSQL database.
package testdb

import (
	"context"
	"net/url"
	"os"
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
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		if missingURLFails(os.Getenv("CI")) {
			t.Fatal("TEST_DATABASE_URL is not set but CI is set: database tests must not skip in CI; set TEST_DATABASE_URL")
		}
		t.Skip("TEST_DATABASE_URL is not set")
	}

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	pool, err := db.Open(ctx, url)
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
	u, err := url.Parse(pool.Config().ConnString())
	if err != nil {
		t.Fatal("parse test database URL")
	}
	q := u.Query()
	q.Set(name, value)
	u.RawQuery = q.Encode()
	changed, err := db.Open(t.Context(), u.String())
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	t.Cleanup(changed.Close)
	return changed
}

// missingURLFails reports whether a missing TEST_DATABASE_URL is an error for
// the given value of the CI environment variable.
func missingURLFails(ci string) bool {
	return ci != ""
}

// Reset removes rows written by a test and returns singleton rows to their
// initial values. river_job is included so queued deploys cannot leak from one
// test into another.
func Reset(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if _, err := pool.Exec(ctx, `TRUNCATE release_entries, releases, entry_revisions, entries, preview_links, terms, entry_terms, deploys, deploy_hook_settings, river_job, users, redirects, redirect_hit_days, signed_bots, signed_bot_flushes, not_found_log, not_found_events, pending_publish_tags, pending_publish_changes, purge_generations, published_content_model, media, media_folders, menus, menu_items, site_settings, webhook_endpoints, webhook_deliveries, idempotency_keys, session_policy, password_policy, two_factor_policy, user_preferences, email_changes, integrations, analytics_daily, analytics_top_pages, analytics_sync, backups, restore_drills, oidc_policy, oidc_sign_in_states, cache_clear_state, cache_hit_hours, trash_restore_marker, deleted_entries, entry_link_index, media_field_keys, wordpress_import_runs, wordpress_import_checkpoints, wordpress_import_map RESTART IDENTITY CASCADE`); err != nil {
		t.Fatalf("truncate test tables: %v", err)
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
