package terms_test

import (
	"errors"
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/terms"
	"gocms/api/internal/testdb"
)

func TestCreateNotifiesListsAndTranslations(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	if _, err := pool.Exec(ctx, `INSERT INTO languages (code, url_prefix) VALUES ('de', 'de') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatalf("add de language: %v", err)
	}
	notifier := &testdb.Notifier{}
	store := terms.NewStore(pool, notifier)

	english, err := store.Create(ctx, validInput(uniqueSlug("english"), "en"))
	if err != nil {
		t.Fatalf("create english term: %v", err)
	}
	if len(notifier.Calls()) != 1 || !hasTag(notifier.Calls()[0], "list:post:en") {
		t.Fatalf("create tags = %#v, want one call with list:post:en", notifier.Calls())
	}

	germanInput := validInput(uniqueSlug("german"), "de")
	germanInput.TranslationGroup = &english.TranslationGroup
	german, err := store.Create(ctx, germanInput)
	if err != nil {
		t.Fatalf("create german translation: %v", err)
	}
	if german.TranslationGroup != english.TranslationGroup {
		t.Fatalf("german group = %s, want %s", german.TranslationGroup, english.TranslationGroup)
	}
	for _, want := range []string{"list:post:de", "term:" + english.ID.String()} {
		if !hasTag(notifier.Calls()[1], want) {
			t.Fatalf("translation create tags %#v missing %q", notifier.Calls()[1], want)
		}
	}

	duplicate := validInput(uniqueSlug("german-again"), "de")
	duplicate.TranslationGroup = &english.TranslationGroup
	_, err = store.Create(ctx, duplicate)
	if !errors.Is(err, terms.ErrConflict) {
		t.Fatalf("second german term in group error = %v, want ErrConflict", err)
	}
	if err.Error() == terms.ErrConflict.Error() {
		t.Fatalf("group conflict message %q names the slug instead of the translation group", err)
	}

	unknown := uuid.New()
	orphan := validInput(uniqueSlug("orphan"), "de")
	orphan.TranslationGroup = &unknown
	_, err = store.Create(ctx, orphan)
	requireValidationError(t, err)
}

func TestDeleteTermPurgesChildren(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	notifier := &testdb.Notifier{}
	store := terms.NewStore(pool, notifier)

	parent, err := store.Create(ctx, validInput(uniqueSlug("parent"), "en"))
	if err != nil {
		t.Fatalf("create parent: %v", err)
	}
	childInput := validInput(uniqueSlug("child"), "en")
	childInput.ParentID = &parent.ID
	child, err := store.Create(ctx, childInput)
	if err != nil {
		t.Fatalf("create child: %v", err)
	}

	notifier.Reset()
	if _, err := store.Delete(ctx, parent.ID, false); err != nil {
		t.Fatalf("delete parent: %v", err)
	}
	if len(notifier.Calls()) != 1 {
		t.Fatalf("delete notifier calls = %d, want 1", len(notifier.Calls()))
	}
	for _, want := range []string{"term:" + parent.ID.String(), "term:" + child.ID.String(), "list:post:en"} {
		if !hasTag(notifier.Calls()[0], want) {
			t.Fatalf("delete tags %#v missing %q", notifier.Calls()[0], want)
		}
	}
}

func TestUpdateMovesTranslationGroup(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	if _, err := pool.Exec(ctx, `INSERT INTO languages (code, url_prefix) VALUES ('de', 'de') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatalf("add de language: %v", err)
	}
	notifier := &testdb.Notifier{}
	store := terms.NewStore(pool, notifier)

	target, err := store.Create(ctx, validInput(uniqueSlug("target"), "en"))
	if err != nil {
		t.Fatalf("create target term: %v", err)
	}
	oldSibling, err := store.Create(ctx, validInput(uniqueSlug("old-sibling"), "en"))
	if err != nil {
		t.Fatalf("create old sibling: %v", err)
	}
	movingInput := validInput(uniqueSlug("moving"), "de")
	movingInput.TranslationGroup = &oldSibling.TranslationGroup
	moving, err := store.Create(ctx, movingInput)
	if err != nil {
		t.Fatalf("create moving term: %v", err)
	}

	update := validInput(moving.Slug, "de")
	update.TranslationGroup = &target.TranslationGroup
	notifier.Reset()
	moved, _, err := store.Update(ctx, moving.ID, update, true)
	if err != nil {
		t.Fatalf("move translation group: %v", err)
	}
	if moved.TranslationGroup != target.TranslationGroup {
		t.Fatalf("group after update = %s, want %s", moved.TranslationGroup, target.TranslationGroup)
	}
	if len(notifier.Calls()) != 1 {
		t.Fatalf("group move notifier calls = %d, want 1", len(notifier.Calls()))
	}
	for _, want := range []string{"term:" + moving.ID.String(), "term:" + target.ID.String(), "term:" + oldSibling.ID.String()} {
		if !hasTag(notifier.Calls()[0], want) {
			t.Fatalf("group move tags %#v missing %q", notifier.Calls()[0], want)
		}
	}

	clash := validInput(oldSibling.Slug, "en")
	clash.TranslationGroup = &target.TranslationGroup
	if _, _, err := store.Update(ctx, oldSibling.ID, clash, true); !errors.Is(err, terms.ErrConflict) {
		t.Fatalf("second english term in group error = %v, want ErrConflict", err)
	}

	unknown := uuid.New()
	orphan := validInput(moving.Slug, "de")
	orphan.TranslationGroup = &unknown
	_, _, err = store.Update(ctx, moving.ID, orphan, true)
	requireValidationError(t, err)

	kept, _, err := store.Update(ctx, moving.ID, validInput(moving.Slug, "de"), true)
	if err != nil {
		t.Fatalf("update without translation_group: %v", err)
	}
	if kept.TranslationGroup != target.TranslationGroup {
		t.Fatalf("group after update without translation_group = %s, want unchanged %s", kept.TranslationGroup, target.TranslationGroup)
	}
}

