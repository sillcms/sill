package terms_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/content"
	"gocms/api/internal/terms"
	"gocms/api/internal/testdb"
)

func addLanguage(t *testing.T, pool *pgxpool.Pool, code string) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix) VALUES ($1, $1)
		ON CONFLICT (code) DO NOTHING`, code); err != nil {
		t.Fatalf("add language %s: %v", code, err)
	}
}

func createTerm(t *testing.T, store *terms.Store, in terms.Input) terms.Term {
	t.Helper()
	term, err := store.Create(t.Context(), in)
	if err != nil {
		t.Fatalf("create term %s: %v", in.Slug, err)
	}
	return term
}

func adminIDs(list []terms.AdminTerm) []uuid.UUID {
	ids := make([]uuid.UUID, len(list))
	for i, term := range list {
		ids[i] = term.ID
	}
	return ids
}

func TestListAdminCountsSearchAndUnused(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	addLanguage(t, pool, "de")
	store := terms.NewStore(pool, &testdb.Notifier{})
	contentStore := content.NewStore(pool, &testdb.Notifier{})

	used := validInput(uniqueSlug("used"), "en")
	used.Name = "Garden tools"
	usedTerm := createTerm(t, store, used)
	german := validInput(uniqueSlug("used-de"), "de")
	german.TranslationGroup = &usedTerm.TranslationGroup
	createTerm(t, store, german)
	unused := createTerm(t, store, validInput(uniqueSlug("unused"), "en"))
	tag := validInput(uniqueSlug("tag"), "en")
	tag.Taxonomy = "tag"
	createTerm(t, store, tag)

	live := createEntry(t, pool, contentStore, uniqueSlug("live"))
	trashed := createEntry(t, pool, contentStore, uniqueSlug("trashed"))
	if _, err := pool.Exec(ctx, `UPDATE entries SET status = 'trash' WHERE id = $1`, trashed.ID); err != nil {
		t.Fatalf("trash entry: %v", err)
	}
	for _, entry := range []content.Entry{live, trashed} {
		if _, err := pool.Exec(ctx, `INSERT INTO entry_terms (entry_id, term_id) VALUES ($1, $2)`, entry.ID, usedTerm.ID); err != nil {
			t.Fatalf("link entry: %v", err)
		}
	}

	list, total, err := store.ListAdmin(ctx, terms.AdminFilter{Taxonomy: "category", Lang: "en"})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if total != 2 || len(list) != 2 {
		t.Fatalf("category en list = %d terms, total %d, want 2 and 2", len(list), total)
	}
	byID := map[uuid.UUID]terms.AdminTerm{}
	for _, term := range list {
		byID[term.ID] = term
	}
	if got := byID[usedTerm.ID]; got.EntryCount != 1 || !slices.Equal(got.Languages, []string{"de", "en"}) {
		t.Fatalf("used term count %d languages %v, want 1 and [de en]", got.EntryCount, got.Languages)
	}
	if got := byID[unused.ID]; got.EntryCount != 0 || !slices.Equal(got.Languages, []string{"en"}) {
		t.Fatalf("unused term count %d languages %v, want 0 and [en]", got.EntryCount, got.Languages)
	}

	list, total, err = store.ListAdmin(ctx, terms.AdminFilter{Lang: "en", Unused: true, Limit: 1})
	if err != nil {
		t.Fatalf("list unused: %v", err)
	}
	if total != 2 || len(list) != 1 || list[0].ID == usedTerm.ID {
		t.Fatalf("unused list = %v total %d, want one of two unused terms", adminIDs(list), total)
	}

	list, total, err = store.ListAdmin(ctx, terms.AdminFilter{Q: "garden"})
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if total != 1 || len(list) != 1 || list[0].ID != usedTerm.ID {
		t.Fatalf("search garden = %v total %d, want only %s", adminIDs(list), total, usedTerm.ID)
	}
	if _, total, err = store.ListAdmin(ctx, terms.AdminFilter{Q: "%"}); err != nil || total != 0 {
		t.Fatalf("search %% total %d err %v, want a literal match of nothing", total, err)
	}
}

func TestMoveOrdersAdminList(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	store := terms.NewStore(pool, &testdb.Notifier{})
	a := validInput(uniqueSlug("a"), "en")
	a.Name = "A"
	b := validInput(uniqueSlug("b"), "en")
	b.Name = "B"
	c := validInput(uniqueSlug("c"), "en")
	c.Name = "C"
	ta, tb, tc := createTerm(t, store, a), createTerm(t, store, b), createTerm(t, store, c)

	if err := store.Move(ctx, []uuid.UUID{tc.ID, ta.ID, tb.ID}); err != nil {
		t.Fatalf("move: %v", err)
	}
	list, _, err := store.ListAdmin(ctx, terms.AdminFilter{Lang: "en"})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if want := []uuid.UUID{tc.ID, ta.ID, tb.ID}; !slices.Equal(adminIDs(list), want) {
		t.Fatalf("order = %v, want %v", adminIDs(list), want)
	}
	for i, term := range list {
		if term.Position != i {
			t.Fatalf("%s position = %d, want %d", term.Slug, term.Position, i)
		}
	}

	tag := validInput(uniqueSlug("tag"), "en")
	tag.Taxonomy = "tag"
	tt := createTerm(t, store, tag)
	requireValidationError(t, store.Move(ctx, []uuid.UUID{ta.ID, tt.ID}))
	requireValidationError(t, store.Move(ctx, []uuid.UUID{ta.ID, uuid.New()}))
	requireValidationError(t, store.Move(ctx, []uuid.UUID{ta.ID, ta.ID}))
	requireValidationError(t, store.Move(ctx, nil))
}

func TestBulkDelete(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	notifier := &testdb.Notifier{}
	store := terms.NewStore(pool, notifier)
	parent := createTerm(t, store, validInput(uniqueSlug("parent"), "en"))
	childInput := validInput(uniqueSlug("child"), "en")
	childInput.ParentID = &parent.ID
	child := createTerm(t, store, childInput)
	other := createTerm(t, store, validInput(uniqueSlug("other"), "en"))
	keep := createTerm(t, store, validInput(uniqueSlug("keep"), "en"))
	notifier.Reset()

	requireValidationError(t, store.BulkDelete(ctx, []uuid.UUID{parent.ID, uuid.New()}, false))
	if _, err := store.Get(ctx, parent.ID); err != nil {
		t.Fatalf("failed bulk delete removed a term: %v", err)
	}

	if err := store.BulkDelete(ctx, []uuid.UUID{parent.ID, other.ID}, false); err != nil {
		t.Fatalf("bulk delete: %v", err)
	}
	for _, id := range []uuid.UUID{parent.ID, other.ID} {
		if _, err := store.Get(ctx, id); !errors.Is(err, terms.ErrNotFound) {
			t.Fatalf("deleted term %s get error = %v, want ErrNotFound", id, err)
		}
	}
	if _, err := store.Get(ctx, keep.ID); err != nil {
		t.Fatalf("unlisted term was deleted: %v", err)
	}
	if len(notifier.Calls()) != 1 {
		t.Fatalf("notifier calls = %d, want 1", len(notifier.Calls()))
	}
	for _, want := range []string{"term:" + parent.ID.String(), "term:" + other.ID.String(),
		"term:" + child.ID.String(), "list:post:en"} {
		if !hasTag(notifier.Calls()[0], want) {
			t.Fatalf("bulk delete tags %#v missing %q", notifier.Calls()[0], want)
		}
	}
}

func TestBulkTranslate(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	addLanguage(t, pool, "de")
	notifier := &testdb.Notifier{}
	store := terms.NewStore(pool, notifier)
	parent := createTerm(t, store, validInput(uniqueSlug("parent"), "en"))
	childInput := validInput(uniqueSlug("child"), "en")
	childInput.ParentID = &parent.ID
	child := createTerm(t, store, childInput)
	done := createTerm(t, store, validInput(uniqueSlug("done"), "en"))
	doneDE := validInput(uniqueSlug("done-de"), "de")
	doneDE.TranslationGroup = &done.TranslationGroup
	createTerm(t, store, doneDE)
	notifier.Reset()

	created, err := store.BulkTranslate(ctx, []uuid.UUID{child.ID, parent.ID, done.ID}, "de")
	if err != nil {
		t.Fatalf("bulk translate: %v", err)
	}
	if len(created) != 2 {
		t.Fatalf("created %d terms, want 2 (done already has de)", len(created))
	}
	byGroup := map[uuid.UUID]terms.Term{}
	for _, term := range created {
		if term.Lang != "de" {
			t.Fatalf("created term lang = %q, want de", term.Lang)
		}
		byGroup[term.TranslationGroup] = term
	}
	parentDE, childDE := byGroup[parent.TranslationGroup], byGroup[child.TranslationGroup]
	if parentDE.ID == uuid.Nil || childDE.ID == uuid.Nil {
		t.Fatalf("created %+v, want terms in the parent's and child's groups", created)
	}
	if childDE.Slug != child.Slug || childDE.Name != child.Name || childDE.Taxonomy != child.Taxonomy {
		t.Fatalf("child translation = %+v, want a copy of %+v", childDE, child)
	}
	if childDE.ParentID == nil || *childDE.ParentID != parentDE.ID {
		t.Fatalf("child translation parent = %v, want %s", childDE.ParentID, parentDE.ID)
	}
	if len(notifier.Calls()) != 1 {
		t.Fatalf("notifier calls = %d, want 1", len(notifier.Calls()))
	}
	for _, want := range []string{"list:post:de", "term:" + parent.ID.String(), "term:" + child.ID.String()} {
		if !hasTag(notifier.Calls()[0], want) {
			t.Fatalf("bulk translate tags %#v missing %q", notifier.Calls()[0], want)
		}
	}

	again, err := store.BulkTranslate(ctx, []uuid.UUID{child.ID}, "de")
	if err != nil || len(again) != 0 {
		t.Fatalf("repeat translate = %v, %v, want nothing created", again, err)
	}
	_, err = store.BulkTranslate(ctx, []uuid.UUID{done.ID}, "zz")
	requireValidationError(t, err)
	_, err = store.BulkTranslate(ctx, []uuid.UUID{uuid.New()}, "de")
	requireValidationError(t, err)
}

// A term stored before the seo limit is not copied to more languages.
func TestBulkTranslateRefusesATermOverTheSEOLimit(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	addLanguage(t, pool, "de")
	store := terms.NewStore(pool, &testdb.Notifier{})
	source := createTerm(t, store, validInput(uniqueSlug("large"), "en"))
	if _, err := pool.Exec(ctx, `UPDATE terms SET seo = jsonb_build_object('x', repeat('a', $2)) WHERE id = $1`, source.ID, content.MaxSEOBytes); err != nil {
		t.Fatal(err)
	}
	_, err := store.BulkTranslate(ctx, []uuid.UUID{source.ID}, "de")
	var invalid terms.ValidationError
	if !errors.As(err, &invalid) || invalid.Field != "seo" {
		t.Fatalf("bulk translate = %v, want the seo size refusal", err)
	}
}

func TestBulkTranslateReparentsExistingTranslations(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	addLanguage(t, pool, "de")
	notifier := &testdb.Notifier{}
	store := terms.NewStore(pool, notifier)
	parent := createTerm(t, store, validInput(uniqueSlug("parent"), "en"))
	childInput := validInput(uniqueSlug("child"), "en")
	childInput.ParentID = &parent.ID
	child := createTerm(t, store, childInput)
	orphanDE := validInput(uniqueSlug("child-de"), "de")
	orphanDE.TranslationGroup = &child.TranslationGroup
	childDE := createTerm(t, store, orphanDE)

	otherParentDE := createTerm(t, store, validInput(uniqueSlug("other-parent-de"), "de"))
	adoptedInput := validInput(uniqueSlug("adopted"), "en")
	adoptedInput.ParentID = &parent.ID
	adopted := createTerm(t, store, adoptedInput)
	adoptedDEInput := validInput(uniqueSlug("adopted-de"), "de")
	adoptedDEInput.TranslationGroup = &adopted.TranslationGroup
	adoptedDEInput.ParentID = &otherParentDE.ID
	adoptedDE := createTerm(t, store, adoptedDEInput)
	notifier.Reset()

	created, err := store.BulkTranslate(ctx, []uuid.UUID{child.ID, parent.ID, adopted.ID}, "de")
	if err != nil {
		t.Fatalf("bulk translate: %v", err)
	}
	if len(created) != 1 || created[0].TranslationGroup != parent.TranslationGroup {
		t.Fatalf("created %+v, want only the parent's translation", created)
	}
	got, err := store.Get(ctx, childDE.ID)
	if err != nil {
		t.Fatalf("get child translation: %v", err)
	}
	if got.ParentID == nil || *got.ParentID != created[0].ID {
		t.Fatalf("existing child translation parent = %v, want %s", got.ParentID, created[0].ID)
	}
	if !hasTag(notifier.Tags(), "term:"+childDE.ID.String()) {
		t.Fatalf("tags %#v missing the re-parented child", notifier.Tags())
	}
	got, err = store.Get(ctx, adoptedDE.ID)
	if err != nil {
		t.Fatalf("get adopted translation: %v", err)
	}
	if got.ParentID == nil || *got.ParentID != otherParentDE.ID {
		t.Fatalf("translation with its own parent = %v, want it kept at %s", got.ParentID, otherParentDE.ID)
	}
}
