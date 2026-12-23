package scheduler_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/riverqueue/river"

	"gocms/api/internal/adminevents"
	"gocms/api/internal/scheduler"
	"gocms/api/internal/testdb"
)

func TestWorkerPublishesEntryChangedForScheduledEntry(t *testing.T) {
	pool := testdb.Open(t)
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)

	dueID := uuid.New()
	authorID := testdb.User(t, pool, "author")
	hub := adminevents.NewHub()
	t.Cleanup(hub.Close)
	// AuthorID never reaches the wire, so the filter checks it.
	sub := hub.Subscribe(uuid.New(), func(ev adminevents.Event) bool {
		return ev.AuthorID != nil && *ev.AuthorID == authorID
	})
	listening := make(chan struct{})
	l := &adminevents.Listener{Pool: pool, Hub: hub, OnListen: func() { close(listening) }}
	go func() { _ = l.Run(ctx) }()
	select {
	case <-listening:
	case <-time.After(10 * time.Second):
		t.Fatal("listener did not subscribe")
	}

	if _, err := pool.Exec(ctx, `INSERT INTO entries
		(id, type, slug, lang, translation_group, status, title, publish_at, author_id, scheduled_by)
		VALUES ($1, 'post', 'due', 'en', $2, 'scheduled', 'Due', now() - interval '1 minute', $3, $3)`,
		dueID, uuid.New(), authorID); err != nil {
		t.Fatalf("insert scheduled entry: %v", err)
	}

	worker := scheduler.NewWorker(pool, &testdb.Notifier{})
	if err := worker.Work(ctx, &river.Job[scheduler.PublishDueArgs]{}); err != nil {
		t.Fatalf("work: %v", err)
	}
	var version int
	if err := pool.QueryRow(ctx, `SELECT version FROM entries WHERE id = $1`, dueID).Scan(&version); err != nil {
		t.Fatalf("read version: %v", err)
	}

	for {
		select {
		case got := <-sub.Events():
			if got.Type != adminevents.TypeEntryChanged || got.EntryID == nil || *got.EntryID != dueID {
				continue
			}
			if got.Version == nil || *got.Version != version {
				t.Fatalf("event %+v, want version %d", got, version)
			}
			return
		case <-time.After(10 * time.Second):
			t.Fatal("no entry.changed event for the scheduled entry")
		}
	}
}
