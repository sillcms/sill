package terms_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/terms"
	"gocms/api/internal/testdb"
)

func uniqueSlug(prefix string) string {
	return prefix + "-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
}

func validInput(slug, lang string) terms.Input {
	return terms.Input{
		Taxonomy:    "category",
		Lang:        lang,
		Slug:        slug,
		Name:        "Category " + slug,
		Description: "A test category",
	}
}

func createEntry(t *testing.T, pool *pgxpool.Pool, store *content.Store, slug string) content.Entry {
	t.Helper()
	entry, err := store.Create(t.Context(), content.Input{
		Type: "post", Slug: slug, Lang: "en", Title: "Entry " + slug,
	}, &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor})
	if err != nil {
		t.Fatalf("create entry: %v", err)
	}
	return entry
}

func hasTag(tags []string, want string) bool {
	for _, tag := range tags {
		if tag == want {
			return true
		}
	}
	return false
}

func requireValidationError(t *testing.T, err error) {
	t.Helper()
	var validation terms.ValidationError
	if !errors.As(err, &validation) {
		t.Fatalf("error = %T %v, want ValidationError", err, err)
	}
}

func TestCreateUpdateValidationAndConflict(t *testing.T) {
	pool := testdb.Open(t)
	notifier := &testdb.Notifier{}
	store := terms.NewStore(pool, notifier)
	ctx := t.Context()

	parent, err := store.Create(ctx, validInput(uniqueSlug("parent"), "en"))
	if err != nil {
		t.Fatalf("create parent: %v", err)
	}
	if parent.TranslationGroup == uuid.Nil {
		t.Fatal("create did not assign a translation group")
	}
	childInput := validInput(uniqueSlug("child"), "en")
	childInput.ParentID = &parent.ID
	child, err := store.Create(ctx, childInput)
	if err != nil {
		t.Fatalf("create child: %v", err)
	}
	if child.ParentID == nil || *child.ParentID != parent.ID {
		t.Fatalf("child parent = %v, want %s", child.ParentID, parent.ID)
	}

	bad := validInput("Bad_Slug", "en")
	if _, err := store.Create(ctx, bad); err == nil {
		t.Fatal("invalid slug accepted")
	} else {
		var validation terms.ValidationError
		if !errors.As(err, &validation) {
			t.Fatalf("invalid slug error = %T %v, want ValidationError", err, err)
		}
	}
	if _, err := store.Create(ctx, validInput(child.Slug, "en")); !errors.Is(err, terms.ErrConflict) {
		t.Fatalf("duplicate error = %v, want ErrConflict", err)
	}

	mismatchedParent := validInput(uniqueSlug("tag-child"), "en")
	mismatchedParent.Taxonomy = "tag"
	mismatchedParent.ParentID = &parent.ID
	if _, err := store.Create(ctx, mismatchedParent); err == nil {
		t.Fatal("cross-taxonomy parent accepted")
	}

	update := validInput(child.Slug, "en")
	update.Name = "Renamed category"
	update.ParentID = &parent.ID
	notifier.Reset()
	updated, _, err := store.Update(ctx, child.ID, update, true)
	if err != nil {
		t.Fatalf("update child: %v", err)
	}
	if updated.Name != "Renamed category" {
		t.Fatalf("updated name = %q", updated.Name)
	}
	if len(notifier.Calls()) != 1 {
		t.Fatalf("rename notifier calls = %d, want 1", len(notifier.Calls()))
	}
	for _, want := range []string{"term:" + child.ID.String(), "list:post:en"} {
		if !hasTag(notifier.Calls()[0], want) {
			t.Fatalf("rename tags %#v missing %q", notifier.Calls()[0], want)
		}
	}
}

func TestUpdateSEOPurgesTermArchive(t *testing.T) {
	pool := testdb.Open(t)
	notifier := &testdb.Notifier{}
	store := terms.NewStore(pool, notifier)
	ctx := t.Context()

	input := validInput(uniqueSlug("seo"), "en")
	input.SEO = json.RawMessage(`{"title":"Archive search title","description":"Archive search description"}`)
	term, err := store.Create(ctx, input)
	if err != nil {
		t.Fatalf("create term with seo: %v", err)
	}
	var seo map[string]string
	if err := json.Unmarshal(term.SEO, &seo); err != nil {
		t.Fatalf("decode stored seo: %v", err)
	}
	if seo["title"] != "Archive search title" || seo["description"] != "Archive search description" {
		t.Fatalf("stored seo = %#v", seo)
	}

	input.SEO = json.RawMessage(`{"title":"Changed search title","description":"Archive search description"}`)
	notifier.Reset()
	updated, _, err := store.Update(ctx, term.ID, input, true)
	if err != nil {
		t.Fatalf("update seo: %v", err)
	}
	if err := json.Unmarshal(updated.SEO, &seo); err != nil {
		t.Fatalf("decode updated seo: %v", err)
	}
	if seo["title"] != "Changed search title" {
		t.Fatalf("updated seo = %#v", seo)
	}
	if len(notifier.Calls()) != 1 || !hasTag(notifier.Calls()[0], "term:"+term.ID.String()) {
		t.Fatalf("seo update notifier calls = %#v, want the term archive tag", notifier.Calls())
	}
}

