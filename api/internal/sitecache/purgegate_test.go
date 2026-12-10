package sitecache

import (
	"testing"
	"time"
)

func TestGenerationGuardStoreTrustsAgainAfterReconciliation(t *testing.T) {
	store := NewMemoryStore(1 << 20)
	ctx := t.Context()
	now := time.Now()
	if err := store.Set(ctx, "/page/", Entry{Body: []byte("page"), Generation: 1, ExpiresAt: now.Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
	gate := NewPurgeGate()
	gate.trust()
	guarded := &generationGuardStore{Store: store, gate: gate}

	gate.require(2)
	entry, ok, err := guarded.Get(ctx, "/page/")
	if err != nil || !ok || !entry.Purged {
		t.Fatalf("gated entry = %+v ok %v err %v, want purged", entry, ok, err)
	}
	gate.trust()
	entry, ok, err = guarded.Get(ctx, "/page/")
	if err != nil || !ok || entry.Purged {
		t.Fatalf("reconciled entry = %+v ok %v err %v, want fresh again", entry, ok, err)
	}
}
