package content_test

import (
	"bytes"
	"encoding/json"
	"errors"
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

func TestCommentsClosedIsSavedVersionedAndRestored(t *testing.T) {
	pool := testdb.Open(t)
	store := content.NewStore(pool, &testdb.Notifier{})
	editor := &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}
	closed := true
	original := validInput("comments-closed-history", "en")
	original.CommentsClosed = &closed
	entry, err := store.Create(t.Context(), original, editor)
	if err != nil {
		t.Fatal(err)
	}
	if !entry.CommentsClosed {
		t.Fatal("create did not save comments_closed")
	}

	open := false
	changed := original
	changed.CommentsClosed = &open
	updated, err := store.Update(t.Context(), entry.ID, changed, editor)
	if err != nil {
		t.Fatal(err)
	}
	if updated.CommentsClosed {
		t.Fatal("update did not save comments_closed false")
	}
	revisions, err := store.ListRevisions(t.Context(), entry.ID)
	if err != nil || len(revisions) != 1 {
		t.Fatalf("revisions = %d, %v, want 1", len(revisions), err)
	}
	full, err := store.GetRevision(t.Context(), entry.ID, revisions[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if !full.CommentsClosed {
		t.Fatalf("revision comments_closed = false, want the saved true value")
	}
	restored, err := store.RestoreRevision(t.Context(), entry.ID, revisions[0].ID, editor)
	if err != nil {
		t.Fatal(err)
	}
	if !restored.CommentsClosed {
		t.Fatal("restore did not bring comments_closed back")
	}
}

func TestExcerptOnlyChangeIsVersionedAndRestored(t *testing.T) {
	pool := testdb.Open(t)
	store := content.NewStore(pool, &testdb.Notifier{})
	editor := &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}
	beforeExcerpt := "The summary readers saw first"
	original := validInput("excerpt-history", "en")
	original.Excerpt = &beforeExcerpt
	entry, err := store.Create(t.Context(), original, editor)
	if err != nil {
		t.Fatal(err)
	}
	live, err := store.SetStatus(t.Context(), entry.ID, "published")
	if err != nil {
		t.Fatal(err)
	}

	afterExcerpt := "The replacement summary"
	changed := original
	changed.Excerpt = &afterExcerpt
	saved, err := store.Save(t.Context(), live.ID, changed, editor, content.SaveOptions{IfVersion: live.Version})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.PublishDraft(t.Context(), live.ID, saved.Version, editor); err != nil {
		t.Fatal(err)
	}
	revisions, err := store.ListRevisions(t.Context(), live.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(revisions) != 2 {
		t.Fatalf("revision count = %d, want the draft save and the replaced live content", len(revisions))
	}
	restored, err := store.RestoreRevision(t.Context(), live.ID, revisions[0].ID, editor)
	if err != nil {
		t.Fatal(err)
	}
	if restored.Excerpt != beforeExcerpt {
		t.Fatalf("restored excerpt = %q, want %q", restored.Excerpt, beforeExcerpt)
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

// jsonb writes every number in plain decimal, so the limit counts it that way:
// a body accepted at the limit can be restored.
func TestRestoreRevisionOfABodyWithExponentsAtTheByteLimit(t *testing.T) {
	pool := testdb.Open(t)
	store := content.NewStore(pool, &testdb.Notifier{})
	editor := &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}
	const head, mid, tail = `[{"_type":"block","children":[],"pad":"`, `","n":[`, `]}]`
	const written = `1e6,1E+2,-1.50e-7,1.00e1,0.5e1,0e5,0e-2,-0.0e1,12.5,-3,1e300`
	stored := `1000000,100,-0.000000150,10.0,5,0,0.00,0,12.5,-3,1` + strings.Repeat("0", 300)
	pad := strings.Repeat("x", content.MaxBodyBytes-len(head)-len(mid)-len(stored)-len(tail))
	full := validInput("numbers", "en")
	full.Body = json.RawMessage(head + pad + "x" + mid + written + tail)
	var invalid content.ValidationError
	if _, err := store.Create(t.Context(), full, editor); !errors.As(err, &invalid) || invalid.Field != "body" {
		t.Fatalf("one byte over the limit once stored: %v, want a body ValidationError", err)
	}
	full.Body = json.RawMessage(head + pad + mid + written + tail)
	entry, err := store.Create(t.Context(), full, editor)
	if err != nil {
		t.Fatal(err)
	}
	var back bytes.Buffer
	if err := json.Compact(&back, entry.Body); err != nil || back.Len() != content.MaxBodyBytes {
		t.Fatalf("stored body = %d bytes, %v, want %d", back.Len(), err, content.MaxBodyBytes)
	}
	if _, err := store.Update(t.Context(), entry.ID, validInput("numbers", "en"), editor); err != nil {
		t.Fatal(err)
	}
	revisions, err := store.ListRevisions(t.Context(), entry.ID)
	if err != nil || len(revisions) != 1 {
		t.Fatalf("revisions = %d, %v, want 1", len(revisions), err)
	}
	if _, err := store.RestoreRevision(t.Context(), entry.ID, revisions[0].ID, editor); err != nil {
		t.Fatalf("restore: %v", err)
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
