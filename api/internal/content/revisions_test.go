package content_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/testdb"
)

func TestUpdateRevisionAndNoOp(t *testing.T) {
	pool := testdb.Open(t)
	store := content.NewStore(pool, &testdb.Notifier{})
	editor := &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}
	original := validInput("history", "en")
	entry, err := store.Create(t.Context(), original, editor)
	if err != nil {
		t.Fatal(err)
	}

	changed := original
	changed.Title = "Changed"
	changed.Body = json.RawMessage(`[{"_type":"block","changed":true}]`)
	if _, err := store.Update(t.Context(), entry.ID, changed, editor); err != nil {
		t.Fatal(err)
	}
	revisions, err := store.ListRevisions(t.Context(), entry.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(revisions) != 1 {
		t.Fatalf("revision count = %d, want 1", len(revisions))
	}
	full, err := store.GetRevision(t.Context(), entry.ID, revisions[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if full.Title != original.Title || !sameJSON(full.Body, original.Body) || full.AuthorID == nil || *full.AuthorID != editor.ID {
		t.Fatalf("revision did not preserve old state/editor: %+v", full)
	}
	if _, err := store.Update(t.Context(), entry.ID, changed, editor); err != nil {
		t.Fatal(err)
	}
	revisions, err = store.ListRevisions(t.Context(), entry.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(revisions) != 1 {
		t.Fatalf("no-op revision count = %d, want 1", len(revisions))
	}
}

func TestRevisionLimitAndRestore(t *testing.T) {
	pool := testdb.Open(t)
	notifier := &testdb.Notifier{}
	store := content.NewStore(pool, notifier)
	editor := &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}
	original := validInput("restore", "en")
	original.Title = "Original"
	entry, err := store.Create(t.Context(), original, editor)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetStatus(t.Context(), entry.ID, "published"); err != nil {
		t.Fatal(err)
	}

	in := original
	for i := 0; i < 51; i++ {
		in.Title += "x"
		if _, err := store.Update(t.Context(), entry.ID, in, editor); err != nil {
			t.Fatal(err)
		}
	}
	revisions, err := store.ListRevisions(t.Context(), entry.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(revisions) != 50 {
		t.Fatalf("revision count = %d, want 50", len(revisions))
	}
	target, err := store.GetRevision(t.Context(), entry.ID, revisions[len(revisions)-1].ID)
	if err != nil {
		t.Fatal(err)
	}
	notifier.Reset()
	restored, err := store.RestoreRevision(t.Context(), entry.ID, target.ID, editor)
	if err != nil {
		t.Fatal(err)
	}
	if restored.Title != target.Title || !sameJSON(restored.Body, target.Body) {
		t.Fatalf("restored title/body = %q/%s, want %q/%s", restored.Title, restored.Body, target.Title, target.Body)
	}
	if len(notifier.Tags()) != 0 || !restored.HasDraft {
		t.Fatalf("restore of a published entry: tags %v has_draft %v, want no tags and a working draft", notifier.Tags(), restored.HasDraft)
	}
	if _, err := store.PublishDraft(t.Context(), entry.ID, restored.Version, editor); err != nil {
		t.Fatal(err)
	}
	wantTag := "entry:" + entry.ID.String()
	if !contains(notifier.Tags(), wantTag) {
		t.Fatalf("publish of restored draft tags = %v, want %q", notifier.Tags(), wantTag)
	}
}

// jsonb comes back with spaces between tokens, which must not push a body that
// was saved under the byte limit over it.
func TestRestoreRevisionOfABodyAtTheByteLimit(t *testing.T) {
	pool := testdb.Open(t)
	store := content.NewStore(pool, &testdb.Notifier{})
	editor := &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}
	const head, tail = `[{"_type":"block","children":[],"pad":"`, `"}]`
	full := validInput("full", "en")
	full.Body = json.RawMessage(head + strings.Repeat("x", content.MaxBodyBytes-len(head)-len(tail)) + tail)
	entry, err := store.Create(t.Context(), full, editor)
	if err != nil {
		t.Fatal(err)
	}
	short := validInput("full", "en")
	if _, err := store.Update(t.Context(), entry.ID, short, editor); err != nil {
		t.Fatal(err)
	}
	revisions, err := store.ListRevisions(t.Context(), entry.ID)
	if err != nil || len(revisions) != 1 {
		t.Fatalf("revisions = %d, %v, want 1", len(revisions), err)
	}
	restored, err := store.RestoreRevision(t.Context(), entry.ID, revisions[0].ID, editor)
	if err != nil {
		t.Fatalf("restore: %v", err)
	}
	if !sameJSON(restored.Body, full.Body) {
		t.Fatal("restored body differs from the saved one")
	}
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

// sameJSON compares JSON values, because PostgreSQL jsonb does not keep whitespace.
func sameJSON(a, b json.RawMessage) bool {
	var av, bv any
	return json.Unmarshal(a, &av) == nil && json.Unmarshal(b, &bv) == nil && reflect.DeepEqual(av, bv)
}
