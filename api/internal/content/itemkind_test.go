package content

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"gocms/api/internal/auth"
	"gocms/api/internal/testdb"
)

func TestStoredUnknownItemKindStillSaves(t *testing.T) {
	pool := testPool(t)
	store := NewStore(pool, &testdb.Notifier{})
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `INSERT INTO languages (code, url_prefix) VALUES ('de', 'de') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	block := func(kind string) string {
		return `{"_type":"block","itemKind":` + kind + `,"children":[{"_type":"span","text":"x"}]}`
	}
	body := func(blocks ...string) json.RawMessage {
		out := []byte(`[`)
		for i, b := range blocks {
			if i > 0 {
				out = append(out, ',')
			}
			out = append(out, b...)
		}
		return append(out, ']')
	}
	stored := body(block(`"star"`), block(`7`))

	e, err := createAs(t, store, pool, Input{Type: "post", Slug: "kind-" + token(), Lang: "en", Title: "Kinds"})
	if err != nil {
		t.Fatal(err)
	}
	// As saved before item kinds were checked.
	if _, err := pool.Exec(ctx, `UPDATE entries SET body = $2 WHERE id = $1`, e.ID, stored); err != nil {
		t.Fatal(err)
	}
	editor := &auth.User{ID: *e.AuthorID, Role: auth.RoleEditor}
	input := func(title string, b json.RawMessage) Input {
		return Input{Type: e.Type, Slug: e.Slug, Lang: e.Lang, Title: title, Body: b}
	}
	refused := func(err error, path string) {
		t.Helper()
		var ve ValidationError
		if !errors.As(err, &ve) || ve.Path != path {
			t.Fatalf("error = %v, want a refusal at %s", err, path)
		}
	}

	preview, err := store.GetForEdit(ctx, e.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := WithDraft(preview, input("Preview", stored)); err != nil {
		t.Fatalf("preview: %v", err)
	}
	copied, err := store.Duplicate(ctx, e.ID, editor)
	if err != nil {
		t.Fatalf("duplicate: %v", err)
	}
	if !jsonEqual(copied.Body, stored) {
		t.Fatalf("duplicate body = %s", copied.Body)
	}
	translation := input("Arten", stored)
	translation.Lang, translation.TranslationGroup = "de", &e.TranslationGroup
	if _, err := store.Create(ctx, translation, editor); err != nil {
		t.Fatalf("translation: %v", err)
	}

	if _, err := store.Update(ctx, e.ID, input("Retitled", stored), editor); err != nil {
		t.Fatalf("title change: %v", err)
	}
	_, err = store.Update(ctx, e.ID, input("Retitled", body(block(`"moon"`), block(`7`))), editor)
	refused(err, "body[0].itemKind")
	_, err = store.Update(ctx, e.ID, input("Retitled", body(block(`"star"`), block(`7`), block(`"star"`))), editor)
	refused(err, "body[2].itemKind")
	_, err = store.Create(ctx, input("Copy by hand", stored), editor)
	refused(err, "body[0].itemKind")

	if _, err := store.SetStatus(ctx, e.ID, "published"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Update(ctx, e.ID, input("Draft", stored), editor); err != nil {
		t.Fatalf("working draft: %v", err)
	}
	if _, err := store.Update(ctx, e.ID, input("Draft", body(block(`"check"`))), editor); err != nil {
		t.Fatalf("remove the unknown kinds: %v", err)
	}
	revisions, err := store.ListRevisions(ctx, e.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Neither the live body nor the draft holds them once the draft is published.
	current, err := store.GetForEdit(ctx, e.ID)
	if err != nil {
		t.Fatal(err)
	}
	publisher := &auth.User{ID: editor.ID, Role: auth.RoleAdministrator}
	if _, err := store.PublishDraft(ctx, e.ID, current.Version, publisher); err != nil {
		t.Fatal(err)
	}
	// The oldest revision is the one from before the title change.
	restored, err := store.RestoreRevision(ctx, e.ID, revisions[len(revisions)-1].ID, editor)
	if err != nil {
		t.Fatalf("restore: %v", err)
	}
	if restored.Title != "Kinds" {
		t.Fatalf("restored title = %q", restored.Title)
	}
}
