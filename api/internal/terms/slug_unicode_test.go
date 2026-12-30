package terms_test

import (
	"errors"
	"testing"

	"gocms/api/internal/terms"
	"gocms/api/internal/testdb"
)

func TestTermSlugsCanonicaliseUnicodeOnWrites(t *testing.T) {
	pool := testdb.Open(t)
	store := terms.NewStore(pool, &testdb.Notifier{})
	ctx := t.Context()

	ascii, err := store.Create(ctx, validInput("ascii-term", "en"))
	if err != nil {
		t.Fatalf("create ASCII: %v", err)
	}
	if ascii.Slug != "ascii-term" {
		t.Fatalf("ASCII slug = %q, want its bytes unchanged", ascii.Slug)
	}

	in := validInput("Café", "en")
	created, err := store.Create(ctx, in)
	if err != nil {
		t.Fatalf("create decomposed accented slug: %v", err)
	}
	if created.Slug != "café" {
		t.Fatalf("canonical slug = %q, want café", created.Slug)
	}
	if _, err := store.Create(ctx, validInput("café", "en")); !errors.Is(err, terms.ErrConflict) {
		t.Fatalf("canonical duplicate error = %v, want ErrConflict", err)
	}

	hebrew := validInput("שלום-עולם", "en")
	made, err := store.Create(ctx, hebrew)
	if err != nil {
		t.Fatalf("create Hebrew: %v", err)
	}
	hebrew.Slug = "Café-term"
	updated, _, err := store.Update(ctx, made.ID, hebrew, false)
	if err != nil {
		t.Fatalf("update to decomposed accented slug: %v", err)
	}
	if updated.Slug != "café-term" {
		t.Fatalf("updated slug = %q, want café-term", updated.Slug)
	}

	bad := validInput("ab\u202ecd", "en")
	if _, err := store.Create(ctx, bad); err == nil {
		t.Fatal("create with a bidi control succeeded, want validation refusal")
	} else {
		var invalid terms.ValidationError
		if !errors.As(err, &invalid) || invalid.Field != "slug" {
			t.Fatalf("bidi control error = %v, want a slug ValidationError", err)
		}
	}
}