func TestSetEntryTermsRejectsLanguageMismatchAndNotifiesDiff(t *testing.T) {
	pool := testdb.Open(t)
	if _, err := pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix) VALUES ('de', 'de') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatalf("add de language: %v", err)
	}
	notifier := &testdb.Notifier{}
	store := terms.NewStore(pool, notifier)
	contentStore := content.NewStore(pool, notifier)
	ctx := t.Context()

	english, err := store.Create(ctx, validInput(uniqueSlug("english"), "en"))
	if err != nil {
		t.Fatalf("create english term: %v", err)
	}
	otherEnglish, err := store.Create(ctx, validInput(uniqueSlug("other"), "en"))
	if err != nil {
		t.Fatalf("create second english term: %v", err)
	}
	germanInput := validInput(uniqueSlug("german"), "de")
	germanInput.Taxonomy = "tag"
	german, err := store.Create(ctx, germanInput)
	if err != nil {
		t.Fatalf("create german term: %v", err)
	}
	notifier.Reset()
	entry := createEntry(t, pool, contentStore, uniqueSlug("entry"))

	if err := store.SetEntryTerms(ctx, entry.ID, []uuid.UUID{german.ID}); err == nil {
		t.Fatal("language mismatch accepted")
	} else {
		var validation terms.ValidationError
		if !errors.As(err, &validation) {
			t.Fatalf("language mismatch error = %T %v, want ValidationError", err, err)
		}
	}
	if err := store.SetEntryTerms(ctx, entry.ID, []uuid.UUID{english.ID}); err != nil {
		t.Fatalf("assign draft terms: %v", err)
	}
	if len(notifier.Calls()) != 0 {
		t.Fatalf("draft assignment notifier calls = %d, want 0", len(notifier.Calls()))
	}

	if _, err := contentStore.SetStatus(ctx, entry.ID, "published"); err != nil {
		t.Fatalf("publish entry: %v", err)
	}
	if len(notifier.Calls()) != 1 {
		t.Fatalf("publish notifier calls = %d, want 1", len(notifier.Calls()))
	}
	if !hasTag(notifier.Calls()[0], "term:"+english.ID.String()) {
		t.Fatalf("publish tags %#v missing assigned term tag", notifier.Calls()[0])
	}

	if err := store.SetEntryTerms(ctx, entry.ID, []uuid.UUID{otherEnglish.ID}); err != nil {
		t.Fatalf("replace published entry terms: %v", err)
	}
	if len(notifier.Calls()) != 2 {
		t.Fatalf("term replacement notifier calls = %d, want 2", len(notifier.Calls()))
	}
	last := notifier.Calls()[1]
	for _, want := range []string{"entry:" + entry.ID.String(), "term:" + english.ID.String(), "term:" + otherEnglish.ID.String()} {
		if !hasTag(last, want) {
			t.Fatalf("replacement tags %#v missing %q", last, want)
		}
	}

	assigned, err := store.EntryTerms(ctx, entry.ID)
	if err != nil {
		t.Fatalf("list entry terms: %v", err)
	}
	if len(assigned) != 1 || assigned[0].ID != otherEnglish.ID {
		t.Fatalf("assigned terms = %#v, want only %s", assigned, otherEnglish.ID)
	}
}

