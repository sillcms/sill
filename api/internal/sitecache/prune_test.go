package sitecache

import (
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/deploy"
)

// TestInstanceStartedAfterPruneTreatsPrunedPurgeAsApplied covers a purge whose
// row was pruned before the instance started, with a shared store that never
// recorded it (a Redis that lost its purge records).
func TestInstanceStartedAfterPruneTreatsPrunedPurgeAsApplied(t *testing.T) {
	pool := notifyTestPool(t)
	ctx := t.Context()
	suffix := uuid.NewString()[:8]
	purged := "entry:pruned-" + suffix
	record := func(tag string) {
		t.Helper()
		if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			return deploy.RecordTagsTx(ctx, tx, []string{tag})
		}); err != nil {
			t.Fatalf("record %s: %v", tag, err)
		}
	}

	rendered, err := deploy.LatestPurgeGeneration(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	store := newRedisStore(newFakeRedis())
	if err := store.Set(ctx, "/old/", Entry{Body: []byte("old"), Tags: []string{purged}, Generation: rendered}); err != nil {
		t.Fatal(err)
	}
	record(purged)
	record("entry:newer-" + suffix)
	if _, err := deploy.PrunePurgeGenerations(ctx, pool, 1, deploy.PurgeGenerationsBatch); err != nil {
		t.Fatalf("prune: %v", err)
	}
	var exists bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM purge_generations WHERE tag = $1)`, purged).Scan(&exists); err != nil {
		t.Fatal(err)
	}
	if exists {
		t.Fatal("prune kept the older purge row; the test needs it gone")
	}

	// The instance starts: its listener reconciles before the front door trusts the store.
	listener := &NotifyListener{Pool: pool, Store: store, PurgeGate: store.PurgeGate()}
	applier, durable := listener.generationApplier()
	if !durable {
		t.Fatal("redis store is not a durable generation applier")
	}
	if err := listener.reconcileDurable(ctx, applier); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	guarded := &generationGuardStore{Store: store, gate: store.PurgeGate()}
	if got, ok, err := guarded.Get(ctx, "/old/"); err != nil || !ok || !got.Purged {
		t.Fatalf("page rendered before the pruned purge: purged = %v (ok %v, err %v), want purged", got.Purged, ok, err)
	}

	generation, err := store.Generation(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Set(ctx, "/new/", Entry{Body: []byte("new"), Tags: []string{purged}, Generation: generation}); err != nil {
		t.Fatal(err)
	}
	if got, ok, err := guarded.Get(ctx, "/new/"); err != nil || !ok || got.Purged {
		t.Fatalf("page rendered after reconciling: purged = %v (ok %v, err %v), want fresh", got.Purged, ok, err)
	}
}
