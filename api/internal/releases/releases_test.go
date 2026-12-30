package releases_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/db"
	"gocms/api/internal/model"
	"gocms/api/internal/releases"
	"gocms/api/internal/terms"
	"gocms/api/internal/testdb"
)

type releaseFixture struct {
	store   *releases.Store
	content *content.Store
	pool    *pgxpool.Pool
	editor  *auth.User
	notify  *testdb.Notifier
}

func newReleaseFixture(t *testing.T) releaseFixture {
	t.Helper()
	pool := testdb.Open(t)
	notify := &testdb.Notifier{}
	contentStore := content.NewStore(pool, notify)
	editor := &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}
	return releaseFixture{
		store:   releases.NewStore(pool, contentStore),
		content: contentStore,
		pool:    pool,
		editor:  editor,
		notify:  notify,
	}
}

func (f releaseFixture) entry(t *testing.T, slug, title string) content.Entry {
	t.Helper()
	entry, err := f.content.Create(t.Context(), content.Input{Type: "post", Slug: slug, Lang: "en", Title: title}, f.editor)
	if err != nil {
		t.Fatal(err)
	}
	return entry
}

func TestAddEntryKeepsPinAndSecondOpenReleaseConflict(t *testing.T) {
	f := newReleaseFixture(t)
	entry := f.entry(t, "repin-"+uuid.NewString()[:8], "Before")
	first, err := f.store.Create(t.Context(), "First", f.editor)
	if err != nil {
		t.Fatal(err)
	}
	second, err := f.store.Create(t.Context(), "Second", f.editor)
	if err != nil {
		t.Fatal(err)
	}

	added, created, err := f.store.AddEntry(t.Context(), first.ID, entry.ID, f.editor)
	if err != nil {
		t.Fatal(err)
	}
	if !created {
		t.Fatal("first add created = false, want true")
	}
	pinnedVersion := added.Entries[0].PinnedVersion
	updated, err := f.content.Save(t.Context(), entry.ID, content.Input{Type: "post", Slug: entry.Slug, Lang: "en", Title: "After"}, f.editor, content.SaveOptions{})
	if err != nil {
		t.Fatal(err)
	}
	// Adding a member again reports it was not created and keeps the pin.
	again, created, err := f.store.AddEntry(t.Context(), first.ID, entry.ID, f.editor)
	if err != nil {
		t.Fatal(err)
	}
	if created {
		t.Fatal("second add created = true, want false")
	}
	if !again.Entries[0].ChangedSincePin || again.Entries[0].PinnedVersion != pinnedVersion {
		t.Fatalf("entry after second add = %+v, want pin %d kept and changed_since_pin true", again.Entries[0], pinnedVersion)
	}
	repinned, err := f.store.Use(t.Context(), first.ID, entry.ID, "latest", f.editor)
	if err != nil {
		t.Fatal(err)
	}
	if repinned.Entries[0].ChangedSincePin || repinned.Entries[0].PinnedVersion != updated.Version {
		t.Fatalf("repinned entry = %+v, want version %d and unchanged", repinned.Entries[0], updated.Version)
	}
	if _, _, err := f.store.AddEntry(t.Context(), second.ID, entry.ID, f.editor); !errors.Is(err, db.ErrConflict) {
		t.Fatalf("add to second release error = %v, want conflict", err)
	}
	holding, err := f.store.ForEntry(t.Context(), entry.ID, f.editor)
	if err != nil {
		t.Fatal(err)
	}
	if len(holding) != 1 || holding[0].ID != first.ID || holding[0].EntryCount != 1 {
		t.Fatalf("releases for entry = %+v, want only %s with one entry", holding, first.ID)
	}
}

func TestPublishValidationIsAtomic(t *testing.T) {
	f := newReleaseFixture(t)
	suffix := uuid.NewString()[:8]
	trashed := f.entry(t, "atomic-trash-"+suffix, "Trashed")
	kept := f.entry(t, "atomic-kept-"+suffix, "Kept")
	release, err := f.store.Create(t.Context(), "Atomic", f.editor)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range []content.Entry{trashed, kept} {
		if _, _, err := f.store.AddEntry(t.Context(), release.ID, entry.ID, f.editor); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.content.SetStatus(t.Context(), trashed.ID, "trash"); err != nil {
		t.Fatal(err)
	}

	f.notify.Reset()
	_, err = f.store.Publish(t.Context(), release.ID, nil, f.editor)
	var conflict content.PublishConflictError
	if !errors.As(err, &conflict) || !strings.Contains(err.Error(), "Trashed") {
		t.Fatalf("publish error = %v, want a conflict naming the trashed entry", err)
	}
	statuses := map[uuid.UUID]string{trashed.ID: "trash", kept.ID: "draft"}
	for id, want := range statuses {
		entry, getErr := f.content.Get(t.Context(), id)
		if getErr != nil {
			t.Fatal(getErr)
		}
		if entry.Status != want {
			t.Fatalf("entry %s status = %q, want %q", id, entry.Status, want)
		}
	}
	after, err := f.store.Get(t.Context(), release.ID, f.editor)
	if err != nil {
		t.Fatal(err)
	}
	if after.Status != "open" || len(f.notify.Calls()) != 0 {
		t.Fatalf("after refused publish release status = %q notifier calls = %v", after.Status, f.notify.Calls())
	}
}

func TestApprovalIsPartOfReadiness(t *testing.T) {
	f := newReleaseFixture(t)
	if _, err := f.pool.Exec(t.Context(), `INSERT INTO site_settings (id, require_approval) VALUES (true, true)
		ON CONFLICT (id) DO UPDATE SET require_approval = true`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := f.pool.Exec(context.Background(), `DELETE FROM site_settings`); err != nil {
			t.Errorf("reset site_settings: %v", err)
		}
	})
	entry := f.entry(t, "approval-"+uuid.NewString()[:8], "Needs approval")
	release, err := f.store.Create(t.Context(), "Approval", f.editor)
	if err != nil {
		t.Fatal(err)
	}
	release, _, err = f.store.AddEntry(t.Context(), release.ID, entry.ID, f.editor)
	if err != nil {
		t.Fatal(err)
	}
	if release.Entries[0].Ready {
		t.Fatalf("unapproved entry = %+v, want ready false", release.Entries[0])
	}
	if _, err := f.store.Publish(t.Context(), release.ID, nil, f.editor); !errors.Is(err, db.ErrConflict) {
		t.Fatalf("publish error = %v, want conflict", err)
	}
}

func TestRenameAndDeleteNeedTheOwnerOrAnyEntryEditor(t *testing.T) {
	f := newReleaseFixture(t)
	author := &auth.User{ID: testdb.User(t, f.pool, "author"), Role: auth.RoleAuthor}
	release, err := f.store.Create(t.Context(), "Before rename", f.editor)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Update(t.Context(), release.ID, "Author rename", author); !errors.Is(err, content.ErrForbidden) {
		t.Fatalf("author rename error = %v, want forbidden", err)
	}
	release, err = f.store.Update(t.Context(), release.ID, "After rename", f.editor)
	if err != nil {
		t.Fatal(err)
	}
	if release.Name != "After rename" {
		t.Fatalf("renamed release = %q", release.Name)
	}
	if _, err := f.store.Delete(t.Context(), release.ID, author); !errors.Is(err, content.ErrForbidden) {
		t.Fatalf("author delete error = %v, want forbidden", err)
	}
	if _, err := f.store.Delete(t.Context(), release.ID, f.editor); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Get(t.Context(), release.ID, f.editor); !errors.Is(err, releases.ErrNotFound) {
		t.Fatalf("get deleted release error = %v, want not found", err)
	}
}

