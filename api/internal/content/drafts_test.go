package content_test

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/testdb"
)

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

func sameJSONValue(t *testing.T, got, want json.RawMessage) bool {
	t.Helper()
	var gotValue, wantValue any
	if err := json.Unmarshal(got, &gotValue); err != nil {
		t.Fatalf("decode got JSON: %v", err)
	}
	if err := json.Unmarshal(want, &wantValue); err != nil {
		t.Fatalf("decode want JSON: %v", err)
	}
	return reflect.DeepEqual(gotValue, wantValue)
}

func TestGetForEditIncludesLiveFields(t *testing.T) {
	pool := testdb.Open(t)
	store := content.NewStore(pool, &testdb.Notifier{})
	editor := &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}
	cover := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO media (id, storage_key, filename, mime, size, sha256, status)
		VALUES ($1, $2, 'cover.png', 'image/png', 1, '', 'live')`, cover, "cover/"+cover.String()); err != nil {
		t.Fatalf("create media: %v", err)
	}

	liveExcerpt := "Live summary"
	in := validInput("draft-live-fields", "en")
	in.CoverMediaID = content.OptionalID{Set: true, ID: &cover}
	in.Excerpt = &liveExcerpt
	created, err := store.Create(t.Context(), in, editor)
	if err != nil {
		t.Fatal(err)
	}
	live, err := store.SetStatus(t.Context(), created.ID, "published")
	if err != nil {
		t.Fatal(err)
	}
	before, err := store.GetForEdit(t.Context(), live.ID)
	if err != nil {
		t.Fatal(err)
	}
	if before.Live != nil {
		t.Fatalf("published entry without a draft has live %+v", before.Live)
	}

	draftExcerpt := "Draft summary"
	edit := in
	edit.Title = "Draft title"
	edit.Slug = "draft-live-fields-moved"
	edit.Body = []byte(`[{"_type":"block","children":[{"_type":"span","text":"Draft words"}]}]`)
	edit.SEO = []byte(`{"title":"Draft search title"}`)
	edit.CoverMediaID = content.OptionalID{Set: true}
	edit.Excerpt = &draftExcerpt
	saved, err := store.Save(t.Context(), live.ID, edit, editor, content.SaveOptions{IfVersion: live.Version})
	if err != nil {
		t.Fatal(err)
	}
	if saved.Live == nil || saved.Live.Cover == nil || saved.Live.Cover.ID != cover {
		t.Fatalf("draft save live = %+v, want the live cover resolved", saved.Live)
	}

	got, err := store.GetForEdit(t.Context(), live.ID)
	if err != nil {
		t.Fatal(err)
	}
	got, err = store.WithDetails(t.Context(), got)
	if err != nil {
		t.Fatal(err)
	}
	if !got.HasDraft || got.Title != "Draft title" || got.Slug != "draft-live-fields-moved" || got.CoverMediaID != nil || got.Excerpt != draftExcerpt {
		t.Fatalf("draft fields = %+v", got)
	}
	if got.Live == nil {
		t.Fatal("draft read has no live fields")
	}
	if got.Live.Title != "Hello" || got.Live.Slug != "draft-live-fields" || got.Live.Excerpt != liveExcerpt ||
		!sameJSONValue(t, got.Live.Body, in.Body) || !sameJSONValue(t, got.Live.SEO, in.SEO) ||
		got.Live.CoverMediaID == nil || *got.Live.CoverMediaID != cover {
		t.Fatalf("live fields = %+v", got.Live)
	}
	if got.Live.Cover == nil || got.Live.Cover.ID != cover || got.Live.Cover.URL != "/media/cover/"+cover.String() {
		t.Fatalf("live cover = %+v", got.Live.Cover)
	}
}

func TestPublishedSaveGoesToDraftAndPublishNotifiesOnce(t *testing.T) {
	pool := testdb.Open(t)
	notify := &testdb.Notifier{}
	store := content.NewStore(pool, notify)
	editor := &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}
	live, in := publishedEntry(t, store, editor, "draft-notify")
	notify.Reset()

	edit := in
	edit.Title = "Pending title"
	saved, err := store.Save(t.Context(), live.ID, edit, editor, content.SaveOptions{IfVersion: live.Version})
	if err != nil {
		t.Fatal(err)
	}
	if len(notify.Calls()) != 0 {
		t.Fatalf("draft save notified %v, want nothing", notify.Calls())
	}
	row, err := store.Get(t.Context(), live.ID)
	if err != nil {
		t.Fatal(err)
	}
	if row.Title != "Hello" || !row.UpdatedAt.Equal(live.UpdatedAt) || row.Version != live.Version+1 {
		t.Fatalf("entries row after draft save = title %q updated_at %v version %d, want live title, same updated_at, version %d",
			row.Title, row.UpdatedAt, row.Version, live.Version+1)
	}
	if _, _, _, err := store.GetPublished(t.Context(), "post", "en", "draft-notify", content.Fallback{}); err != nil {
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
	if len(notify.Calls()) != 1 || !contains(notify.Calls()[0], "entry:"+live.ID.String()) || !contains(notify.Calls()[0], "list:post:en") {
		t.Fatalf("publish draft notified %v, want once with the entry and list tags", notify.Calls())
	}
	public, _, _, err := store.GetPublished(t.Context(), "post", "en", "draft-notify", content.Fallback{})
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
	store := content.NewStore(pool, &testdb.Notifier{})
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
	store := content.NewStore(pool, &testdb.Notifier{})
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
	notify := &testdb.Notifier{}
	store := content.NewStore(pool, notify)
	editor := &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}
	live, in := publishedEntry(t, store, editor, "draft-discard")
	notify.Reset()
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
	if discarded.Title != "Hello" || discarded.HasDraft || discarded.Version != saved.Version+1 || len(notify.Calls()) != 0 {
		t.Fatalf("after discard = %+v, notified %v", discarded, notify.Calls())
	}
}

func TestDraftSaveRefusesTakenSlug(t *testing.T) {
	pool := testdb.Open(t)
	store := content.NewStore(pool, &testdb.Notifier{})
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
