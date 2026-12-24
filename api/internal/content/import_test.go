package content_test

import (
	"context"
	"errors"
	"slices"
	"strings"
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

func TestImportDoesNotTakeAReservedAddress(t *testing.T) {
	for _, form := range []string{"scheduled change", "scheduled release"} {
		t.Run(form, func(t *testing.T) {
			f := newScheduledFixture(t)
			_, slug, _ := f.movedLater(t, form)
			in := content.Input{Type: "post", Slug: slug, Lang: "en", Title: "Imported"}
			_, err := f.store.ImportEntries(t.Context(), []content.ImportEntry{{Input: in, Status: "draft"}})
			if !errors.Is(err, content.ErrAddressReserved) {
				t.Fatalf("import at the reserved address = %v, want ErrAddressReserved", err)
			}
			var rows int
			if err := f.pool.QueryRow(t.Context(), `SELECT count(*) FROM entries WHERE slug = $1 AND lang = 'en'`, slug).Scan(&rows); err != nil {
				t.Fatal(err)
			}
			if rows != 0 {
				t.Fatalf("entries at the reserved address = %d, want 0", rows)
			}
		})
	}
}

func TestImportReservesAddressesOfASwitchedOffLanguage(t *testing.T) {
	pool := testdb.Open(t)
	t.Cleanup(func() { testdb.RemoveLanguages(t, pool, "de", "fr") })
	if _, err := pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix, active) VALUES ('de', 'de', false), ('fr', 'fr', true)
		ON CONFLICT (code) DO UPDATE SET url_prefix = EXCLUDED.url_prefix, active = EXCLUDED.active`); err != nil {
		t.Fatal(err)
	}
	store := content.NewStore(pool, &testdb.Notifier{})
	page := func(lang, slug string) error {
		_, err := store.ImportEntries(t.Context(), []content.ImportEntry{
			{Input: content.Input{Type: "page", Slug: slug, Lang: lang, Title: slug}, Status: "published"}})
		return err
	}
	err := page("en", "de")
	if invalid, ok := errors.AsType[content.ValidationError](err); !ok || invalid.Field != "slug" {
		t.Errorf("import an English page at the German home = %v, want a ValidationError on slug", err)
	}
	// Its address is /de/fr/, not the French home.
	if err := page("de", "fr"); err != nil {
		t.Errorf("import a German page with the slug fr: %v", err)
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

// While the site requires approval an import cannot publish: a published row
// is refused by name, and nothing is imported. Other statuses still import.
func TestImportEntriesRefusesPublishedWhileApprovalRequired(t *testing.T) {
	pool := testdb.Open(t)
	store := content.NewStore(pool, &testdb.Notifier{})
	if _, err := pool.Exec(t.Context(), `INSERT INTO site_settings (id, require_approval) VALUES (true, true)`); err != nil {
		t.Fatal(err)
	}
	_, err := store.ImportEntries(t.Context(), []content.ImportEntry{
		{Input: validInput("gated-draft", "en"), Status: "draft"},
		{Input: validInput("gated-live", "en"), Status: "published"},
	})
	var invalid content.ValidationError
	if !errors.As(err, &invalid) || invalid.Field != "status" || !strings.Contains(err.Error(), "entry 2 (post/en/gated-live)") {
		t.Fatalf("import published while approval is required: %v, want a status ValidationError naming entry 2", err)
	}
	var n int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM entries`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("%d entries imported, want none", n)
	}
	if _, err := store.ImportEntries(t.Context(), []content.ImportEntry{
		{Input: validInput("gated-draft", "en"), Status: "draft"},
		{Input: validInput("gated-private", "en"), Status: "private"},
	}); err != nil {
		t.Fatalf("import draft and private while approval is required: %v", err)
	}
}

// Deleting a file locks the entries that use it before the file.
func TestImportLocksTranslationsBeforeMedia(t *testing.T) {
	f := newFieldsFixture(t)
	f.german(t)
	cover := f.media(t, "image/png")
	source := f.create(t, validInput("source", "en"))
	german := withGroup(validInput("quelle", "de"), source)
	german.CoverMediaID = content.OptionalID{Set: true, ID: &cover}
	testdb.LocksInOrder(t, f.pool, func() error {
		_, err := f.ImportEntries(t.Context(), []content.ImportEntry{{Input: german}})
		return err
	}, `SELECT 1 FROM entries WHERE id = $1 FOR NO KEY UPDATE`, source.ID, `SELECT 1 FROM media WHERE id = $1 FOR UPDATE`, cover)
}