func waitForReleaseLockWaiter(t *testing.T, pool *pgxpool.Pool, done <-chan error) {
	t.Helper()
	waitForReleaseLockWaiters(t, pool, 1, done)
}

func waitForReleaseLockWaiters(t *testing.T, pool *pgxpool.Pool, want int, done <-chan error) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for len(done) == 0 && time.Now().Before(deadline) {
		var waiting int
		if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting >= want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A save that updates its pin twice makes PostgreSQL check the release row while
// the save holds the entry the other side waits for.
func TestSavingAPinnedEntryDoesNotDeadlockWithItsRelease(t *testing.T) {
	for name, act := range map[string]func(f releaseFixture, releaseID, entryID uuid.UUID) error{
		"publish": func(f releaseFixture, releaseID, _ uuid.UUID) error {
			_, err := f.store.Publish(context.Background(), releaseID, nil, f.editor)
			return err
		},
		"schedule": func(f releaseFixture, releaseID, _ uuid.UUID) error {
			_, err := f.store.Schedule(context.Background(), releaseID, time.Now().Add(time.Hour), nil, f.editor)
			return err
		},
		"add again": func(f releaseFixture, releaseID, entryID uuid.UUID) error {
			_, _, err := f.store.AddEntry(context.Background(), releaseID, entryID, f.editor)
			return err
		},
		"use latest": func(f releaseFixture, releaseID, entryID uuid.UUID) error {
			_, err := f.store.Use(context.Background(), releaseID, entryID, "latest", f.editor)
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newReleaseFixture(t)
			entry := f.entry(t, "deadlock-"+uuid.NewString()[:8], "Saved")
			release, err := f.store.Create(t.Context(), "Deadlock", f.editor)
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err := f.store.AddEntry(t.Context(), release.ID, entry.ID, f.editor); err != nil {
				t.Fatal(err)
			}

			save, err := f.pool.Begin(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = save.Rollback(context.Background()) }()
			if _, err := save.Exec(t.Context(), `SELECT 1 FROM entries WHERE id = $1 FOR UPDATE`, entry.ID); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- act(f, release.ID, entry.ID) }()
			waitForReleaseLockWaiter(t, f.pool, done)
			for range 2 {
				if _, err := save.Exec(t.Context(), `UPDATE release_entries SET pinned_version = pinned_version WHERE entry_id = $1`, entry.ID); err != nil {
					t.Fatalf("the save's own pin update: %v", err)
				}
			}
			if err := save.Commit(t.Context()); err != nil {
				t.Fatal(err)
			}
			if err := <-done; err != nil {
				t.Errorf("after the save: %v", err)
			}
		})
	}
}

func TestAddEntryChecksTheEditRightWhenThePinCommits(t *testing.T) {
	f := newReleaseFixture(t)
	author := &auth.User{ID: testdb.User(t, f.pool, "author"), Role: auth.RoleAuthor}
	otherAuthor := testdb.User(t, f.pool, "author")
	entry, err := f.content.Create(t.Context(), content.Input{Type: "post", Slug: "pin-race-" + uuid.NewString()[:8], Lang: "en", Title: "Pin race"}, author)
	if err != nil {
		t.Fatal(err)
	}
	release, err := f.store.Create(t.Context(), "Race", f.editor)
	if err != nil {
		t.Fatal(err)
	}

	// The release row lock holds the pin until after the owner change, so the race does not depend on goroutine scheduling.
	locked, err := f.pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = locked.Rollback(t.Context()) }()
	if _, err := locked.Exec(t.Context(), `SELECT status FROM releases WHERE id = $1 FOR UPDATE`, release.ID); err != nil {
		t.Fatal(err)
	}
	pinned := make(chan error, 1)
	go func() {
		_, _, err := f.store.AddEntry(t.Context(), release.ID, entry.ID, author)
		pinned <- err
	}()
	waitForReleaseLockWaiter(t, f.pool, pinned)
	_, err = f.content.Save(t.Context(), entry.ID, content.Input{Type: entry.Type, Slug: entry.Slug, Lang: entry.Lang, Title: entry.Title, AuthorID: &otherAuthor}, f.editor, content.SaveOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := locked.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}

	if err := <-pinned; !errors.Is(err, content.ErrForbidden) {
		t.Fatalf("pin after losing the edit right error = %v, want forbidden", err)
	}
	var count int
	if err := f.pool.QueryRow(t.Context(), `SELECT count(*) FROM release_entries WHERE release_id = $1 AND entry_id = $2`, release.ID, entry.ID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("release entries after the refused pin = %d, want 0", count)
	}
}

func TestRemoveEntryChecksTheEditRightUnderTheEntryLock(t *testing.T) {
	f := newReleaseFixture(t)
	author := &auth.User{ID: testdb.User(t, f.pool, "author"), Role: auth.RoleAuthor}
	otherAuthor := testdb.User(t, f.pool, "author")
	entry, err := f.content.Create(t.Context(), content.Input{Type: "post", Slug: "remove-race-" + uuid.NewString()[:8], Lang: "en", Title: "Remove race"}, author)
	if err != nil {
		t.Fatal(err)
	}
	release, err := f.store.Create(t.Context(), "Race", f.editor)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.store.AddEntry(t.Context(), release.ID, entry.ID, f.editor); err != nil {
		t.Fatal(err)
	}

	reassigning, err := f.pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reassigning.Rollback(t.Context()) }()
	if _, err := reassigning.Exec(t.Context(), `UPDATE entries SET author_id = $2 WHERE id = $1`, entry.ID, otherAuthor); err != nil {
		t.Fatal(err)
	}
	removed := make(chan error, 1)
	go func() { removed <- f.store.RemoveEntry(t.Context(), release.ID, entry.ID, author) }()

	// The removal must wait for the reassignment's entry lock before reading the author.
	deadline := time.Now().Add(5 * time.Second)
	waiting := false
	for time.Now().Before(deadline) {
		select {
		case err := <-removed:
			t.Fatalf("remove finished while the reassignment held the entry lock: %v", err)
		default:
		}
		var count int
		if err := f.pool.QueryRow(t.Context(), `SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'
				AND query LIKE '%SELECT author_id, status FROM entries WHERE id = $1 FOR UPDATE%'`).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count > 0 {
			waiting = true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !waiting {
		t.Fatal("remove did not wait for the entry lock")
	}
	if err := reassigning.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}

	if err := <-removed; !errors.Is(err, content.ErrForbidden) {
		t.Fatalf("remove after losing the edit right error = %v, want forbidden", err)
	}
	var count int
	if err := f.pool.QueryRow(t.Context(), `SELECT count(*) FROM release_entries WHERE release_id = $1 AND entry_id = $2`, release.ID, entry.ID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("release entries after the refused removal = %d, want 1", count)
	}
}

