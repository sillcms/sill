package settings

import (
	"context"
	"errors"
	"slices"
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

	got, err := store.ClearCache(ctx, aliceID)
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
	_, err = store.ClearCache(ctx, bobID)
	rl, ok := errors.AsType[CacheClearRateLimitError](err)
	if !ok {
		t.Fatalf("second ClearCache err = %v, want CacheClearRateLimitError", err)
	}
	if rl.RetryAfter <= 0 || rl.RetryAfter > DefaultCacheClearCooldown {
		t.Fatalf("RetryAfter = %v, want in (0, %v]", rl.RetryAfter, DefaultCacheClearCooldown)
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
	afterCooldown, err := store.ClearCache(ctx, bobID)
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

	_, err := store.ClearCache(ctx, actorID)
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
