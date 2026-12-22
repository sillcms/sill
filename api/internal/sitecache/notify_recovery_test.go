package sitecache

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/deploy"
)

func recordPublishTags(t *testing.T, pool *pgxpool.Pool, tags ...string) {
	t.Helper()
	if err := pgx.BeginFunc(t.Context(), pool, func(tx pgx.Tx) error {
		return deploy.RecordTagsTx(t.Context(), tx, tags)
	}); err != nil {
		t.Fatalf("record publish tags: %v", err)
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
