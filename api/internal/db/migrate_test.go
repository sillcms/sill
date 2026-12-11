package db_test

import (
	"context"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/db"
	"gocms/api/internal/testdb"
)

func TestMigration032RefreshesLoginHistoryMethodConstraint(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	if _, err := pool.Exec(ctx, `ALTER TABLE login_history DROP CONSTRAINT login_history_method_check`); err != nil {
		t.Fatalf("drop current method constraint: %v", err)
	}
	if _, err := pool.Exec(ctx, `ALTER TABLE login_history ADD CONSTRAINT login_history_method_check
		CHECK (method IN ('password', 'totp', 'recovery_code'))`); err != nil {
		t.Fatalf("restore old method constraint: %v", err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM goose_db_version WHERE version_id = 32`); err != nil {
		t.Fatalf("mark migration 32 unapplied: %v", err)
	}
	// Rerunning 32 leaves its older method list in the shared test database,
	// so later migrations that widen the list run again afterwards.
	t.Cleanup(func() { reapplyLaterMethodConstraints(t, pool) })

	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatalf("rerun migrations: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO login_history (id, email, success, method)
		VALUES ($1, 'migration@example.test', false, 'reauth_password')`, uuid.New()); err != nil {
		t.Fatalf("insert reauth_password history after constraint refresh: %v", err)
	}
}

func reapplyLaterMethodConstraints(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	files, err := os.ReadDir("migrations")
	if err != nil {
		t.Fatalf("read migrations: %v", err)
	}
	for _, f := range files {
		version, err := strconv.Atoi(strings.SplitN(f.Name(), "_", 2)[0])
		if err != nil || version <= 32 {
			continue
		}
		body, err := os.ReadFile("migrations/" + f.Name())
		if err != nil {
			t.Fatalf("read %s: %v", f.Name(), err)
		}
		if !strings.Contains(string(body), "login_history_method_check") {
			continue
		}
		if _, err := pool.Exec(context.Background(), `DELETE FROM goose_db_version WHERE version_id = $1`, version); err != nil {
			t.Fatalf("mark migration %d unapplied: %v", version, err)
		}
	}
	if err := db.Migrate(context.Background(), pool); err != nil {
		t.Fatalf("reapply migrations: %v", err)
	}
}