func TestDeleteTermRemovesEntryLinks(t *testing.T) {
	pool := testdb.Open(t)
	notifier := &testdb.Notifier{}
	store := terms.NewStore(pool, notifier)
	contentStore := content.NewStore(pool, &testdb.Notifier{})
	ctx := t.Context()

	term, err := store.Create(ctx, validInput(uniqueSlug("delete-me"), "en"))
	if err != nil {
		t.Fatalf("create term: %v", err)
	}
	entry := createEntry(t, pool, contentStore, uniqueSlug("linked-entry"))
	if err := store.SetEntryTerms(ctx, entry.ID, []uuid.UUID{term.ID}); err != nil {
		t.Fatalf("assign term: %v", err)
	}
	notifier.Reset()
	if _, err := store.Delete(ctx, term.ID, false); err != nil {
		t.Fatalf("delete term: %v", err)
	}
	var links int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM entry_terms WHERE term_id = $1`, term.ID).Scan(&links); err != nil {
		t.Fatalf("count links: %v", err)
	}
	if links != 0 {
		t.Fatalf("delete left %d entry links, want 0", links)
	}
	if len(notifier.Calls()) != 1 {
		t.Fatalf("delete notifier calls = %d, want 1", len(notifier.Calls()))
	}
	for _, want := range []string{"term:" + term.ID.String(), "list:post:en"} {
		if !hasTag(notifier.Calls()[0], want) {
			t.Fatalf("delete tags %#v missing %q", notifier.Calls()[0], want)
		}
	}
}

func TestPublicCountsAndEntryListsOnlyIncludePublishedEntries(t *testing.T) {
	pool := testdb.Open(t)
	store := terms.NewStore(pool, &testdb.Notifier{})
	contentStore := content.NewStore(pool, &testdb.Notifier{})
	ctx := t.Context()

	term, err := store.Create(ctx, validInput(uniqueSlug("counted"), "en"))
	if err != nil {
		t.Fatalf("create term: %v", err)
	}
	published := createEntry(t, pool, contentStore, uniqueSlug("published"))
	draft := createEntry(t, pool, contentStore, uniqueSlug("draft"))
	if err := store.SetEntryTerms(ctx, published.ID, []uuid.UUID{term.ID}); err != nil {
		t.Fatalf("assign published-to-be entry: %v", err)
	}
	if err := store.SetEntryTerms(ctx, draft.ID, []uuid.UUID{term.ID}); err != nil {
		t.Fatalf("assign draft entry: %v", err)
	}
	live, err := contentStore.SetStatus(ctx, published.ID, "published")
	if err != nil {
		t.Fatalf("publish entry: %v", err)
	}

	list, _, err := store.ListPublicKeyset(ctx, "category", "en", 100, nil)
	if err != nil {
		t.Fatalf("ListPublicKeyset: %v", err)
	}
	var counted *terms.CountedTerm
	for i := range list {
		if list[i].ID == term.ID {
			counted = &list[i]
		}
	}
	if counted == nil {
		t.Fatal("term missing from public list")
	}
	if counted.Count != 1 {
		t.Fatalf("public count = %d, want only the one published entry", counted.Count)
	}

	publishAt := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	if _, err := pool.Exec(ctx, `UPDATE entries SET publish_at = $2 WHERE id = $1`, published.ID, publishAt); err != nil {
		t.Fatalf("set publish_at: %v", err)
	}
	entries, _, err := store.ListEntriesKeyset(ctx, term.ID, 100, 0, nil)
	if err != nil {
		t.Fatalf("ListEntriesKeyset: %v", err)
	}
	if len(entries) != 1 || entries[0].ID != published.ID {
		t.Fatalf("term entries = %#v, want only published entry %s", entries, published.ID)
	}
	if entries[0].Version != live.Version {
		t.Fatalf("term entry version = %d, want %d", entries[0].Version, live.Version)
	}
	if entries[0].PublishAt == nil || !entries[0].PublishAt.Equal(publishAt) {
		t.Fatalf("term entry publish_at = %v, want %v", entries[0].PublishAt, publishAt)
	}
	page, _, err := store.ListEntriesKeyset(ctx, term.ID, 10, 0, nil)
	if err != nil {
		t.Fatalf("ListEntriesKeyset: %v", err)
	}
	if len(page) != 1 || page[0].Version != live.Version {
		t.Fatalf("keyset term entries = %#v, want version %d", page, live.Version)
	}
	_, _, summaries, err := contentStore.GetPublished(ctx, published.Type, published.Lang, published.Slug, content.Fallback{})
	if err != nil {
		t.Fatalf("GetPublished: %v", err)
	}
	if len(summaries) != 1 || summaries[0].ID != term.ID || summaries[0].Slug != term.Slug || summaries[0].Name != term.Name {
		t.Fatalf("entry term summaries = %#v, want term %s", summaries, term.ID)
	}
}

func TestUpdateRejectsIdentityChangeWhenEntriesOrChildrenUseTerm(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	if _, err := pool.Exec(ctx, `INSERT INTO languages (code, url_prefix) VALUES ('de', 'de') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatalf("add de language: %v", err)
	}
	notifier := &testdb.Notifier{}
	store := terms.NewStore(pool, notifier)
	contentStore := content.NewStore(pool, notifier)

	linked, err := store.Create(ctx, validInput(uniqueSlug("linked"), "en"))
	if err != nil {
		t.Fatalf("create linked term: %v", err)
	}
	entry := createEntry(t, pool, contentStore, uniqueSlug("linked-entry"))
	if err := store.SetEntryTerms(ctx, entry.ID, []uuid.UUID{linked.ID}); err != nil {
		t.Fatalf("assign linked term: %v", err)
	}
	if _, _, err := store.Update(ctx, linked.ID, validInput(linked.Slug, "de"), true); err == nil {
		t.Fatal("language change with linked entries accepted")
	} else {
		requireValidationError(t, err)
	}

	parent, err := store.Create(ctx, validInput(uniqueSlug("parent"), "en"))
	if err != nil {
		t.Fatalf("create parent: %v", err)
	}
	childInput := validInput(uniqueSlug("child"), "en")
	childInput.ParentID = &parent.ID
	if _, err := store.Create(ctx, childInput); err != nil {
		t.Fatalf("create child: %v", err)
	}
	parentUpdate := validInput(parent.Slug, "en")
	parentUpdate.Taxonomy = "tag"
	if _, _, err := store.Update(ctx, parent.ID, parentUpdate, true); err == nil {
		t.Fatal("taxonomy change with child terms accepted")
	} else {
		requireValidationError(t, err)
	}

	free, err := store.Create(ctx, validInput(uniqueSlug("free"), "en"))
	if err != nil {
		t.Fatalf("create unlinked term: %v", err)
	}
	notifier.Reset()
	if _, _, err := store.Update(ctx, free.ID, validInput(free.Slug, "de"), true); err != nil {
		t.Fatalf("move unlinked term language: %v", err)
	}
	if len(notifier.Calls()) != 1 {
		t.Fatalf("language move notifier calls = %d, want 1", len(notifier.Calls()))
	}
	for _, want := range []string{"list:post:de", "list:post:en"} {
		if !hasTag(notifier.Calls()[0], want) {
			t.Fatalf("language move tags %#v missing %q", notifier.Calls()[0], want)
		}
	}
}

