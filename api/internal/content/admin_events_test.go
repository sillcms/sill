package content_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/adminevents"
	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/testdb"
)

// listenAdminEvents returns the events broadcast after it returns, with the
// author each one is filtered by.
func listenAdminEvents(t *testing.T, pool *pgxpool.Pool) <-chan adminevents.Event {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	hub := adminevents.NewHub()
	seen := make(chan adminevents.Event, 32)
	hub.Subscribe(uuid.New(), func(ev adminevents.Event) bool { seen <- ev; return false })
	listening, done := make(chan struct{}), make(chan struct{})
	var listeningOnce sync.Once
	l := &adminevents.Listener{Pool: pool, Hub: hub, OnListen: func() { listeningOnce.Do(func() { close(listening) }) }}
	go func() { defer close(done); _ = l.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	select {
	case <-listening:
	case <-time.After(10 * time.Second):
		t.Fatal("listener did not subscribe")
	}
	return seen
}

func nextAdminEvent(t *testing.T, seen <-chan adminevents.Event, what string) adminevents.Event {
	t.Helper()
	select {
	case ev := <-seen:
		return ev
	case <-time.After(3 * time.Second):
		t.Fatalf("no event after %s", what)
		return adminevents.Event{}
	}
}

func TestAssigningPublishesAReviewEvent(t *testing.T) {
	pool := testdb.Open(t)
	store := content.NewStore(pool, &testdb.Notifier{})
	editor := &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}
	reviewer := testdb.User(t, pool, "editor")
	e, _ := publishedEntry(t, store, editor, "assign-events")
	seen := listenAdminEvents(t, pool)

	check := func(what string) {
		t.Helper()
		ev := nextAdminEvent(t, seen, what)
		if ev.Type != adminevents.TypeReviewChanged || ev.EntryID == nil || *ev.EntryID != e.ID ||
			ev.ActorID == nil || *ev.ActorID != editor.ID || ev.AuthorID == nil || *ev.AuthorID != editor.ID {
			t.Fatalf("event after %s = %+v, want review.changed for the entry", what, ev)
		}
	}
	if _, err := store.Assign(t.Context(), e.ID, content.AssignmentInput{ReviewerID: &reviewer}, editor); err != nil {
		t.Fatal(err)
	}
	check("Assign")
	if _, err := store.Unassign(t.Context(), e.ID, reviewer, editor); err != nil {
		t.Fatal(err)
	}
	check("Unassign")
}

func TestFailedScheduledChangePublishesAnEntryEvent(t *testing.T) {
	pool := testdb.Open(t)
	store := content.NewStore(pool, &testdb.Notifier{})
	ctx := t.Context()
	editor := &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}
	e, in := publishedEntry(t, store, editor, "apply-fails")
	in.Slug = "taken-later"
	if _, err := store.Save(ctx, e.ID, in, editor, content.SaveOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ScheduleDraft(ctx, e.ID, time.Now().Add(time.Hour), editor); err != nil {
		t.Fatal(err)
	}
	// The API refuses a reserved address, so the clash is written directly.
	other, _ := publishedEntry(t, store, editor, "takes-it")
	if _, err := pool.Exec(ctx, `UPDATE entries SET slug = 'taken-later' WHERE id = $1`, other.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE entry_drafts SET publish_at = now() - interval '1 minute' WHERE entry_id = $1`, e.ID); err != nil {
		t.Fatal(err)
	}
	seen := listenAdminEvents(t, pool)
	if err := store.ApplyDueDraft(ctx, e.ID); err != nil {
		t.Fatal(err)
	}
	var needsReview bool
	var version int
	if err := pool.QueryRow(ctx, `SELECT d.needs_review, e.version FROM entry_drafts d JOIN entries e ON e.id = d.entry_id
		WHERE e.id = $1`, e.ID).Scan(&needsReview, &version); err != nil || !needsReview {
		t.Fatalf("needs_review = %v, %v, want the apply to have failed", needsReview, err)
	}
	ev := nextAdminEvent(t, seen, "the failed apply")
	if ev.Type != adminevents.TypeEntryChanged || ev.EntryID == nil || *ev.EntryID != e.ID ||
		ev.AuthorID == nil || *ev.AuthorID != editor.ID || ev.Version == nil || *ev.Version != version {
		t.Fatalf("event = %+v, want entry.changed for the entry at version %d", ev, version)
	}
}
