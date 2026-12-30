package content_test

import (
	"errors"
	"testing"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/testdb"
)

func TestEntrySlugsCanonicaliseUnicodeOnWrites(t *testing.T) {
	pool := testdb.Open(t)
	store := content.NewStore(pool, &testdb.Notifier{})
	editor := &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}
	ctx := t.Context()

	ascii, err := store.Create(ctx, validInput("ascii-slug", "en"), editor)
	if err != nil {
		t.Fatalf("create ASCII: %v", err)
	}
	if ascii.Slug != "ascii-slug" {
		t.Fatalf("ASCII slug = %q, want its bytes unchanged", ascii.Slug)
	}

	hebrew, err := store.Create(ctx, validInput("שלום-עולם", "en"), editor)
	if err != nil {
		t.Fatalf("create Hebrew: %v", err)
	}
	if hebrew.Slug != "שלום-עולם" {
		t.Fatalf("Hebrew slug = %q, want canonical UTF-8", hebrew.Slug)
	}

	decomposed := validInput("Cafe\u0301", "en")
	entry, err := store.Create(ctx, decomposed, editor)
	if err != nil {
		t.Fatalf("create decomposed accented slug: %v", err)
	}
	if entry.Slug != "café" {
		t.Fatalf("canonical slug = %q, want café", entry.Slug)
	}
	if _, err := store.Create(ctx, validInput("café", "en"), editor); !errors.Is(err, content.ErrConflict) {
		t.Fatalf("canonical duplicate error = %v, want ErrConflict", err)
	}

	bad := validInput("ab\u200ccd", "en")
	if _, err := store.Create(ctx, bad, editor); err == nil {
		t.Fatal("create with ZWNJ succeeded, want validation refusal")
	} else {
		var invalid content.ValidationError
		if !errors.As(err, &invalid) || invalid.Field != "slug" {
			t.Fatalf("ZWNJ error = %v, want a slug ValidationError", err)
		}
	}

	live, err := store.SetStatus(ctx, hebrew.ID, "published")
	if err != nil {
		t.Fatalf("publish Hebrew entry: %v", err)
	}
	edit := validInput("שלום-עולם", "en")
	edit.Title = "Draft title"
	edit.Slug = "Cafe\u0301-copy"
	if _, err := store.Save(ctx, live.ID, edit, editor, content.SaveOptions{IfVersion: live.Version}); err != nil {
		t.Fatalf("save draft with decomposed accented slug: %v", err)
	}
	got, err := store.GetForEdit(ctx, live.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Slug != "café-copy" || got.Live == nil || got.Live.Slug != "שלום-עולם" {
		t.Fatalf("draft slug %q and live slug %q, want café-copy over שלום-עולם", got.Slug, got.Live.Slug)
	}
}
