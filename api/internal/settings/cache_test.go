package settings

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/deploy"
	"gocms/api/internal/testdb"
)

func TestClearCachePublishesSiteTagRecordsActorAndRateLimits(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()

	var recorded [][]string
	notifier := deploy.NotifierFunc(func(ctx context.Context, tx pgx.Tx, tags []string) error {
		recorded = append(recorded, slices.Clone(tags))
		return deploy.RecordTagsTx(ctx, tx, tags)
	})
	store := NewStore(pool, notifier)

	initial, err := store.CacheStatus(ctx)
	if err != nil {
		t.Fatalf("initial CacheStatus: %v", err)
	}
	if initial.LastClearedAt != nil || initial.LastClearedBy != nil {
		t.Fatalf("initial CacheStatus = %+v, want nil fields", initial)
	}

	aliceID := uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO users (id, email, name, role) VALUES ($1, $2, $3, 'administrator')`,
		aliceID, "alice@example.test", "Alice Admin"); err != nil {
		t.Fatalf("insert alice: %v", err)
	}

	got, err := store.ClearCache(ctx, aliceID, "Cleared the page cache")
	if err != nil {
		t.Fatalf("ClearCache: %v", err)
	}
	if got.LastClearedAt == nil {
		t.Fatal("LastClearedAt = nil, want timestamp")
	}
	if got.LastClearedBy == nil || got.LastClearedBy.ID != aliceID || got.LastClearedBy.Name != "Alice Admin" || got.LastClearedBy.Email != "alice@example.test" {
		t.Fatalf("LastClearedBy = %+v, want Alice Admin", got.LastClearedBy)
	}
	if len(recorded) != 1 || !slices.Equal(recorded[0], []string{"site"}) {
		t.Fatalf("recorded publish tags = %v, want [[site]]", recorded)
	}

	// Durable pending tag and purge generation must be committed with the clear.
	var pendingTag string
	if err := pool.QueryRow(ctx, `SELECT tag FROM pending_publish_tags WHERE tag = 'site'`).Scan(&pendingTag); err != nil {
		t.Fatalf("pending_publish_tags missing site tag: %v", err)
	}

	// A second clear inside the cooldown window is refused without publishing again.
	bobID := uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO users (id, email, name, role) VALUES ($1, $2, $3, 'administrator')`,
		bobID, "bob@example.test", "Bob Admin"); err != nil {
		t.Fatalf("insert bob: %v", err)
	}
	_, err = store.ClearCache(ctx, bobID, "Cleared the page cache")
	rl, ok := errors.AsType[CacheClearRateLimitError](err)
	if !ok {
		t.Fatalf("second ClearCache err = %v, want CacheClearRateLimitError", err)
	}
	if rl.RetryAfter <= 0 || rl.RetryAfter > cacheClearCooldown {
		t.Fatalf("RetryAfter = %v, want in (0, %v]", rl.RetryAfter, cacheClearCooldown)
	}
	if len(recorded) != 1 {
		t.Fatalf("publish count after rate-limited clear = %d, want 1", len(recorded))
	}
	persisted, err := store.CacheStatus(ctx)
	if err != nil {
		t.Fatalf("CacheStatus after rate-limited clear: %v", err)
	}
	if persisted.LastClearedBy == nil || persisted.LastClearedBy.ID != aliceID {
		t.Fatalf("LastClearedBy after rate-limited clear = %+v, want Alice kept", persisted.LastClearedBy)
	}

	// Once the cooldown has passed, another administrator can clear and becomes the latest actor.
	if _, err := pool.Exec(ctx, `UPDATE cache_clear_state SET cleared_at = now() - interval '2 minutes' WHERE id = true`); err != nil {
		t.Fatalf("age cleared_at: %v", err)
	}
	afterCooldown, err := store.ClearCache(ctx, bobID, "Cleared the page cache")
	if err != nil {
		t.Fatalf("ClearCache after cooldown: %v", err)
	}
	if afterCooldown.LastClearedBy == nil || afterCooldown.LastClearedBy.ID != bobID || afterCooldown.LastClearedBy.Name != "Bob Admin" {
		t.Fatalf("LastClearedBy after cooldown = %+v, want Bob Admin", afterCooldown.LastClearedBy)
	}
	if len(recorded) != 2 {
		t.Fatalf("publish count after cooldown = %d, want 2", len(recorded))
	}

	// Deleting the user keeps the timestamp and drops the actor cleanly.
	if _, err := pool.Exec(ctx, `DELETE FROM users WHERE id = $1`, bobID); err != nil {
		t.Fatalf("delete bob: %v", err)
	}
	afterDelete, err := store.CacheStatus(ctx)
	if err != nil {
		t.Fatalf("CacheStatus after user delete: %v", err)
	}
	if afterDelete.LastClearedAt == nil || afterDelete.LastClearedBy != nil {
		t.Fatalf("CacheStatus after user delete = %+v, want timestamp kept and nil actor", afterDelete)
	}
}

func TestClearCacheRollsBackOnPublishFailure(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	actorID := testdb.User(t, pool, "administrator")

	boom := errors.New("queue unavailable")
	store := NewStore(pool, deploy.NotifierFunc(func(context.Context, pgx.Tx, []string) error {
		return boom
	}))

	_, err := store.ClearCache(ctx, actorID, "Cleared the page cache")
	if !errors.Is(err, boom) {
		t.Fatalf("ClearCache err = %v, want %v", err, boom)
	}
	status, err := store.CacheStatus(ctx)
	if err != nil {
		t.Fatalf("CacheStatus after failed clear: %v", err)
	}
	if status.LastClearedAt != nil || status.LastClearedBy != nil {
		t.Fatalf("CacheStatus after failed clear = %+v, want rolled back to nil", status)
	}
}