func TestTermChangeAfterPinIsStale(t *testing.T) {
	f := newReleaseFixture(t)
	termStore := terms.NewStore(f.pool, f.notify)
	term, err := termStore.Create(t.Context(), terms.Input{Taxonomy: "tag", Lang: "en", Slug: "release-term-" + uuid.NewString()[:8], Name: "Release term"})
	if err != nil {
		t.Fatal(err)
	}
	entry := f.entry(t, "term-pin-"+uuid.NewString()[:8], "Term pinned")
	release, err := f.store.Create(t.Context(), "Terms", f.editor)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.store.AddEntry(t.Context(), release.ID, entry.ID, f.editor); err != nil {
		t.Fatal(err)
	}
	if err := termStore.SetEntryTerms(t.Context(), entry.ID, []uuid.UUID{term.ID}); err != nil {
		t.Fatal(err)
	}

	detail, err := f.store.Get(t.Context(), release.ID, f.editor)
	if err != nil {
		t.Fatal(err)
	}
	if !detail.Entries[0].ChangedSincePin {
		t.Fatalf("entry after a term change = %+v, want changed_since_pin true", detail.Entries[0])
	}
	if _, err := f.store.Publish(t.Context(), release.ID, nil, f.editor); !errors.Is(err, db.ErrConflict) {
		t.Fatalf("publish with terms changed since the pin error = %v, want conflict", err)
	}
	after, err := f.content.Get(t.Context(), entry.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Status != "draft" {
		t.Fatalf("entry status after the refused publish = %q, want draft", after.Status)
	}
}

// A rename or merge of a term changes redirects after it locks the term.
func TestReleaseLocksTheTermsItAddsBeforeTheRedirects(t *testing.T) {
	f := newReleaseFixture(t)
	term, err := terms.NewStore(f.pool, f.notify).Create(t.Context(), terms.Input{Taxonomy: "tag", Lang: "en", Slug: "added-" + uuid.NewString()[:8], Name: "Added"})
	if err != nil {
		t.Fatal(err)
	}
	// Entries go live in the order of their ids, which grow.
	moved, tagged := f.entry(t, "moved-"+uuid.NewString()[:8], "Moved"), f.entry(t, "tagged-"+uuid.NewString()[:8], "Tagged")
	release, err := f.store.Create(t.Context(), "Move and tag", f.editor)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range []content.Entry{moved, tagged} {
		if _, err := f.content.SetStatus(t.Context(), e.ID, "published"); err != nil {
			t.Fatal(err)
		}
		if _, err := f.pool.Exec(t.Context(), `INSERT INTO entry_drafts (entry_id, type, slug, lang, title, has_terms)
			SELECT id, type, slug || CASE WHEN id = $2 THEN '-new' ELSE '' END, lang, title, id <> $2 FROM entries WHERE id = $1`, e.ID, moved.ID); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.pool.Exec(t.Context(), `INSERT INTO entry_draft_terms (entry_id, term_id) VALUES ($1, $2)`, tagged.ID, term.ID); err != nil {
		t.Fatal(err)
	}
	for _, e := range []content.Entry{moved, tagged} {
		if _, _, err := f.store.AddEntry(t.Context(), release.ID, e.ID, f.editor); err != nil {
			t.Fatal(err)
		}
	}
	testdb.LocksInOrder(t, f.pool, func() error {
		_, err := f.store.Publish(context.WithoutCancel(t.Context()), release.ID, nil, f.editor)
		return err
	}, `SELECT 1 FROM terms WHERE id = $1 FOR UPDATE`, term.ID, `UPDATE redirects SET updated_at = now() WHERE term_id = $1`, term.ID)
	var added bool
	if err := f.pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM entry_terms WHERE entry_id = $1 AND term_id = $2)
		AND EXISTS (SELECT 1 FROM redirects WHERE entry_id = $3)`, tagged.ID, term.ID, moved.ID).Scan(&added); err != nil || !added {
		t.Errorf("the release added the term and the redirect: %v, err %v", added, err)
	}
}

func TestDeleteRechecksTheReleaseUnderItsLock(t *testing.T) {
	f := newReleaseFixture(t)
	release, err := f.store.Create(t.Context(), "Delete race", f.editor)
	if err != nil {
		t.Fatal(err)
	}

	// Keeping the publish write uncommitted forces Delete to reread the status after the commit.
	publishing, err := f.pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = publishing.Rollback(t.Context()) }()
	if _, err := publishing.Exec(t.Context(), `SELECT status FROM releases WHERE id = $1 FOR UPDATE`, release.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := publishing.Exec(t.Context(), `UPDATE releases SET status = 'published' WHERE id = $1`, release.ID); err != nil {
		t.Fatal(err)
	}
	deleted := make(chan error, 1)
	go func() {
		_, err := f.store.Delete(t.Context(), release.ID, f.editor)
		deleted <- err
	}()
	waitForReleaseLockWaiter(t, f.pool, deleted)
	if err := publishing.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}

	if err := <-deleted; !errors.Is(err, db.ErrConflict) {
		t.Fatalf("delete racing a committed publish error = %v, want conflict", err)
	}
	var exists bool
	if err := f.pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM releases WHERE id = $1)`, release.ID).Scan(&exists); err != nil {
		t.Fatal(err)
	}
	if !exists {
		t.Fatal("delete removed the release after it had published")
	}
}

