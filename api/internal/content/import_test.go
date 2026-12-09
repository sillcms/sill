package content_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"gocms/api/internal/content"
	"gocms/api/internal/testdb"
)

func TestImportEntriesPreservesDatesAndNotifiesOnce(t *testing.T) {
	pool := testdb.Open(t)
	notifier := &testdb.Notifier{}
	store := content.NewStore(pool, notifier)
	publishedAt := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	publishAt := time.Now().Add(24 * time.Hour).UTC().Truncate(time.Second)

	first := validInput("imported-first", "en")
	first.PublishAt = &publishAt
	second := validInput("imported-second", "en")
	_, err := store.ImportEntries(t.Context(), []content.ImportEntry{
		{Input: first, Status: "published", PublishedAt: &publishedAt},
		{Input: second, Status: "published"},
	})
	if err != nil {
		t.Fatalf("import entries: %v", err)
	}

	got, err := store.ListAll(t.Context(), content.ListFilter{Status: "published", Limit: 2})
	if err != nil {
		t.Fatalf("list imported entries: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("imported %d entries, want 2", len(got))
	}
	bySlug := map[string]content.Entry{}
	for _, entry := range got {
		bySlug[entry.Slug] = entry
		if entry.AuthorID != nil {
			t.Errorf("imported entry %s author_id = %s, want nil", entry.Slug, entry.AuthorID)
		}
	}
	if got := bySlug["imported-first"].PublishedAt; got == nil || !got.Equal(publishedAt) {
		t.Errorf("first published_at = %v, want %v", got, publishedAt)
	}
	if got := bySlug["imported-first"].PublishAt; got == nil || !got.Equal(publishAt) {
		t.Errorf("first publish_at = %v, want %v", got, publishAt)
	}
	if bySlug["imported-second"].PublishedAt == nil {
		t.Error("published import without published_at did not receive the import time")
	}
	if len(notifier.Calls()) != 1 {
		t.Errorf("import called notifier %d times, want 1", len(notifier.Calls()))
	}
}

type recordedEvents struct{ got []string }

func (r *recordedEvents) EntryEventTx(_ context.Context, _ pgx.Tx, event string, e content.Entry) error {
	r.got = append(r.got, event+" "+e.Slug)
	return nil
}

func TestImportEntriesAnnouncesEachPublishedEntry(t *testing.T) {
	pool := testdb.Open(t)
	events := &recordedEvents{}
	store := content.NewStore(pool, &testdb.Notifier{}).WithEntryEvents(events)

	_, err := store.ImportEntries(t.Context(), []content.ImportEntry{
		{Input: validInput("imported-live", "en"), Status: "published"},
		{Input: validInput("imported-draft", "en"), Status: "draft"},
		{Input: validInput("imported-also-live", "en"), Status: "published"},
	})
	if err != nil {
		t.Fatalf("import entries: %v", err)
	}
	want := []string{content.EventPublished + " imported-live", content.EventPublished + " imported-also-live"}
	if !slices.Equal(events.got, want) {
		t.Errorf("events = %q, want %q", events.got, want)
	}
}
