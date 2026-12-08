package content_test

import (
	"testing"
	"time"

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
	err := store.ImportEntries(t.Context(), []content.ImportEntry{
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
