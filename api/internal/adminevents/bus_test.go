package adminevents_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"gocms/api/internal/adminevents"
	"gocms/api/internal/testdb"
)

func TestPublishNilExecer(t *testing.T) {
	if err := adminevents.Publish(t.Context(), nil, adminevents.Event{Type: adminevents.TypeHeartbeat}); err != nil {
		t.Fatalf("Publish with nil Execer: %v", err)
	}
}

func TestPublishRejectsOversizedPayload(t *testing.T) {
	pool := testdb.Open(t)
	ev := adminevents.Event{Type: adminevents.TypeJobChanged, JobID: strings.Repeat("x", 8000)}
	if err := adminevents.Publish(t.Context(), pool, ev); err == nil {
		t.Fatal("expected an error for a payload over the notify limit")
	}
}

func TestListenerDeliversPublishedEvents(t *testing.T) {
	pool := testdb.Open(t)
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)

	hub := adminevents.NewHub()
	t.Cleanup(hub.Close)
	sub := hub.Subscribe(uuid.New(), allowAll)

	listening := make(chan struct{})
	l := &adminevents.Listener{Pool: pool, Hub: hub, OnListen: func() { close(listening) }}
	go func() { _ = l.Run(ctx) }()
	select {
	case <-listening:
	case <-time.After(10 * time.Second):
		t.Fatal("listener did not subscribe")
	}

	entryID, actorID := uuid.New(), uuid.New()
	version := 7
	want := adminevents.Event{
		Type:    adminevents.TypeEntryChanged,
		EntryID: &entryID,
		ActorID: &actorID,
		Version: &version,
	}
	if err := adminevents.Publish(ctx, pool, want); err != nil {
		t.Fatalf("Publish: %v", err)
	}

	select {
	case got, ok := <-sub.Events():
		if !ok {
			t.Fatal("subscription closed unexpectedly")
		}
		if got.Type != want.Type || got.EntryID == nil || *got.EntryID != entryID ||
			got.ActorID == nil || *got.ActorID != actorID || got.Version == nil || *got.Version != version {
			t.Fatalf("got %+v, want entry.changed for %s v%d", got, entryID, version)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for published event")
	}
}

func TestPublishInRolledBackTxDeliversNothing(t *testing.T) {
	pool := testdb.Open(t)
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)

	hub := adminevents.NewHub()
	t.Cleanup(hub.Close)
	sub := hub.Subscribe(uuid.New(), allowAll)

	listening := make(chan struct{})
	l := &adminevents.Listener{Pool: pool, Hub: hub, OnListen: func() { close(listening) }}
	go func() { _ = l.Run(ctx) }()
	select {
	case <-listening:
	case <-time.After(10 * time.Second):
		t.Fatal("listener did not subscribe")
	}

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	if err := adminevents.Publish(ctx, tx, adminevents.Event{Type: adminevents.TypeHeartbeat}); err != nil {
		t.Fatalf("Publish in tx: %v", err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatalf("rollback: %v", err)
	}

	select {
	case _, ok := <-sub.Events():
		if !ok {
			t.Fatal("subscription closed unexpectedly")
		}
		t.Fatal("rolled-back notification reached subscribers")
	case <-time.After(500 * time.Millisecond):
	}
}