func TestUpdateRejectsParentCycle(t *testing.T) {
	pool := testdb.Open(t)
	store := terms.NewStore(pool, &testdb.Notifier{})
	ctx := t.Context()

	parent, err := store.Create(ctx, validInput(uniqueSlug("cycle-parent"), "en"))
	if err != nil {
		t.Fatalf("create parent: %v", err)
	}
	childInput := validInput(uniqueSlug("cycle-child"), "en")
	childInput.ParentID = &parent.ID
	child, err := store.Create(ctx, childInput)
	if err != nil {
		t.Fatalf("create child: %v", err)
	}

	update := validInput(parent.Slug, "en")
	update.ParentID = &child.ID
	if _, _, err := store.Update(ctx, parent.ID, update, true); err == nil {
		t.Fatal("parent cycle accepted")
	} else {
		requireValidationError(t, err)
	}
	unchanged, err := store.Get(ctx, parent.ID)
	if err != nil {
		t.Fatalf("get parent: %v", err)
	}
	if unchanged.ParentID != nil {
		t.Fatalf("parent after rejected update = %v, want nil", unchanged.ParentID)
	}
}

func TestPublicReadsIgnoreMismatchedEntryLanguage(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	if _, err := pool.Exec(ctx, `INSERT INTO languages (code, url_prefix) VALUES ('de', 'de') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatalf("add de language: %v", err)
	}
	store := terms.NewStore(pool, &testdb.Notifier{})
	contentStore := content.NewStore(pool, &testdb.Notifier{})

	term, err := store.Create(ctx, validInput(uniqueSlug("guarded"), "en"))
	if err != nil {
		t.Fatalf("create term: %v", err)
	}
	entry := createEntry(t, pool, contentStore, uniqueSlug("guarded-entry"))
	if err := store.SetEntryTerms(ctx, entry.ID, []uuid.UUID{term.ID}); err != nil {
		t.Fatalf("assign term: %v", err)
	}
	if _, err := contentStore.SetStatus(ctx, entry.ID, "published"); err != nil {
		t.Fatalf("publish entry: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE entries SET lang = 'de' WHERE id = $1`, entry.ID); err != nil {
		t.Fatalf("corrupt entry language fixture: %v", err)
	}

	list, _, err := store.ListPublicKeyset(ctx, "category", "en", 100, nil)
	if err != nil {
		t.Fatalf("ListPublicKeyset: %v", err)
	}
	for _, counted := range list {
		if counted.ID == term.ID && counted.Count != 0 {
			t.Fatalf("mismatched entry counted %d times, want 0", counted.Count)
		}
	}
	entries, _, err := store.ListEntriesKeyset(ctx, term.ID, 100, 0, nil)
	if err != nil {
		t.Fatalf("ListEntriesKeyset: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("mismatched entries = %#v, want none", entries)
	}
	_, _, summaries, err := contentStore.GetPublished(ctx, entry.Type, "de", entry.Slug, content.Fallback{})
	if err != nil {
		t.Fatalf("GetPublished: %v", err)
	}
	if len(summaries) != 0 {
		t.Fatalf("mismatched summaries = %#v, want none", summaries)
	}
}

func TestTermsLangForeignKeyHasIndex(t *testing.T) {
	pool := testdb.Open(t)
	var indexed bool
	err := pool.QueryRow(context.Background(), `SELECT EXISTS (
		SELECT 1 FROM pg_index i
		JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = i.indkey[0]
		WHERE i.indrelid = 'terms'::regclass AND a.attname = 'lang')`).Scan(&indexed)
	if err != nil {
		t.Fatalf("query indexes: %v", err)
	}
	if !indexed {
		t.Fatal("terms.lang has no index that starts with it")
	}
}

func TestSetEntryTermsRejectsTooManyAndUnknownIDs(t *testing.T) {
	pool := testdb.Open(t)
	store := terms.NewStore(pool, &testdb.Notifier{})
	contentStore := content.NewStore(pool, &testdb.Notifier{})
	ctx := t.Context()
	entry := createEntry(t, pool, contentStore, uniqueSlug("entry"))

	many := make([]uuid.UUID, 101)
	for i := range many {
		many[i] = uuid.New()
	}
	for name, ids := range map[string][]uuid.UUID{"101 ids": many, "unknown id": {uuid.New()}} {
		err := store.SetEntryTerms(ctx, entry.ID, ids)
		var validation terms.ValidationError
		if !errors.As(err, &validation) {
			t.Fatalf("%s: error = %T %v, want ValidationError", name, err, err)
		}
	}
}

// The handler authorises on a read outside the write transaction, so an editor
// can publish while the write waits for the row: the committed state decides.
func TestSetEntryTermsDuringEditorPublishIsRefused(t *testing.T) {
	pool := testdb.Open(t)
	notify := &testdb.Notifier{}
	contentStore, termStore := content.NewStore(pool, notify), terms.NewStore(pool, notify)
	ctx := t.Context()
	contributor := &auth.User{ID: testdb.User(t, pool, "contributor"), Role: auth.RoleContributor}
	entry, err := contentStore.Create(ctx, content.Input{Type: "post", Slug: uniqueSlug("terms-race"), Lang: "en", Title: "Draft"}, contributor)
	if err != nil {
		t.Fatal(err)
	}
	term, err := termStore.Create(ctx, validInput(uniqueSlug("terms-race"), "en"))
	if err != nil {
		t.Fatal(err)
	}
	if err := termStore.SetEntryTermsBy(ctx, entry.ID, []uuid.UUID{term.ID}, "", contributor); err != nil {
		t.Fatalf("contributor sets the terms of their own draft: %v", err)
	}
	calls := len(notify.Calls())
	err = testdb.ChangeDuring(t, pool, func() error {
		return termStore.SetEntryTermsBy(ctx, entry.ID, []uuid.UUID{}, "", contributor)
	}, `UPDATE entries SET status = 'published', published_at = now() WHERE id = $1`, entry.ID)
	if !errors.Is(err, content.ErrForbidden) {
		t.Errorf("set terms during the publish = %v, want content.ErrForbidden", err)
	}
	list, err := termStore.EntryTerms(ctx, entry.ID)
	if err != nil || len(list) != 1 || list[0].ID != term.ID {
		t.Errorf("terms after the refused write = %+v, %v, want the one term kept", list, err)
	}
	if len(notify.Calls()) != calls {
		t.Error("the refused write queued a deploy")
	}
}
