package sitecache

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/deploy"
	"gocms/api/internal/testdb"
)

func recordPublishTags(t *testing.T, pool *pgxpool.Pool, tags ...string) {
	t.Helper()
	if err := pgx.BeginFunc(t.Context(), pool, func(tx pgx.Tx) error {
		return deploy.RecordTagsTx(t.Context(), tx, tags)
	}); err != nil {
		t.Fatalf("record publish tags: %v", err)
	}
}

func TestLegacyRecoveryPurgesPublicAPIWithoutPublicAPIRow(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	unpublishedEntry := "entry:" + uuid.NewString()
	const beforeUnpublish = 2
	const unpublishedAt = 3
	if _, err := pool.Exec(ctx, `INSERT INTO purge_generations (tag, generation) VALUES
		($1, $2), ($3, $2)`, unpublishedEntry, unpublishedAt, "list:post:en"); err != nil {
		t.Fatalf("record legacy unpublish generations: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE purge_generation_state SET generation = $1 WHERE id = true`, unpublishedAt); err != nil {
		t.Fatalf("set latest generation: %v", err)
	}
	var hasPublicAPIRow bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM purge_generations WHERE tag = $1)`, deploy.PublicAPITag).Scan(&hasPublicAPIRow); err != nil {
		t.Fatalf("check public API generation row: %v", err)
	}
	if hasPublicAPIRow {
		t.Fatal("legacy fixture has a public API generation row")
	}

	cache := newRedisStore(newFakeRedis())
	path := "/api/public/v1/entries/post/en/withdrawn"
	if err := cache.Set(ctx, path, Entry{
		Body: []byte(`{"data":{"slug":"withdrawn"}}`), Tags: []string{publicAPITag},
		Generation: beforeUnpublish, ExpiresAt: time.Now().Add(time.Minute),
	}); err != nil {
		t.Fatalf("seed public API response: %v", err)
	}

	listener := &NotifyListener{Pool: pool, Store: cache, PurgeGate: cache.PurgeGate()}
	applier, durable := listener.generationApplier()
	if !durable {
		t.Fatal("redis store is not a durable generation applier")
	}
	if err := listener.reconcileDurable(ctx, applier); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	entry, ok, err := cache.Get(ctx, path)
	if err != nil || !ok {
		t.Fatalf("public API cache lookup = ok %v err %v", ok, err)
	}
	if !entry.Purged {
		t.Fatal("response from before a legacy unpublish is still fresh after recovery")
	}
}

func TestPrunedPublicAPIRowRecoveryUsesNewestGeneration(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	unpublishedEntry := "entry:" + uuid.NewString()
	pathTag := deploy.PathTag("/moved-" + uuid.NewString())
	const beforeUnpublish = 2
	const unpublishedAt = 3
	const addressPurgeAt = 4
	if _, err := pool.Exec(ctx, `INSERT INTO purge_generations (tag, generation) VALUES
		($1, $2), ($3, $2), ($4, $2), ($5, $6)`,
		unpublishedEntry, unpublishedAt, "list:post:en", deploy.PublicAPITag, pathTag, addressPurgeAt); err != nil {
		t.Fatalf("record purge generations: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE purge_generation_state SET generation = $1 WHERE id = true`, addressPurgeAt); err != nil {
		t.Fatalf("set latest generation: %v", err)
	}
	deleted, err := deploy.PrunePurgeGenerations(ctx, pool, 1, deploy.PurgeGenerationsBatch)
	if err != nil {
		t.Fatalf("prune purge generations: %v", err)
	}
	if deleted != 3 {
		t.Fatalf("prune deleted %d rows, want 3", deleted)
	}
	var hasPublicAPIRow bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM purge_generations WHERE tag = $1)`, deploy.PublicAPITag).Scan(&hasPublicAPIRow); err != nil {
		t.Fatalf("check public API generation row: %v", err)
	}
	if hasPublicAPIRow {
		t.Fatal("prune kept the public API generation row")
	}

	cache := newRedisStore(newFakeRedis())
	path := "/api/public/v1/entries/post/en/withdrawn"
	if err := cache.Set(ctx, path, Entry{
		Body: []byte(`{"data":{"slug":"withdrawn"}}`), Tags: []string{publicAPITag},
		Generation: beforeUnpublish, ExpiresAt: time.Now().Add(time.Minute),
	}); err != nil {
		t.Fatalf("seed public API response: %v", err)
	}

	listener := &NotifyListener{Pool: pool, Store: cache, PurgeGate: cache.PurgeGate()}
	applier, durable := listener.generationApplier()
	if !durable {
		t.Fatal("redis store is not a durable generation applier")
	}
	if err := listener.reconcileDurable(ctx, applier); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	entry, ok, err := cache.Get(ctx, path)
	if err != nil || !ok {
		t.Fatalf("public API cache lookup = ok %v err %v", ok, err)
	}
	if !entry.Purged {
		t.Fatal("response from before an unpublish is still fresh after its public API generation was pruned")
	}
}

func TestAddressPurgeRecoveryKeepsPublicAPICache(t *testing.T) {
	pool := notifyTestPool(t)
	channel := "sitecache_purge_test_" + uuid.NewString()
	cache := newRedisStore(newFakeRedis())
	ctx := t.Context()
	publisher := CachePublisher{Pool: pool, Channel: channel}
	contentTag := "entry:recovery-" + uuid.NewString()
	pathTag := deploy.PathTag("/recovery-" + uuid.NewString())

	recordPublishTags(t, pool, contentTag)
	if err := publisher.Publish(ctx, deploy.PublishEvent{Tags: []string{contentTag}}); err != nil {
		t.Fatalf("full publish: %v", err)
	}
	publicGeneration, err := deploy.LatestPurgeGeneration(ctx, pool)
	if err != nil {
		t.Fatalf("read full publish generation: %v", err)
	}

	recordPublishTags(t, pool, pathTag)
	if err := publisher.Publish(ctx, deploy.PublishEvent{AddressPurge: true, Tags: []string{pathTag}}); err != nil {
		t.Fatalf("address purge: %v", err)
	}

	expires := time.Now().Add(time.Minute)
	for _, entry := range []struct {
		path       string
		generation uint64
	}{
		{"/api/public/v1/languages", publicGeneration},
		{"/api/public/v1/older", publicGeneration - 1},
	} {
		if err := cache.Set(ctx, entry.path, Entry{Body: []byte(`{"data":[]}`), Tags: []string{publicAPITag}, Generation: entry.generation, ExpiresAt: expires}); err != nil {
			t.Fatalf("seed %s: %v", entry.path, err)
		}
	}

	listener := &NotifyListener{Pool: pool, Store: cache, Channel: channel, PurgeGate: cache.PurgeGate()}
	applier, durable := listener.generationApplier()
	if !durable {
		t.Fatal("redis store is not a durable generation applier")
	}
	if err := listener.reconcileDurable(ctx, applier); err != nil {
		t.Fatalf("reconcile: %v", err)
	}

	entry, ok, err := cache.Get(ctx, "/api/public/v1/languages")
	if err != nil || !ok {
		t.Fatalf("public API cache lookup = ok %v err %v", ok, err)
	}
	if entry.Purged {
		t.Fatal("address-only purge cleared the public API cache on recovery")
	}
	older, ok, err := cache.Get(ctx, "/api/public/v1/older")
	if err != nil || !ok {
		t.Fatalf("older public API cache lookup = ok %v err %v", ok, err)
	}
	if !older.Purged {
		t.Fatal("full publish did not purge the older public API cache entry on recovery")
	}
}
