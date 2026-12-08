package content_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/testdb"
)

func wantFieldError(t *testing.T, err error, field string) {
	t.Helper()
	var v content.ValidationError
	if !errors.As(err, &v) || v.Field != field {
		t.Fatalf("save error = %v, want a validation error on %s", err, field)
	}
}

// A save never drops a field it was given: a published entry's schedule and
// any entry's translation group are refused when they would change.
func TestSaveRefusesFieldsItWouldNotKeep(t *testing.T) {
	pool := testdb.Open(t)
	store := content.NewStore(pool, &testdb.Notifier{})
	editor := &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}
	live, in := publishedEntry(t, store, editor, "kept-"+uuid.NewString()[:8])

	later := time.Now().Add(time.Hour)
	edit := in
	edit.Title = "With schedule"
	edit.PublishAt = &later
	_, err := store.Save(t.Context(), live.ID, edit, editor, content.SaveOptions{IfVersion: live.Version})
	wantFieldError(t, err, "publish_at")

	other := uuid.New()
	edit = in
	edit.Title = "Moved group"
	edit.TranslationGroup = &other
	_, err = store.Save(t.Context(), live.ID, edit, editor, content.SaveOptions{IfVersion: live.Version})
	wantFieldError(t, err, "translation_group")

	row, err := store.GetForEdit(t.Context(), live.ID)
	if err != nil {
		t.Fatal(err)
	}
	if row.HasDraft || row.Version != live.Version || row.Title != live.Title {
		t.Fatalf("after refused saves = draft %v version %d title %q, want no draft at version %d", row.HasDraft, row.Version, row.Title, live.Version)
	}

	edit = in
	edit.Title = "Same group"
	edit.TranslationGroup = &live.TranslationGroup
	saved, err := store.Save(t.Context(), live.ID, edit, editor, content.SaveOptions{IfVersion: live.Version})
	if err != nil || !saved.HasDraft || saved.Title != "Same group" {
		t.Fatalf("save echoing the group = %+v %v, want a draft", saved, err)
	}

	unpublished, err := store.Create(t.Context(), validInput("kept-draft-"+uuid.NewString()[:8], "en"), editor)
	if err != nil {
		t.Fatal(err)
	}
	edit = validInput(unpublished.Slug, "en")
	edit.TranslationGroup = &other
	_, err = store.Save(t.Context(), unpublished.ID, edit, editor, content.SaveOptions{IfVersion: unpublished.Version})
	wantFieldError(t, err, "translation_group")
}
