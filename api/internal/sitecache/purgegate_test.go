package sitecache

import (
	"testing"
	"time"
)

func TestGenerationGuardStoreKeepsMinimumAfterReconciliation(t *testing.T) {
	store := NewMemoryStore(1 << 20)
	ctx := t.Context()
	now := time.Now()
	if err := store.Set(ctx, "/page/", Entry{Body: []byte("page"), Generation: 1, ExpiresAt: now.Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
	gate := NewPurgeGate()
	gate.trust(0)
	guarded := &generationGuardStore{Store: store, gate: gate}

	gate.require(2)
	entry, ok, err := guarded.Get(ctx, "/page/")
	if err != nil || !ok || !entry.Purged {
		t.Fatalf("gated entry = %+v ok %v err %v, want purged", entry, ok, err)
	}
	gate.trust(2)
	entry, ok, err = guarded.Get(ctx, "/page/")
	if err != nil || !ok || !entry.Purged {
		t.Fatalf("reconciled entry = %+v ok %v err %v, want still purged", entry, ok, err)
	}
}

func TestPurgeGateMinimumDoesNotMoveDown(t *testing.T) {
	gate := NewPurgeGate()
	gate.trust(0)
	gate.require(42)
	gate.block()
	gate.trust(41)
	if got := gate.minimum(); got != 42 {
		t.Fatalf("minimum after an older reconciliation = %d, want 42", got)
	}
	gate.trust(43)
	if got := gate.minimum(); got != 43 {
		t.Fatalf("minimum after a newer reconciliation = %d, want 43", got)
	}
}

func TestGenerationGuardStoreRejectsStaleEntryAfterRedisFailover(t *testing.T) {
	store := NewMemoryStore(1 << 20)
	ctx := t.Context()
	now := time.Now()
	if err := store.Set(ctx, "/page/", Entry{Body: []byte("page"), Generation: 41, ExpiresAt: now.Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
	if err := store.Set(ctx, "/fresh/", Entry{Body: []byte("fresh"), Generation: 42, ExpiresAt: now.Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
	gate := NewPurgeGate()
	guarded := &generationGuardStore{Store: store, gate: gate}

	gate.require(42)
	gate.trust(42)
	entry, ok, err := guarded.Get(ctx, "/page/")
	if err != nil || !ok {
		t.Fatalf("gated entry ok %v err %v, want the retained entry", ok, err)
	}
	if !entry.Purged {
		t.Fatal("entry rendered at generation 41 is fresh after the gate learned 42")
	}
	entry, ok, err = guarded.Get(ctx, "/fresh/")
	if err != nil || !ok || entry.Purged {
		t.Fatalf("entry rendered at generation 42 = %+v ok %v err %v, want fresh", entry, ok, err)
	}
}