func TestPublishReportsAnAddressConflictBeforeWriting(t *testing.T) {
	f := newReleaseFixture(t)
	suffix := uuid.NewString()[:8]
	oldSlug := "release-old-" + suffix
	newSlug := "release-new-" + suffix
	page, err := f.content.Create(t.Context(), content.Input{Type: "page", Slug: oldSlug, Lang: "en", Title: "Live page"}, f.editor)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.content.SetStatus(t.Context(), page.ID, "published"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.content.Save(t.Context(), page.ID, content.Input{Type: "page", Slug: newSlug, Lang: "en", Title: "Pinned page"}, f.editor, content.SaveOptions{}); err != nil {
		t.Fatal(err)
	}
	release, err := f.store.Create(t.Context(), "Conflict", f.editor)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.store.AddEntry(t.Context(), release.ID, page.ID, f.editor); err != nil {
		t.Fatal(err)
	}
	if _, err := f.content.Create(t.Context(), content.Input{Type: "page", Slug: newSlug, Lang: "en", Title: "Conflicting page"}, f.editor); err != nil {
		t.Fatal(err)
	}

	_, err = f.store.Publish(t.Context(), release.ID, nil, f.editor)
	var conflict content.PublishConflictError
	if !errors.As(err, &conflict) || !strings.Contains(err.Error(), "Live page") || !strings.Contains(err.Error(), "conflicts with existing content") {
		t.Fatalf("publish error = %v, want a conflict naming the page", err)
	}
	pageNow, getErr := f.content.Get(t.Context(), page.ID)
	if getErr != nil {
		t.Fatal(getErr)
	}
	if pageNow.Slug != oldSlug || pageNow.Title != "Live page" {
		t.Fatalf("page after refused publish = slug %q title %q, want unchanged", pageNow.Slug, pageNow.Title)
	}
}

// releaseWithBlocked returns a release holding two ready entries, both
// authored by the fixture editor; callers trash the second to block it.
func (f releaseFixture) releaseWithBlocked(t *testing.T, name string) (releases.Release, content.Entry, content.Entry) {
	t.Helper()
	suffix := uuid.NewString()[:8]
	ready := f.entry(t, name+"-ready-"+suffix, "Ready")
	blocked := f.entry(t, name+"-blocked-"+suffix, "Blocked")
	release, err := f.store.Create(t.Context(), name, f.editor)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range []content.Entry{ready, blocked} {
		if release, _, err = f.store.AddEntry(t.Context(), release.ID, e.ID, f.editor); err != nil {
			t.Fatal(err)
		}
	}
	return release, ready, blocked
}

func (f releaseFixture) trash(t *testing.T, id uuid.UUID) {
	t.Helper()
	if _, err := f.content.SetStatus(t.Context(), id, "trash"); err != nil {
		t.Fatal(err)
	}
}

func (f releaseFixture) makeDue(t *testing.T, id uuid.UUID) {
	t.Helper()
	if _, err := f.store.Schedule(t.Context(), id, time.Now().Add(time.Minute), nil, f.editor); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(t.Context(), `UPDATE releases SET publish_at = now() - interval '1 second' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
}

func (f releaseFixture) requireEntryStatus(t *testing.T, id uuid.UUID, want string) {
	t.Helper()
	entry, err := f.content.Get(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if entry.Status != want {
		t.Fatalf("entry %s status = %q, want %q", id, entry.Status, want)
	}
}

func TestSkipFailedIsOnlyForAFailedRelease(t *testing.T) {
	for _, scheduled := range []bool{false, true} {
		name := "open"
		if scheduled {
			name = "scheduled"
		}
		t.Run(name, func(t *testing.T) {
			f := newReleaseFixture(t)
			release, ready, blocked := f.releaseWithBlocked(t, "skip-"+name)
			if scheduled {
				if _, err := f.store.Schedule(t.Context(), release.ID, time.Now().Add(time.Hour), nil, f.editor); err != nil {
					t.Fatal(err)
				}
			}
			f.trash(t, blocked.ID)
			f.notify.Reset()

			if _, _, err := f.store.PublishAvailable(t.Context(), release.ID, nil, f.editor); !errors.Is(err, db.ErrConflict) {
				t.Fatalf("skip-failed publish of %s release error = %v, want conflict", name, err)
			}
			f.requireEntryStatus(t, ready.ID, "draft")
			got, err := f.store.Get(t.Context(), release.ID, f.editor)
			if err != nil {
				t.Fatal(err)
			}
			if got.Status != name {
				t.Fatalf("release status = %q, want %q", got.Status, name)
			}
			if calls := len(f.notify.Calls()); calls != 0 {
				t.Fatalf("deploys queued = %d, want 0", calls)
			}
		})
	}
}

func TestSkipFailedChecksPermissionForEveryPinBeforeSkipping(t *testing.T) {
	f := newReleaseFixture(t)
	author := &auth.User{ID: testdb.User(t, f.pool, "author"), Role: auth.RoleAuthor}
	suffix := uuid.NewString()[:8]
	own, err := f.content.Create(t.Context(), content.Input{Type: "post", Slug: "perm-own-" + suffix, Lang: "en", Title: "Own"}, author)
	if err != nil {
		t.Fatal(err)
	}
	others := f.entry(t, "perm-other-"+suffix, "Someone else's")
	release, err := f.store.Create(t.Context(), "Perm", f.editor)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range []content.Entry{own, others} {
		if _, _, err := f.store.AddEntry(t.Context(), release.ID, e.ID, f.editor); err != nil {
			t.Fatal(err)
		}
	}
	f.makeDue(t, release.ID)
	f.trash(t, others.ID)
	if err := f.store.PublishDue(t.Context()); err != nil {
		t.Fatal(err)
	}
	failed, err := f.store.Get(t.Context(), release.ID, f.editor)
	if err != nil {
		t.Fatal(err)
	}
	if failed.Status != "failed" {
		t.Fatalf("release status = %q, want failed", failed.Status)
	}
	f.notify.Reset()

	if _, _, err := f.store.PublishAvailable(t.Context(), release.ID, nil, author); !errors.Is(err, content.ErrForbidden) {
		t.Fatalf("author skip-failed publish error = %v, want forbidden", err)
	}
	f.requireEntryStatus(t, own.ID, "draft")
	f.requireEntryStatus(t, others.ID, "trash")
	after, err := f.store.Get(t.Context(), release.ID, f.editor)
	if err != nil {
		t.Fatal(err)
	}
	if after.Status != "failed" {
		t.Fatalf("release status = %q, want failed", after.Status)
	}
	if calls := len(f.notify.Calls()); calls != 0 {
		t.Fatalf("deploys queued = %d, want 0", calls)
	}
}

func TestRunAfterUnscheduleIsANoOp(t *testing.T) {
	f := newReleaseFixture(t)
	release, ready, _ := f.releaseWithBlocked(t, "unsched")
	f.makeDue(t, release.ID)
	f.notify.Reset()
	// The due-ID query has already returned this release when the unschedule commits.
	if _, err := f.store.Unschedule(t.Context(), release.ID, f.editor); err != nil {
		t.Fatal(err)
	}
	if err := f.store.PublishScheduled(t.Context(), release.ID); err != nil {
		t.Fatalf("run after unschedule error = %v, want nil", err)
	}
	f.requireEntryStatus(t, ready.ID, "draft")
	got, err := f.store.Get(t.Context(), release.ID, f.editor)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "open" {
		t.Fatalf("release status = %q, want open", got.Status)
	}
	if calls := len(f.notify.Calls()); calls != 0 {
		t.Fatalf("deploys queued = %d, want 0", calls)
	}
}

func TestOverlappingScheduledRunsPublishOnce(t *testing.T) {
	f := newReleaseFixture(t)
	suffix := uuid.NewString()[:8]
	release, err := f.store.Create(t.Context(), "Overlap", f.editor)
	if err != nil {
		t.Fatal(err)
	}
	for i, title := range []string{"One", "Two"} {
		entry := f.entry(t, "overlap-"+suffix+"-"+string(rune('a'+i)), title)
		if _, _, err := f.store.AddEntry(t.Context(), release.ID, entry.ID, f.editor); err != nil {
			t.Fatal(err)
		}
	}
	f.makeDue(t, release.ID)
	f.notify.Reset()

	holder, err := f.pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holder.Rollback(context.WithoutCancel(t.Context())) }()
	if _, err := holder.Exec(t.Context(), `SELECT 1 FROM releases WHERE id = $1 FOR UPDATE`, release.ID); err != nil {
		t.Fatal(err)
	}
	// A worker that meets the held lock skips the release and publishes nothing.
	if err := f.store.PublishDue(t.Context()); err != nil {
		t.Fatal(err)
	}
	if calls := len(f.notify.Calls()); calls != 0 {
		t.Fatalf("deploys queued while the lock was held = %d, want 0", calls)
	}
	if err := holder.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}

	errs := make(chan error, 2)
	for range 2 {
		go func() { errs <- f.store.PublishDue(context.WithoutCancel(t.Context())) }()
	}
	for range 2 {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	if calls := len(f.notify.Calls()); calls != 1 {
		t.Fatalf("deploys queued = %d, want 1", calls)
	}
	got, err := f.store.Get(t.Context(), release.ID, f.editor)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "published" {
		t.Fatalf("release status = %q, want published", got.Status)
	}
	var newDrafts int
	if err := f.pool.QueryRow(t.Context(), `SELECT count(*) FROM entries WHERE slug LIKE $1 AND draft_id IS NOT NULL`, "overlap-"+suffix+"-%").Scan(&newDrafts); err != nil {
		t.Fatal(err)
	}
	if newDrafts != 2 {
		t.Errorf("entries with a new draft_id = %d, want both published ones", newDrafts)
	}
}

func TestCanPublishCoversEntriesTheCallerCannotSee(t *testing.T) {
	f := newReleaseFixture(t)
	author := &auth.User{ID: testdb.User(t, f.pool, "author"), Role: auth.RoleAuthor}
	suffix := uuid.NewString()[:8]
	own, err := f.content.Create(t.Context(), content.Input{Type: "post", Slug: "can-own-" + suffix, Lang: "en", Title: "Own"}, author)
	if err != nil {
		t.Fatal(err)
	}
	release, err := f.store.Create(t.Context(), "Mine", author)
	if err != nil {
		t.Fatal(err)
	}
	if release.CanPublish == nil || *release.CanPublish {
		t.Fatalf("empty release can_publish = %v, want false", release.CanPublish)
	}
	release, _, err = f.store.AddEntry(t.Context(), release.ID, own.ID, author)
	if err != nil {
		t.Fatal(err)
	}
	if release.CanPublish == nil || !*release.CanPublish {
		t.Fatalf("own entries only: can_publish = %v, want true", release.CanPublish)
	}

	others := f.entry(t, "can-other-"+suffix, "Someone else's")
	if _, _, err := f.store.AddEntry(t.Context(), release.ID, others.ID, f.editor); err != nil {
		t.Fatal(err)
	}
	release, err = f.store.Get(t.Context(), release.ID, author)
	if err != nil {
		t.Fatal(err)
	}
	if len(release.Entries) != 1 {
		t.Fatalf("author sees %d entries, want 1", len(release.Entries))
	}
	if release.CanPublish == nil || *release.CanPublish {
		t.Fatalf("with someone else's entry: can_publish = %v, want false", release.CanPublish)
	}
	if _, err := f.store.Schedule(t.Context(), release.ID, time.Now().Add(time.Hour), nil, author); !errors.Is(err, content.ErrForbidden) {
		t.Fatalf("author schedule error = %v, want forbidden", err)
	}
}

func TestReleaseCarriesCustomFields(t *testing.T) {
	f := newReleaseFixture(t)
	m, err := model.New(model.Type{Key: "event", Label: "Events", Singular: "event", Plural: "events", Icon: "box",
		ListColumns: []string{"title"}, Fields: []model.Field{model.Text("venue").Required()}})
	if err != nil {
		t.Fatal(err)
	}
	f.content.WithModel(m)
	in := content.Input{Type: "event", Slug: "in-a-release", Lang: "en", Title: "Meetup", Fields: json.RawMessage(`{"venue":"Hall"}`)}
	entry, err := f.content.Create(t.Context(), in, f.editor)
	if err != nil {
		t.Fatal(err)
	}
	release, err := f.store.Create(t.Context(), "Fields", f.editor)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.store.AddEntry(t.Context(), release.ID, entry.ID, f.editor); err != nil {
		t.Fatal(err)
	}
	in.Fields = json.RawMessage(`{"venue":"Barn"}`)
	if _, err := f.content.Save(t.Context(), entry.ID, in, f.editor, content.SaveOptions{}); err != nil {
		t.Fatal(err)
	}
	c, err := f.store.Compare(t.Context(), release.ID, entry.ID, f.editor)
	if err != nil {
		t.Fatal(err)
	}
	if !c.FieldsChanged || c.TitleChanged || !strings.Contains(string(c.Pinned.Fields), "Hall") || !strings.Contains(string(c.Latest.Fields), "Barn") {
		t.Errorf("comparison = %+v, want only the fields changed, from Hall to Barn", c)
	}
	if _, err := f.store.Use(t.Context(), release.ID, entry.ID, "pinned", f.editor); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Publish(t.Context(), release.ID, nil, f.editor); err != nil {
		t.Fatal(err)
	}
	live, err := f.content.Get(t.Context(), entry.ID)
	if err != nil {
		t.Fatal(err)
	}
	if live.Status != "published" || !strings.Contains(string(live.Fields), "Hall") {
		t.Errorf("released entry = %s with %s, want published with the pinned venue", live.Status, live.Fields)
	}
}

func TestReleaseComparesAndPreviewsPinnedCommentsClosed(t *testing.T) {
	f := newReleaseFixture(t)
	entry := f.entry(t, "comments-pin-"+uuid.NewString()[:8], "Comments")
	release, err := f.store.Create(t.Context(), "Comments", f.editor)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.store.AddEntry(t.Context(), release.ID, entry.ID, f.editor); err != nil {
		t.Fatal(err)
	}
	closed := true
	in := content.Input{Type: entry.Type, Slug: entry.Slug, Lang: entry.Lang, Title: entry.Title, CommentsClosed: &closed}
	if _, err := f.content.Save(t.Context(), entry.ID, in, f.editor, content.SaveOptions{}); err != nil {
		t.Fatal(err)
	}

	c, err := f.store.Compare(t.Context(), release.ID, entry.ID, f.editor)
	if err != nil {
		t.Fatal(err)
	}
	if !c.CommentsClosedChanged || c.Pinned.CommentsClosed || !c.Latest.CommentsClosed {
		t.Errorf("comparison = %+v, want comments_closed changing from open in the pin to closed in the latest version", c)
	}
	preview, err := f.store.PreviewEntries(t.Context(), release.ID, f.editor)
	if err != nil || len(preview) != 1 {
		t.Fatalf("preview = %+v, %v, want the entry", preview, err)
	}
	if preview[0].CommentsClosed {
		t.Error("preview closes comments with the latest value, want the pin's open value")
	}

	if _, err := f.store.Use(t.Context(), release.ID, entry.ID, "latest", f.editor); err != nil {
		t.Fatal(err)
	}
	open := false
	in.CommentsClosed = &open
	if _, err := f.content.Save(t.Context(), entry.ID, in, f.editor, content.SaveOptions{}); err != nil {
		t.Fatal(err)
	}
	c, err = f.store.Compare(t.Context(), release.ID, entry.ID, f.editor)
	if err != nil {
		t.Fatal(err)
	}
	if !c.CommentsClosedChanged || !c.Pinned.CommentsClosed || c.Latest.CommentsClosed {
		t.Errorf("comparison after reopening = %+v, want comments_closed changing from closed in the pin to open in the latest version", c)
	}
	preview, err = f.store.PreviewEntries(t.Context(), release.ID, f.editor)
	if err != nil || len(preview) != 1 {
		t.Fatalf("preview after reopening = %+v, %v, want the entry", preview, err)
	}
	if !preview[0].CommentsClosed {
		t.Error("preview reopens comments with the latest value, want the pin's closed value")
	}
}

func TestReleaseCompareReportsTheLiveCommentState(t *testing.T) {
	f := newReleaseFixture(t)
	entry := f.entry(t, "live-comments-"+uuid.NewString()[:8], "Live comments")
	if _, err := f.content.SetStatus(t.Context(), entry.ID, "published"); err != nil {
		t.Fatal(err)
	}
	release, err := f.store.Create(t.Context(), "Live comments", f.editor)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.store.AddEntry(t.Context(), release.ID, entry.ID, f.editor); err != nil {
		t.Fatal(err)
	}
	closed := true
	in := content.Input{Type: entry.Type, Slug: entry.Slug, Lang: entry.Lang, Title: entry.Title, CommentsClosed: &closed}
	if _, err := f.content.Save(t.Context(), entry.ID, in, f.editor, content.SaveOptions{}); err != nil {
		t.Fatal(err)
	}

	c, err := f.store.Compare(t.Context(), release.ID, entry.ID, f.editor)
	if err != nil {
		t.Fatal(err)
	}
	if c.LiveCommentsClosed {
		t.Errorf("live comments_closed = true, want false: the close is only in the draft")
	}
	if _, err := f.store.Use(t.Context(), release.ID, entry.ID, "latest", f.editor); err != nil {
		t.Fatal(err)
	}
	c, err = f.store.Compare(t.Context(), release.ID, entry.ID, f.editor)
	if err != nil {
		t.Fatal(err)
	}
	if c.CommentsClosedChanged {
		t.Errorf("comments_closed_changed = true, want false: the closed pin and draft agree")
	}
	if c.LiveCommentsClosed {
		t.Errorf("live comments_closed after repinning = true, want false: the live entry is still open")
	}

	closedLive := f.entry(t, "live-closed-"+uuid.NewString()[:8], "Live closed")
	in = content.Input{Type: closedLive.Type, Slug: closedLive.Slug, Lang: closedLive.Lang, Title: closedLive.Title, CommentsClosed: &closed}
	if _, err := f.content.Save(t.Context(), closedLive.ID, in, f.editor, content.SaveOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.content.SetStatus(t.Context(), closedLive.ID, "published"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.store.AddEntry(t.Context(), release.ID, closedLive.ID, f.editor); err != nil {
		t.Fatal(err)
	}
	open := false
	in.CommentsClosed = &open
	if _, err := f.content.Save(t.Context(), closedLive.ID, in, f.editor, content.SaveOptions{}); err != nil {
		t.Fatal(err)
	}
	c, err = f.store.Compare(t.Context(), release.ID, closedLive.ID, f.editor)
	if err != nil {
		t.Fatal(err)
	}
	if !c.LiveCommentsClosed {
		t.Error("live comments_closed for a closed live entry = false, want true")
	}
}

func TestReleaseListsPinThatClosesLiveComments(t *testing.T) {
	f := newReleaseFixture(t)
	entry := f.entry(t, "closes-comments-"+uuid.NewString()[:8], "Closes comments")
	if _, err := f.content.SetStatus(t.Context(), entry.ID, "published"); err != nil {
		t.Fatal(err)
	}
	closed := true
	in := content.Input{Type: entry.Type, Slug: entry.Slug, Lang: entry.Lang, Title: entry.Title, CommentsClosed: &closed}
	if _, err := f.content.Save(t.Context(), entry.ID, in, f.editor, content.SaveOptions{}); err != nil {
		t.Fatal(err)
	}
	release, err := f.store.Create(t.Context(), "Closes comments", f.editor)
	if err != nil {
		t.Fatal(err)
	}
	release, _, err = f.store.AddEntry(t.Context(), release.ID, entry.ID, f.editor)
	if err != nil {
		t.Fatal(err)
	}
	if len(release.Entries) != 1 {
		t.Fatalf("release entries = %+v, want the one entry", release.Entries)
	}
	if release.Entries[0].ChangedSincePin {
		t.Error("changed_since_pin = true, want false: the pin is the latest draft")
	}
	if !release.Entries[0].ClosesComments {
		t.Error("closes_comments = false, want true: publishing the unchanged pin closes live comments")
	}
	if _, err := f.store.Publish(t.Context(), release.ID, nil, f.editor); err != nil {
		t.Fatal(err)
	}
	release, err = f.store.Get(t.Context(), release.ID, f.editor)
	if err != nil {
		t.Fatal(err)
	}
	if release.Entries[0].ClosesComments {
		t.Error("closes_comments after publishing = true, want false: live comments are already closed")
	}
	open := false
	in.CommentsClosed = &open
	if _, err := f.content.Save(t.Context(), entry.ID, in, f.editor, content.SaveOptions{}); err != nil {
		t.Fatal(err)
	}
	reopening, err := f.store.Create(t.Context(), "Reopen comments", f.editor)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.store.AddEntry(t.Context(), reopening.ID, entry.ID, f.editor); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Publish(t.Context(), reopening.ID, nil, f.editor); err != nil {
		t.Fatal(err)
	}
	release, err = f.store.Get(t.Context(), release.ID, f.editor)
	if err != nil {
		t.Fatal(err)
	}
	if release.Entries[0].ClosesComments {
		t.Error("closes_comments after a later release reopened live comments = true, want false: a published release cannot publish again")
	}
}

func TestReleasePinLeavesHiddenValuesOfAnotherTypeBehind(t *testing.T) {
	f := newReleaseFixture(t)
	declare := func(key string, fields ...model.Field) model.Type {
		return model.Type{Key: key, Label: key, Singular: key, Plural: key + "s", Icon: "box", ListColumns: []string{"title"}, Fields: fields}
	}
	m, err := model.New(declare("event", model.Text("venue").Searchable(), model.Text("tier").Searchable().AdminOnly()), declare("talk", model.Text("venue"), model.Text("tier")))
	if err != nil {
		t.Fatal(err)
	}
	f.content.WithModel(m)
	in := content.Input{Type: "event", Slug: "pinned-event", Lang: "en", Title: "Meetup", Fields: json.RawMessage(`{"venue":"Hall","tier":"goldsecret"}`)}
	entry, err := f.content.Create(t.Context(), in, f.editor)
	if err != nil {
		t.Fatal(err)
	}
	release, err := f.store.Create(t.Context(), "Types", f.editor)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.store.AddEntry(t.Context(), release.ID, entry.ID, f.editor); err != nil {
		t.Fatal(err)
	}
	// The cleared tier leaves the pin as the only place that has it.
	in.Type, in.Fields = "talk", json.RawMessage(`{"venue":"Barn","tier":null}`)
	if _, err := f.content.Save(t.Context(), entry.ID, in, f.editor, content.SaveOptions{}); err != nil {
		t.Fatal(err)
	}
	// The pin is still an event, whose tier only readers of entries see.
	c, err := f.store.Compare(t.Context(), release.ID, entry.ID, f.editor)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(c.Pinned.Fields); !strings.Contains(got, "Hall") || !strings.Contains(got, "goldsecret") || !c.FieldsChanged {
		t.Errorf("compared pin = %s, changed %t, want the pinned event's fields", got, c.FieldsChanged)
	}
	if _, err := f.store.Use(t.Context(), release.ID, entry.ID, "pinned", f.editor); err != nil {
		t.Fatal(err)
	}

	// The preview and the published entry are the pinned event, which hides it.
	preview, err := f.store.PreviewEntries(t.Context(), release.ID, f.editor)
	if err != nil || len(preview) != 1 {
		t.Fatalf("preview = %+v, %v, want the entry", preview, err)
	}
	if got := preview[0]; got.Type != "event" || !strings.Contains(string(got.Fields), "Hall") {
		t.Errorf("previewed pin = %s %s, want the pinned event", got.Type, got.Fields)
	}
	if _, err := f.store.Publish(t.Context(), release.ID, nil, f.editor); err != nil {
		t.Fatal(err)
	}
	live, err := f.content.Get(t.Context(), entry.ID)
	if err != nil {
		t.Fatal(err)
	}
	if live.Status != "published" || live.Type != "event" || !strings.Contains(string(live.Fields), "Hall") {
		t.Errorf("released entry = %s %s %s, want the pinned event, published", live.Status, live.Type, live.Fields)
	}
	var public string
	if err := f.pool.QueryRow(t.Context(), `SELECT fields_text FROM entries WHERE id = $1`, entry.ID).Scan(&public); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(public, "Hall") || strings.Contains(public, "goldsecret") {
		t.Errorf("public search text = %q, want the venue without the hidden tier", public)
	}
}

func TestReleaseKeepsSharedEditWhenTheSourceChanges(t *testing.T) {
	f := newReleaseFixture(t)
	m, err := model.New(model.Type{Key: "event", Label: "Events", Singular: "event", Plural: "events", Icon: "box",
		ListColumns: []string{"title"}, Fields: []model.Field{model.Text("room").NotTranslatable()}})
	if err != nil {
		t.Fatal(err)
	}
	f.content.WithModel(m)
	if _, err := f.pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix) VALUES ('de', 'de') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	in := content.Input{Type: "event", Slug: "treffen", Lang: "de", Title: "Treffen", Fields: json.RawMessage(`{"room":"A"}`)}
	entry, err := f.content.Create(t.Context(), in, f.editor)
	if err != nil {
		t.Fatal(err)
	}
	if entry, err = f.content.SetStatus(t.Context(), entry.ID, "published"); err != nil {
		t.Fatal(err)
	}
	in.Fields = json.RawMessage(`{"room":"B"}`)
	if _, err := f.content.Save(t.Context(), entry.ID, in, f.editor, content.SaveOptions{}); err != nil {
		t.Fatal(err)
	}
	release, err := f.store.Create(t.Context(), "Shared", f.editor)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.store.AddEntry(t.Context(), release.ID, entry.ID, f.editor); err != nil {
		t.Fatal(err)
	}
	english := content.Input{Type: "event", Slug: "meeting", Lang: "en", Title: "Meeting", TranslationGroup: &entry.TranslationGroup}
	if _, err := f.content.Create(t.Context(), english, f.editor); err != nil {
		t.Fatal(err)
	}
	_, err = f.store.Publish(t.Context(), release.ID, nil, f.editor)
	var conflict content.PublishConflictError
	if !errors.As(err, &conflict) || len(conflict.Blockers) != 1 || !strings.Contains(conflict.Blockers[0].Reason, "Room is pinned with a value that would not go live") {
		t.Errorf("publish = %v %+v, want the release refused naming the field", err, conflict.Blockers)
	}
}

// A link has to hold once the whole release is live, whichever pin comes first.
func TestReleaseChecksLinksAgainstItsOwnTypeChanges(t *testing.T) {
	for _, targetFirst := range []bool{true, false} {
		t.Run(fmt.Sprintf("target first %t", targetFirst), func(t *testing.T) {
			f := newReleaseFixture(t)
			declare := func(key string, fields ...model.Field) model.Type {
				return model.Type{Key: key, Label: key, Singular: key, Plural: key + "s", Icon: "box", ListColumns: []string{"title"}, Fields: fields}
			}
			m, err := model.New(declare("post"), declare("person"), declare("event", model.Reference("speaker", "person")))
			if err != nil {
				t.Fatal(err)
			}
			f.content.WithModel(m)
			create := func(in content.Input) content.Entry {
				t.Helper()
				e, err := f.content.Create(t.Context(), in, f.editor)
				if err != nil {
					t.Fatal(err)
				}
				return e
			}
			person := content.Input{Type: "person", Slug: "ada", Lang: "en", Title: "Ada"}
			event := content.Input{Type: "event", Slug: "meetup", Lang: "en", Title: "Meetup"}
			// Pins are applied in the order of the entries' ids, which is the order
			// they were created in.
			var target, link content.Entry
			if targetFirst {
				target, link = create(person), create(event)
			} else {
				link, target = create(event), create(person)
			}
			event.Fields = json.RawMessage(`{"speaker":"` + target.ID.String() + `"}`)
			if link, err = f.content.Save(t.Context(), link.ID, event, f.editor, content.SaveOptions{}); err != nil {
				t.Fatal(err)
			}
			if target, err = f.content.SetStatus(t.Context(), target.ID, "published"); err != nil {
				t.Fatal(err)
			}
			person.Type = "post"
			if _, err := f.content.Save(t.Context(), target.ID, person, f.editor, content.SaveOptions{}); err != nil {
				t.Fatal(err)
			}
			release, err := f.store.Create(t.Context(), "Types", f.editor)
			if err != nil {
				t.Fatal(err)
			}
			for _, id := range []uuid.UUID{link.ID, target.ID} {
				if _, _, err := f.store.AddEntry(t.Context(), release.ID, id, f.editor); err != nil {
					t.Fatal(err)
				}
			}
			_, err = f.store.Publish(t.Context(), release.ID, nil, f.editor)
			var conflict content.PublishConflictError
			if !errors.As(err, &conflict) || len(conflict.Blockers) != 1 || conflict.Blockers[0].EntryID != link.ID ||
				!strings.Contains(conflict.Blockers[0].Reason, "must link to an existing person") {
				t.Errorf("publish = %v, want the event refused for its link", err)
			}
		})
	}
}

// Two pins can hold one unique value once their working drafts have moved on.
// Only one of them can go live.
func TestReleaseRefusesOneUniqueValueInTwoPins(t *testing.T) {
	f := newReleaseFixture(t)
	m, err := model.New(model.Type{Key: "event", Label: "Events", Singular: "event", Plural: "events", Icon: "box",
		ListColumns: []string{"title"}, Fields: []model.Field{model.Text("code").Unique()}})
	if err != nil {
		t.Fatal(err)
	}
	f.content.WithModel(m)
	release, err := f.store.Create(t.Context(), "Codes", f.editor)
	if err != nil {
		t.Fatal(err)
	}
	for _, slug := range []string{"first", "second"} {
		in := content.Input{Type: "event", Slug: slug, Lang: "en", Title: slug}
		e, err := f.content.Create(t.Context(), in, f.editor)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.content.SetStatus(t.Context(), e.ID, "published"); err != nil {
			t.Fatal(err)
		}
		save := func(code string) {
			t.Helper()
			in.Fields = json.RawMessage(`{"code":"` + code + `"}`)
			if _, err := f.content.Save(t.Context(), e.ID, in, f.editor, content.SaveOptions{}); err != nil {
				t.Fatal(err)
			}
		}
		save("same")
		if _, _, err := f.store.AddEntry(t.Context(), release.ID, e.ID, f.editor); err != nil {
			t.Fatal(err)
		}
		save("later-" + slug)
		if _, err := f.store.Use(t.Context(), release.ID, e.ID, "pinned", f.editor); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = f.store.Publish(t.Context(), release.ID, nil, f.editor); err == nil || !strings.Contains(err.Error(), "Code is already used") {
		t.Errorf("publish = %v, want the second pin refused for its code", err)
	}
}

// Publishing the source of a shared field changes its translations, before or
// after their own pins are applied. A pin has to go live as it is, so the
// release goes through only when its pins agree.
func TestReleaseComparesSharedFieldsWithWhatItWrites(t *testing.T) {
	type pair struct {
		releaseFixture
		release         releases.Release
		english, german content.Entry
	}
	setup := func(t *testing.T, sourceFirst, agree bool) pair {
		t.Helper()
		f := newReleaseFixture(t)
		m, err := model.New(model.Type{Key: "event", Label: "Events", Singular: "event", Plural: "events", Icon: "box",
			ListColumns: []string{"title"}, Fields: []model.Field{model.Text("room").NotTranslatable()}})
		if err != nil {
			t.Fatal(err)
		}
		f.content.WithModel(m)
		if _, err := f.pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix) VALUES ('de', 'de') ON CONFLICT (code) DO NOTHING`); err != nil {
			t.Fatal(err)
		}
		inputs := map[string]content.Input{
			"en": {Type: "event", Slug: "meeting", Lang: "en", Title: "Meeting", Fields: json.RawMessage(`{"room":"A"}`)},
			"de": {Type: "event", Slug: "treffen", Lang: "de", Title: "Treffen", Fields: json.RawMessage(`{"room":"A"}`)},
		}
		live := map[string]content.Entry{}
		create := func(lang string, group *uuid.UUID) {
			t.Helper()
			in := inputs[lang]
			in.TranslationGroup = group
			e, err := f.content.Create(t.Context(), in, f.editor)
			if err != nil {
				t.Fatal(err)
			}
			if live[lang], err = f.content.SetStatus(t.Context(), e.ID, "published"); err != nil {
				t.Fatal(err)
			}
		}
		save := func(lang, title, room string) {
			t.Helper()
			in := inputs[lang]
			in.Title, in.Fields = title, json.RawMessage(`{"room":"`+room+`"}`)
			if _, err := f.content.Save(t.Context(), live[lang].ID, in, f.editor, content.SaveOptions{}); err != nil {
				t.Fatal(err)
			}
		}
		// Pins are applied in the order the entries were created in.
		order := []string{"en", "de"}
		if !sourceFirst {
			order = []string{"de", "en"}
		}
		create(order[0], nil)
		if agree {
			// Without an English entry the German one is the source, so its draft
			// can take a value of its own.
			save("de", "Neu", "B")
		}
		group := live[order[0]].TranslationGroup
		create(order[1], &group)
		if !agree {
			save("de", "Neu", "A")
		}
		save("en", "New", "B")
		release, err := f.store.Create(t.Context(), "Shared", f.editor)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range live {
			if _, _, err := f.store.AddEntry(t.Context(), release.ID, e.ID, f.editor); err != nil {
				t.Fatal(err)
			}
		}
		return pair{f, release, live["en"], live["de"]}
	}
	wantLive := func(t *testing.T, f pair, id uuid.UUID, title, room string) {
		t.Helper()
		e, err := f.content.Get(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		if e.Title != title || !strings.Contains(string(e.Fields), `"`+room+`"`) {
			t.Errorf("live %s entry = %q %s, want %q in room %s", e.Lang, e.Title, e.Fields, title, room)
		}
	}
	const reason = "Room is pinned with a value that would not go live"
	for _, sourceFirst := range []bool{true, false} {
		t.Run(fmt.Sprintf("another value, source first %t", sourceFirst), func(t *testing.T) {
			f := setup(t, sourceFirst, false)
			f.notify.Reset()
			_, err := f.store.Publish(t.Context(), f.release.ID, nil, f.editor)
			var conflict content.PublishConflictError
			if !errors.As(err, &conflict) || len(conflict.Blockers) != 1 || conflict.Blockers[0].EntryID != f.german.ID ||
				!strings.Contains(conflict.Blockers[0].Reason, reason) {
				t.Errorf("publish = %v, want the German pin refused for its room", err)
			}
			wantLive(t, f, f.english.ID, "Meeting", "A")
			wantLive(t, f, f.german.ID, "Treffen", "A")
			if calls := len(f.notify.Calls()); calls != 0 {
				t.Errorf("deploys queued = %d, want none", calls)
			}
		})
	}
	t.Run("the refused pin is skipped", func(t *testing.T) {
		f := setup(t, true, false)
		f.makeDue(t, f.release.ID)
		if err := f.store.PublishDue(t.Context()); err != nil {
			t.Fatal(err)
		}
		failed, err := f.store.Get(t.Context(), f.release.ID, f.editor)
		if err != nil || failed.Status != "failed" {
			t.Fatalf("scheduled release = %s, %v, want it failed", failed.Status, err)
		}
		f.notify.Reset()
		_, skipped, err := f.store.PublishAvailable(t.Context(), f.release.ID, nil, f.editor)
		if err != nil || len(skipped) != 1 || skipped[0].EntryID != f.german.ID || !strings.Contains(skipped[0].Reason, reason) {
			t.Fatalf("publish what can go = %+v, %v, want the German pin skipped", skipped, err)
		}
		wantLive(t, f, f.english.ID, "New", "B")
		wantLive(t, f, f.german.ID, "Treffen", "B")
		if calls := len(f.notify.Calls()); calls != 1 {
			t.Errorf("deploys queued = %d, want 1", calls)
		}
	})
	t.Run("the pins agree", func(t *testing.T) {
		f := setup(t, false, true)
		events := entryEvents{}
		f.content.WithEntryEvents(events)
		if _, err := f.store.Publish(t.Context(), f.release.ID, nil, f.editor); err != nil {
			t.Fatal(err)
		}
		wantLive(t, f, f.english.ID, "New", "B")
		wantLive(t, f, f.german.ID, "Neu", "B")
		for _, id := range []uuid.UUID{f.english.ID, f.german.ID} {
			if got := events[id]; len(got) != 1 || !strings.Contains(string(got[0].StoredFields()), `"B"`) {
				t.Errorf("entry %s has %d events, want one with room B", id, len(got))
			}
		}
	})
}

// Neither of two translations that change type has the new one before the
// release. The default language is the source of the shared fields all the same,
// and the pin that is refused is the other one.
func TestReleaseOfTwoTypeChangesDoesNotDependOnTheOrder(t *testing.T) {
	for _, tc := range []struct {
		order        [2]string
		german, want string
	}{
		{[2]string{"en", "de"}, `{}`, "Room is pinned with a value that would not go live"},
		{[2]string{"de", "en"}, `{}`, "Room is pinned with a value that would not go live"},
		{[2]string{"en", "de"}, `{"room":"B"}`, ""},
		{[2]string{"de", "en"}, `{"room":"B"}`, ""},
	} {
		t.Run(tc.order[0]+" first, German fields "+tc.german, func(t *testing.T) {
			f := newReleaseFixture(t)
			declare := func(key string, fields ...model.Field) model.Type {
				return model.Type{Key: key, Label: key, Singular: key, Plural: key + "s", Icon: "box", ListColumns: []string{"title"}, Fields: fields}
			}
			m, err := model.New(declare("post"), declare("event", model.Text("room").NotTranslatable()))
			if err != nil {
				t.Fatal(err)
			}
			f.content.WithModel(m)
			if _, err := f.pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix) VALUES ('de', 'de') ON CONFLICT (code) DO NOTHING`); err != nil {
				t.Fatal(err)
			}
			release, err := f.store.Create(t.Context(), "Types", f.editor)
			if err != nil {
				t.Fatal(err)
			}
			var group *uuid.UUID
			live := map[string]uuid.UUID{}
			for _, lang := range tc.order {
				e, err := f.content.Create(t.Context(), content.Input{Type: "post", Slug: "meeting", Lang: lang, Title: lang, TranslationGroup: group}, f.editor)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := f.content.SetStatus(t.Context(), e.ID, "published"); err != nil {
					t.Fatal(err)
				}
				group, live[lang] = &e.TranslationGroup, e.ID
			}
			for lang, fields := range map[string]string{"en": `{"room":"B"}`, "de": tc.german} {
				in := content.Input{Type: "event", Slug: "meeting", Lang: lang, Title: lang, Fields: json.RawMessage(fields)}
				if _, err := f.content.Save(t.Context(), live[lang], in, f.editor, content.SaveOptions{}); err != nil {
					t.Fatal(err)
				}
				if _, _, err := f.store.AddEntry(t.Context(), release.ID, live[lang], f.editor); err != nil {
					t.Fatal(err)
				}
			}
			_, err = f.store.Publish(t.Context(), release.ID, nil, f.editor)
			if got := fmt.Sprint(err); tc.want == "" && err != nil || !strings.Contains(got, tc.want) {
				t.Errorf("publish = %s, want %q", got, tc.want)
			}
			var conflict content.PublishConflictError
			if errors.As(err, &conflict) && (len(conflict.Blockers) != 1 || conflict.Blockers[0].EntryID != live["de"]) {
				t.Errorf("refused = %+v, want the German entry %s", conflict.Blockers, live["de"])
			}
		})
	}
}
