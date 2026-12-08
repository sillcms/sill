package content_test

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/testdb"
)

type callNotifier struct{ calls [][]string }

func (n *callNotifier) PublicContentChangedTx(_ context.Context, _ pgx.Tx, tags []string) error {
	n.calls = append(n.calls, append([]string(nil), tags...))
	return nil
}

func publishedEntry(t *testing.T, store *content.Store, editor *auth.User, slug string) (content.Entry, content.Input) {
	t.Helper()
	in := validInput(slug, "en")
	e, err := store.Create(t.Context(), in, editor)
	if err != nil {
		t.Fatal(err)
	}
	e, err = store.SetStatus(t.Context(), e.ID, "published")
	if err != nil {
		t.Fatal(err)
	}
	return e, in
}

func TestPublishedSaveGoesToDraftAndPublishNotifiesOnce(t *testing.T) {
	pool := testdb.Open(t)
	notify := &callNotifier{}
	store := content.NewStore(pool, notify)
	editor := &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}
	live, in := publishedEntry(t, store, editor, "draft-notify")
	notify.calls = nil

	edit := in
	edit.Title = "Pending title"
	saved, err := store.Save(t.Context(), live.ID, edit, editor, content.SaveOptions{IfVersion: live.Version})
	if err != nil {
		t.Fatal(err)
	}
	if len(notify.calls) != 0 {
		t.Fatalf("draft save notified %v, want nothing", notify.calls)
	}
	row, err := store.Get(t.Context(), live.ID)
	if err != nil {
		t.Fatal(err)
	}
	if row.Title != "Hello" || !row.UpdatedAt.Equal(live.UpdatedAt) || row.Version != live.Version+1 {
		t.Fatalf("entries row after draft save = title %q updated_at %v version %d, want live title, same updated_at, version %d",
			row.Title, row.UpdatedAt, row.Version, live.Version+1)
	}
	if _, _, _, err := store.GetPublished(t.Context(), "post", "en", "draft-notify"); err != nil {
		t.Fatalf("published read after draft save: %v", err)
	}

	if _, err := store.PublishDraft(t.Context(), live.ID, live.Version, editor); err == nil {
		t.Fatal("publish with a stale version succeeded")
	}
	published, err := store.PublishDraft(t.Context(), live.ID, saved.Version, editor)
	if err != nil {
		t.Fatal(err)
	}
	if published.Title != "Pending title" || published.HasDraft || published.Version != saved.Version+1 {
		t.Fatalf("published draft = %+v", published)
	}
	if len(notify.calls) != 1 || !contains(notify.calls[0], "entry:"+live.ID.String()) || !contains(notify.calls[0], "list:post:en") {
		t.Fatalf("publish draft notified %v, want once with the entry and list tags", notify.calls)
	}
	public, _, _, err := store.GetPublished(t.Context(), "post", "en", "draft-notify")
	if err != nil || public.Title != "Pending title" {
		t.Fatalf("public after publish = %q %v", public.Title, err)
	}
	revisions, err := store.ListRevisions(t.Context(), live.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(revisions) != 2 || revisions[0].Title != "Hello" {
		t.Fatalf("revisions = %+v, want the draft save and the replaced live content", revisions)
	}
	if _, err := store.PublishDraft(t.Context(), live.ID, published.Version, editor); !errors.Is(err, content.ErrNoDraft) {
		t.Fatalf("publish with no draft = %v, want ErrNoDraft", err)
	}
}

func TestAutosaveOnWorkingDraftWritesNoRevision(t *testing.T) {
	pool := testdb.Open(t)
	store := content.NewStore(pool, &callNotifier{})
	editor := &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}
	live, in := publishedEntry(t, store, editor, "draft-autosave")
	version := live.Version
	for _, title := range []string{"Typing", "Typing more"} {
		edit := in
		edit.Title = title
		saved, err := store.Save(t.Context(), live.ID, edit, editor, content.SaveOptions{IfVersion: version, Autosave: true})
		if err != nil {
			t.Fatal(err)
		}
		version = saved.Version
	}
	if revisions, _ := store.ListRevisions(t.Context(), live.ID); len(revisions) != 0 {
		t.Fatalf("autosaves wrote %d revisions, want 0", len(revisions))
	}
	edit := in
	edit.Title = "Saved"
	if _, err := store.Save(t.Context(), live.ID, edit, editor, content.SaveOptions{IfVersion: version}); err != nil {
		t.Fatal(err)
	}
	revisions, err := store.ListRevisions(t.Context(), live.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(revisions) != 1 || revisions[0].Title != "Typing more" {
		t.Fatalf("revisions = %+v, want one holding the autosaved draft", revisions)
	}
}

func TestUnpublishFoldsWorkingDraftIntoEntry(t *testing.T) {
	pool := testdb.Open(t)
	store := content.NewStore(pool, &callNotifier{})
	editor := &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}
	live, in := publishedEntry(t, store, editor, "draft-fold")
	edit := in
	edit.Title = "Unfinished edit"
	if _, err := store.Save(t.Context(), live.ID, edit, editor, content.SaveOptions{IfVersion: live.Version, Autosave: true}); err != nil {
		t.Fatal(err)
	}
	unpublished, err := store.SetStatus(t.Context(), live.ID, "draft")
	if err != nil {
		t.Fatal(err)
	}
	if unpublished.Title != "Unfinished edit" || unpublished.Status != "draft" {
		t.Fatalf("unpublished entry = %q %q, want the draft's title in place", unpublished.Title, unpublished.Status)
	}
	got, err := store.GetForEdit(t.Context(), live.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.HasDraft {
		t.Fatal("working draft still present after unpublish")
	}
	revisions, err := store.ListRevisions(t.Context(), live.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(revisions) != 1 || revisions[0].Title != "Hello" {
		t.Fatalf("revisions = %+v, want the replaced live content kept", revisions)
	}
}

func TestDiscardDraftLeavesEntry(t *testing.T) {
	pool := testdb.Open(t)
	notify := &callNotifier{}
	store := content.NewStore(pool, notify)
	editor := &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}
	live, in := publishedEntry(t, store, editor, "draft-discard")
	notify.calls = nil
	edit := in
	edit.Title = "Rejected"
	saved, err := store.Save(t.Context(), live.ID, edit, editor, content.SaveOptions{IfVersion: live.Version})
	if err != nil {
		t.Fatal(err)
	}
	discarded, err := store.DiscardDraft(t.Context(), live.ID, saved.Version, editor)
	if err != nil {
		t.Fatal(err)
	}
	if discarded.Title != "Hello" || discarded.HasDraft || discarded.Version != saved.Version+1 || len(notify.calls) != 0 {
		t.Fatalf("after discard = %+v, notified %v", discarded, notify.calls)
	}
}

func TestDraftSaveRefusesTakenSlug(t *testing.T) {
	pool := testdb.Open(t)
	store := content.NewStore(pool, &callNotifier{})
	editor := &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}
	live, in := publishedEntry(t, store, editor, "draft-slug-a")
	if _, err := store.Create(t.Context(), validInput("draft-slug-b", "en"), editor); err != nil {
		t.Fatal(err)
	}
	edit := in
	edit.Slug = "draft-slug-b"
	if _, err := store.Save(t.Context(), live.ID, edit, editor, content.SaveOptions{IfVersion: live.Version}); !errors.Is(err, content.ErrConflict) {
		t.Fatalf("draft save onto a taken slug = %v, want ErrConflict", err)
	}
}
