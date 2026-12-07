package content

import (
	"context"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/db"
)

var (
	migrateOnce sync.Once
	migrateErr  error
)

type countingNotifier struct{ calls int }

func (n *countingNotifier) PublicContentChangedTx(ctx context.Context, tx pgx.Tx) error {
	if _, err := tx.Exec(ctx, `UPDATE site_state SET content_changed_at = now() WHERE id = 1`); err != nil {
		return err
	}
	n.calls++
	return nil
}

func testPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	pool, err := db.Open(ctx, url)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	migrateOnce.Do(func() { migrateErr = db.Migrate(ctx, pool) })
	if migrateErr != nil {
		pool.Close()
		t.Fatalf("migrate test database: %v", migrateErr)
	}
	t.Cleanup(pool.Close)
	return pool
}

func token() string { return strings.ReplaceAll(uuid.NewString(), "-", "")[:16] }

func TestPublishedSlugUpdateCreatesRedirect(t *testing.T) {
	pool := testPool(t)
	notify := &countingNotifier{}
	contentStore := NewStore(pool, notify)
	oldSlug := "old-" + token()
	newSlug := "new-" + token()

	entry, err := createAs(t, contentStore, pool, Input{
		Type: "post", Slug: oldSlug, Lang: "en", Title: "Redirect test",
	})
	if err != nil {
		t.Fatalf("create entry: %v", err)
	}
	entry, err = contentStore.SetStatus(context.Background(), entry.ID, "published")
	if err != nil {
		t.Fatalf("publish entry: %v", err)
	}
	updated, err := contentStore.Update(context.Background(), entry.ID, Input{
		Type: "post", Slug: newSlug, Lang: "en", Title: "Redirect test",
	})
	if err != nil {
		t.Fatalf("update entry: %v", err)
	}
	if updated.Slug != newSlug {
		t.Fatalf("updated slug = %q, want %q", updated.Slug, newSlug)
	}

	var target string
	var status int
	err = pool.QueryRow(context.Background(), `SELECT target, status FROM redirects WHERE source_path = $1`,
		"/blog/"+oldSlug+"/").Scan(&target, &status)
	if err != nil {
		t.Fatalf("automatic redirect missing: %v", err)
	}
	if target != "/blog/"+newSlug+"/" || status != 301 {
		t.Fatalf("automatic redirect = target %q status %d, want /blog/%s/ 301", target, status, newSlug)
	}
	if notify.calls != 2 {
		t.Fatalf("notifier calls = %d, want publish and update notifications", notify.calls)
	}
}

func TestDraftSlugUpdateCreatesNoRedirect(t *testing.T) {
	pool := testPool(t)
	notify := &countingNotifier{}
	contentStore := NewStore(pool, notify)
	oldSlug := "draft-old-" + token()
	newSlug := "draft-new-" + token()

	entry, err := createAs(t, contentStore, pool, Input{
		Type: "page", Slug: oldSlug, Lang: "en", Title: "Draft redirect test",
	})
	if err != nil {
		t.Fatalf("create entry: %v", err)
	}
	if _, err := contentStore.Update(context.Background(), entry.ID, Input{
		Type: "page", Slug: newSlug, Lang: "en", Title: "Draft redirect test",
	}); err != nil {
		t.Fatalf("update entry: %v", err)
	}
	var count int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM redirects WHERE source_path = $1`,
		"/"+oldSlug+"/").Scan(&count); err != nil {
		t.Fatalf("count redirects: %v", err)
	}
	if count != 0 {
		t.Fatalf("draft move created %d redirects, want 0", count)
	}
}

func createAs(t *testing.T, store *Store, pool *pgxpool.Pool, in Input) (Entry, error) {
	t.Helper()
	id := uuid.New()
	if _, err := pool.Exec(context.Background(), `INSERT INTO users (id, email, name, role) VALUES ($1, $2, 'Test', 'editor')`,
		id, id.String()+"@example.test"); err != nil {
		t.Fatalf("create test user: %v", err)
	}
	return store.Create(context.Background(), in, id)
}
