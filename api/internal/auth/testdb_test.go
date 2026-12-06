package auth_test

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/db"
)

// testPool migrates a fresh schema inside TEST_DATABASE_URL. The schema keeps
// these tests isolated from other uses of the shared test database.
func testPool(t *testing.T) (context.Context, *pgxpool.Pool) {
	t.Helper()
	databaseURL := os.Getenv("TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)

	schema := "auth_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	base, err := db.Open(ctx, databaseURL)
	if err != nil {
		cancel()
		t.Fatalf("open test database: %v", err)
	}
	if _, err := base.Exec(ctx, `CREATE SCHEMA `+pgx.Identifier{schema}.Sanitize()); err != nil {
		base.Close()
		cancel()
		t.Fatalf("create test schema: %v", err)
	}
	base.Close()

	separator := "?"
	if strings.Contains(databaseURL, "?") {
		separator = "&"
	}
	pool, err := db.Open(ctx, databaseURL+separator+"search_path="+schema)
	if err != nil {
		cancel()
		t.Fatalf("open test schema: %v", err)
	}
	if err := db.Migrate(ctx, pool); err != nil {
		pool.Close()
		cancel()
		t.Fatalf("migrate test database: %v", err)
	}
	if _, err := pool.Exec(ctx, `TRUNCATE entries, api_tokens, users CASCADE`); err != nil {
		pool.Close()
		cancel()
		t.Fatalf("reset test database: %v", err)
	}
	t.Cleanup(func() {
		pool.Close()
		base, err := db.Open(context.Background(), databaseURL)
		if err == nil {
			_, _ = base.Exec(context.Background(), `DROP SCHEMA IF EXISTS `+pgx.Identifier{schema}.Sanitize()+` CASCADE`)
			base.Close()
		}
		cancel()
	})
	return ctx, pool
}