func TestClearCacheConcurrentRateLimit(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	actorID := testdb.User(t, pool, "administrator")

	var mu sync.Mutex
	var recorded [][]string
	notifier := deploy.NotifierFunc(func(ctx context.Context, tx pgx.Tx, tags []string) error {
		mu.Lock()
		recorded = append(recorded, slices.Clone(tags))
		mu.Unlock()
		return deploy.RecordTagsTx(ctx, tx, tags)
	})
	store := NewStore(pool, notifier)

	// Hold a FOR SHARE lock on the singleton row so both concurrent clears pass
	// INSERT ... ON CONFLICT DO NOTHING and line up on the row lock together:
	// with FOR UPDATE both block before reading cleared_at; without it both
	// read nil before blocking on UPDATE and both publish.
	blocker, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin blocker tx: %v", err)
	}
	defer func() { _ = blocker.Rollback(ctx) }()
	if _, err := blocker.Exec(ctx, `SELECT 1 FROM cache_clear_state WHERE id = true FOR SHARE`); err != nil {
		t.Fatalf("lock cache_clear_state FOR SHARE: %v", err)
	}

	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for range 2 {
		wg.Go(func() {
			_, err := store.ClearCache(ctx, actorID, "Cleared the page cache")
			errs <- err
		})
	}

	deadline := time.Now().Add(5 * time.Second)
	for len(errs) == 0 && time.Now().Before(deadline) {
		var waiting int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&waiting); err != nil {
			_ = blocker.Rollback(ctx)
			wg.Wait()
			t.Fatalf("poll pg_stat_activity: %v", err)
		}
		if waiting >= 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := blocker.Rollback(ctx); err != nil {
		wg.Wait()
		t.Fatalf("rollback blocker tx: %v", err)
	}
	wg.Wait()
	close(errs)

	var succeeded, rateLimited int
	for err := range errs {
		if err == nil {
			succeeded++
			continue
		}
		if _, ok := errors.AsType[CacheClearRateLimitError](err); ok {
			rateLimited++
			continue
		}
		t.Errorf("concurrent ClearCache err = %v, want nil or CacheClearRateLimitError", err)
	}
	if succeeded != 1 || rateLimited != 1 {
		t.Fatalf("succeeded = %d, rateLimited = %d, want 1 and 1", succeeded, rateLimited)
	}
	if len(recorded) != 1 || !slices.Equal(recorded[0], []string{"site"}) {
		t.Fatalf("recorded publish tags = %v, want [[site]]", recorded)
	}
}

func TestCacheClearRateLimitErrorMessage(t *testing.T) {
	cases := []struct {
		wait time.Duration
		want string
	}{
		{200 * time.Millisecond, "cache was cleared recently; try again in 1 second"},
		{time.Second, "cache was cleared recently; try again in 1 second"},
		{45*time.Second + 10*time.Millisecond, "cache was cleared recently; try again in 46 seconds"},
	}
	for _, tc := range cases {
		if got := (CacheClearRateLimitError{RetryAfter: tc.wait}).Error(); got != tc.want {
			t.Errorf("RetryAfter %v -> %q, want %q", tc.wait, got, tc.want)
		}
	}
}

func TestCDNTestConcurrentRateLimit(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	actorID := testdb.User(t, pool, "administrator")

	var mu sync.Mutex
	var calls int
	store := NewStore(pool, deploy.NotifierFunc(func(context.Context, pgx.Tx, []string) error { return nil }))
	store.CDNTest = func(context.Context) error {
		mu.Lock()
		calls++
		mu.Unlock()
		return nil
	}

	// Same setup as TestClearCacheConcurrentRateLimit: both tests line up on
	// the row lock, so only FOR UPDATE keeps the second from reading a nil
	// cdn_tested_at and calling the CDN too.
	if _, err := pool.Exec(ctx, `INSERT INTO cache_clear_state (id) VALUES (true) ON CONFLICT (id) DO NOTHING`); err != nil {
		t.Fatalf("seed cache_clear_state: %v", err)
	}
	blocker, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin blocker tx: %v", err)
	}
	defer func() { _ = blocker.Rollback(ctx) }()
	if _, err := blocker.Exec(ctx, `SELECT 1 FROM cache_clear_state WHERE id = true FOR SHARE`); err != nil {
		t.Fatalf("lock cache_clear_state FOR SHARE: %v", err)
	}

	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for range 2 {
		wg.Go(func() {
			_, err := store.TestCDN(ctx, actorID)
			errs <- err
		})
	}

	deadline := time.Now().Add(5 * time.Second)
	for len(errs) == 0 && time.Now().Before(deadline) {
		var waiting int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&waiting); err != nil {
			_ = blocker.Rollback(ctx)
			wg.Wait()
			t.Fatalf("poll pg_stat_activity: %v", err)
		}
		if waiting >= 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := blocker.Rollback(ctx); err != nil {
		wg.Wait()
		t.Fatalf("rollback blocker tx: %v", err)
	}
	wg.Wait()
	close(errs)

	var succeeded, rateLimited int
	for err := range errs {
		if err == nil {
			succeeded++
			continue
		}
		if _, ok := errors.AsType[CDNTestRateLimitError](err); ok {
			rateLimited++
			continue
		}
		t.Errorf("concurrent TestCDN err = %v, want nil or CDNTestRateLimitError", err)
	}
	if succeeded != 1 || rateLimited != 1 || calls != 1 {
		t.Fatalf("succeeded = %d, rateLimited = %d, CDN calls = %d, want 1, 1 and 1", succeeded, rateLimited, calls)
	}
}
