package content_test

import (
	"errors"
	"testing"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/testdb"
)

func TestMarkTranslationUpToDateChecksTheLockedRow(t *testing.T) {
	pool := testdb.Open(t)
	ensureLanguage(t, pool, "de")
	store := content.NewStore(pool, &testdb.Notifier{})
	editor := translationAuthor(t, pool)
	contributor := &auth.User{ID: testdb.User(t, pool, "contributor"), Role: auth.RoleContributor}
	source, translated := createTranslationPair(t, store, editor)

	in := validInput("source-entry", "en")
	in.Title = "Source changed"
	if _, err := store.Update(t.Context(), source.ID, in, editor); err != nil {
		t.Fatalf("update source: %v", err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE entries SET author_id = $2 WHERE id = $1`, translated.ID, contributor.ID); err != nil {
		t.Fatalf("hand the translation to the contributor: %v", err)
	}
	// A publish committed after the handler's read: contributors may edit only
	// their own drafts, so the request must now be refused.
	if _, err := pool.Exec(t.Context(), `UPDATE entries SET status = 'published', published_at = now() WHERE id = $1`, translated.ID); err != nil {
		t.Fatalf("publish translation: %v", err)
	}

	if _, err := store.MarkTranslationUpToDate(t.Context(), translated.ID, contributor); !errors.Is(err, content.ErrForbidden) {
		t.Fatalf("contributor on a published entry: err = %v, want ErrForbidden", err)
	}
	got, err := store.Get(t.Context(), translated.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !got.SourceChanged {
		t.Fatal("a refused request cleared source_changed")
	}

	cleared, err := store.MarkTranslationUpToDate(t.Context(), translated.ID, editor)
	if err != nil {
		t.Fatalf("editor: %v", err)
	}
	if cleared.SourceChanged || cleared.Version != got.Version+1 {
		t.Fatalf("source_changed/version = %v/%d, want false/%d", cleared.SourceChanged, cleared.Version, got.Version+1)
	}
}
