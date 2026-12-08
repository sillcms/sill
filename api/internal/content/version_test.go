package content_test

import (
	"errors"
	"sync"
	"testing"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/testdb"
)

func TestConcurrentSavesAtSameVersionOneWins(t *testing.T) {
	pool := testdb.Open(t)
	store := content.NewStore(pool, &testdb.Notifier{})
	editor := &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}
	in := validInput("concurrent-save", "en")
	entry, err := store.Create(t.Context(), in, editor)
	if err != nil {
		t.Fatal(err)
	}

	titles := []string{"First tab", "Second tab"}
	errs := make([]error, len(titles))
	var wg sync.WaitGroup
	for i, title := range titles {
		wg.Go(func() {
			edit := in
			edit.Title = title
			_, errs[i] = store.Save(t.Context(), entry.ID, edit, editor, content.SaveOptions{IfVersion: entry.Version})
		})
	}
	wg.Wait()

	won, stale := 0, 0
	for _, err := range errs {
		var sv content.StaleVersionError
		switch {
		case err == nil:
			won++
		case errors.As(err, &sv) && sv.Current == entry.Version+1:
			stale++
		default:
			t.Fatalf("unexpected save error: %v", err)
		}
	}
	if won != 1 || stale != 1 {
		t.Fatalf("won %d stale %d, want exactly one of each", won, stale)
	}
	got, err := store.Get(t.Context(), entry.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Version != entry.Version+1 {
		t.Fatalf("version = %d, want %d", got.Version, entry.Version+1)
	}
}

func TestStaleSaveChangesNothing(t *testing.T) {
	pool := testdb.Open(t)
	store := content.NewStore(pool, &testdb.Notifier{})
	editor := &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}
	in := validInput("stale-save", "en")
	entry, err := store.Create(t.Context(), in, editor)
	if err != nil {
		t.Fatal(err)
	}
	first := in
	first.Title = "First"
	if _, err := store.Save(t.Context(), entry.ID, first, editor, content.SaveOptions{IfVersion: 1}); err != nil {
		t.Fatal(err)
	}
	stale := in
	stale.Title = "Stale"
	_, err = store.Save(t.Context(), entry.ID, stale, editor, content.SaveOptions{IfVersion: 1})
	if sv, ok := errors.AsType[content.StaleVersionError](err); !ok || sv.Current != 2 {
		t.Fatalf("stale save error = %v, want StaleVersionError at 2", err)
	}
	got, err := store.Get(t.Context(), entry.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "First" || got.Version != 2 {
		t.Fatalf("after stale save: title %q version %d, want First at 2", got.Title, got.Version)
	}
	revisions, err := store.ListRevisions(t.Context(), entry.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(revisions) != 1 {
		t.Fatalf("revisions = %d, want 1 (stale save must not add one)", len(revisions))
	}
}

func TestAutosaveKeepsPublishStateAndWritesNoRevision(t *testing.T) {
	pool := testdb.Open(t)
	store := content.NewStore(pool, &testdb.Notifier{})
	editor := &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}
	in := validInput("autosave-published", "en")
	entry, err := store.Create(t.Context(), in, editor)
	if err != nil {
		t.Fatal(err)
	}
	published, err := store.SetStatus(t.Context(), entry.ID, "published")
	if err != nil {
		t.Fatal(err)
	}
	if published.Version != 2 {
		t.Fatalf("status change version = %d, want 2", published.Version)
	}
	edit := in
	edit.Title = "Autosaved"
	saved, err := store.Save(t.Context(), entry.ID, edit, editor, content.SaveOptions{IfVersion: 2, Autosave: true})
	if err != nil {
		t.Fatal(err)
	}
	if saved.Version != 3 || saved.Status != "published" || saved.PublishedAt == nil ||
		!saved.PublishedAt.Equal(*published.PublishedAt) {
		t.Fatalf("autosave result = version %d status %q published_at %v, want 3 published %v",
			saved.Version, saved.Status, saved.PublishedAt, published.PublishedAt)
	}
	revisions, err := store.ListRevisions(t.Context(), entry.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(revisions) != 0 {
		t.Fatalf("autosave wrote %d revisions, want 0", len(revisions))
	}
}