func TestTranslationGroupKeepsOneTaxonomy(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	if _, err := pool.Exec(ctx, `INSERT INTO languages (code, url_prefix) VALUES ('de', 'de') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatalf("add de language: %v", err)
	}
	store := terms.NewStore(pool, &testdb.Notifier{})

	category, err := store.Create(ctx, validInput(uniqueSlug("category"), "en"))
	if err != nil {
		t.Fatalf("create category: %v", err)
	}
	tagInput := validInput(uniqueSlug("tag"), "de")
	tagInput.Taxonomy = "tag"
	tagInput.TranslationGroup = &category.TranslationGroup
	_, err = store.Create(ctx, tagInput)
	requireValidationError(t, err)

	tagInput.TranslationGroup = nil
	tag, err := store.Create(ctx, tagInput)
	if err != nil {
		t.Fatalf("create tag: %v", err)
	}
	move := tagInput
	move.Slug = tag.Slug
	move.TranslationGroup = &category.TranslationGroup
	_, _, err = store.Update(ctx, tag.ID, move, true)
	requireValidationError(t, err)
}

func TestTaxonomyChangeKeepsGroupToOneTaxonomy(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	if _, err := pool.Exec(ctx, `INSERT INTO languages (code, url_prefix) VALUES ('de', 'de') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatalf("add de language: %v", err)
	}
	store := terms.NewStore(pool, &testdb.Notifier{})

	english, err := store.Create(ctx, validInput(uniqueSlug("english"), "en"))
	if err != nil {
		t.Fatalf("create english category: %v", err)
	}
	germanInput := validInput(uniqueSlug("german"), "de")
	germanInput.TranslationGroup = &english.TranslationGroup
	german, err := store.Create(ctx, germanInput)
	if err != nil {
		t.Fatalf("create german category: %v", err)
	}
	toTag := validInput(german.Slug, "de")
	toTag.Taxonomy = "tag"
	_, _, err = store.Update(ctx, german.ID, toTag, true)
	requireValidationError(t, err)

	alone, err := store.Create(ctx, validInput(uniqueSlug("alone"), "en"))
	if err != nil {
		t.Fatalf("create lone category: %v", err)
	}
	aloneToTag := validInput(alone.Slug, "en")
	aloneToTag.Taxonomy = "tag"
	if _, _, err := store.Update(ctx, alone.ID, aloneToTag, true); err != nil {
		t.Fatalf("a term alone in its group changes taxonomy: %v", err)
	}
}
