package adminevents_test

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/adminevents"
)

func allowAll(adminevents.Event) bool { return true }

func drain(t *testing.T, sub *adminevents.Subscription) (adminevents.WireEvent, bool) {
	t.Helper()
	ev, ok := <-sub.Events()
	return ev, ok
}

func TestSubscribeRejectsEmptyArgs(t *testing.T) {
	hub := adminevents.NewHub()
	defer hub.Close()

	for _, tc := range []struct {
		name   string
		userID uuid.UUID
		allow  func(adminevents.Event) bool
	}{
		{"nil user", uuid.Nil, allowAll},
		{"nil filter", uuid.New(), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sub := hub.Subscribe(tc.userID, tc.allow)
			if _, ok := drain(t, sub); ok {
				t.Fatal("expected a pre-closed subscription")
			}
		})
	}
	if got := hub.ActiveStreams(); got != 0 {
		t.Fatalf("ActiveStreams = %d, want 0", got)
	}
}

func TestBroadcastFiltersBySubscription(t *testing.T) {
	hub := adminevents.NewHub()
	defer hub.Close()

	entryID := uuid.New()

	matching := hub.Subscribe(uuid.New(), func(ev adminevents.Event) bool {
		return ev.Type == adminevents.TypeEntryChanged
	})
	nonMatching := hub.Subscribe(uuid.New(), func(ev adminevents.Event) bool {
		return ev.Type == adminevents.TypeReviewChanged
	})

	hub.Broadcast(adminevents.Event{Type: adminevents.TypeEntryChanged, EntryID: &entryID})
	ev, ok := drain(t, matching)
	if !ok {
		t.Fatal("matching subscription closed unexpectedly")
	}
	if ev.Type != adminevents.TypeEntryChanged || ev.EntryID == nil || *ev.EntryID != entryID {
		t.Fatalf("got %+v, want entry.changed for %s", ev, entryID)
	}
	select {
	case _, ok := <-nonMatching.Events():
		if !ok {
			t.Fatal("non-matching subscription closed unexpectedly")
		}
		t.Fatal("non-matching subscription received an event")
	default:
	}

	hub.Broadcast(adminevents.Event{Type: adminevents.TypeReviewChanged})
	if _, ok := drain(t, nonMatching); !ok {
		t.Fatal("non-matching subscription closed unexpectedly")
	}
}

func TestBroadcastStripsRoutingFields(t *testing.T) {
	hub := adminevents.NewHub()
	defer hub.Close()

	sub := hub.Subscribe(uuid.New(), allowAll)
	userID, authorID := uuid.New(), uuid.New()
	hub.Broadcast(adminevents.Event{
		Type:     adminevents.TypeNotification,
		UserID:   &userID,
		AuthorID: &authorID,
	})

	ev, ok := drain(t, sub)
	if !ok {
		t.Fatal("subscription closed unexpectedly")
	}
	payload, err := json.Marshal(ev)
	if err != nil {
		t.Fatalf("marshal wire event: %v", err)
	}
	var keys map[string]any
	if err := json.Unmarshal(payload, &keys); err != nil {
		t.Fatalf("unmarshal wire event: %v", err)
	}
	for _, key := range []string{"user_id", "author_id"} {
		if _, leaked := keys[key]; leaked {
			t.Fatalf("wire event leaks routing field %q: %s", key, payload)
		}
	}
}

func TestUpdateFilterAppliesToFutureBroadcasts(t *testing.T) {
	hub := adminevents.NewHub()
	defer hub.Close()

	sub := hub.Subscribe(uuid.New(), func(adminevents.Event) bool { return false })
	sub.UpdateFilter(allowAll)
	hub.Broadcast(adminevents.Event{Type: adminevents.TypeHeartbeat})
	if _, ok := drain(t, sub); !ok {
		t.Fatal("subscription closed unexpectedly")
	}
}

func TestSubscriptionClose(t *testing.T) {
	hub := adminevents.NewHub()
	defer hub.Close()

	sub := hub.Subscribe(uuid.New(), allowAll)
	sub.Close()
	sub.Close() // idempotent
	if _, ok := drain(t, sub); ok {
		t.Fatal("expected closed Events channel")
	}
	if got := hub.ActiveStreams(); got != 0 {
		t.Fatalf("ActiveStreams = %d, want 0", got)
	}
}

func TestStreamCapEvictsOldest(t *testing.T) {
	hub := adminevents.NewHub()
	defer hub.Close()

	userID := uuid.New()
	first := hub.Subscribe(userID, allowAll)
	for range 5 {
		hub.Subscribe(userID, allowAll)
	}
	if _, ok := drain(t, first); ok {
		t.Fatal("oldest stream not evicted past the per-user cap")
	}
	if got := hub.ActiveStreams(); got != 5 {
		t.Fatalf("ActiveStreams = %d, want 5", got)
	}
}

func TestBroadcastEvictsSlowSubscriber(t *testing.T) {
	hub := adminevents.NewHub()
	defer hub.Close()

	sub := hub.Subscribe(uuid.New(), allowAll)
	// Fill the 16-event buffer, then overflow it; the subscriber must be
	// evicted rather than blocking the broadcaster.
	for range 17 {
		hub.Broadcast(adminevents.Event{Type: adminevents.TypeHeartbeat})
	}
	for range 16 {
		if _, ok := drain(t, sub); !ok {
			t.Fatal("buffered events lost before eviction")
		}
	}
	if _, ok := drain(t, sub); ok {
		t.Fatal("slow subscriber not evicted after overflow")
	}
	if got := hub.ActiveStreams(); got != 0 {
		t.Fatalf("ActiveStreams = %d, want 0", got)
	}
}

func TestHubClose(t *testing.T) {
	hub := adminevents.NewHub()
	open := hub.Subscribe(uuid.New(), allowAll)
	hub.Close()
	hub.Close() // idempotent
	if _, ok := drain(t, open); ok {
		t.Fatal("hub Close left a stream open")
	}
	sub := hub.Subscribe(uuid.New(), allowAll)
	if _, ok := drain(t, sub); ok {
		t.Fatal("Subscribe after Close must return a closed stream")
	}
}
