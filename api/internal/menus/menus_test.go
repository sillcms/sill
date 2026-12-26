package menus

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/testdb"
)

func urlPtr(s string) *string { return &s }

func entryPtr(id uuid.UUID) *uuid.UUID { return &id }

func validItem(label string) Item {
	return Item{Label: label, URL: urlPtr("/" + label + "/")}
}

func TestInputValidation(t *testing.T) {
	entryID := uuid.New()
	both := entryPtr(entryID)
	url := "https://example.com/path"

	threeLevels := Item{Label: "root", URL: urlPtr("/root/"), Children: []Item{
		{Label: "child", URL: urlPtr("/child/"), Children: []Item{
			{Label: "grandchild", URL: urlPtr("/grandchild/"), Children: []Item{}},
		}},
	}}
	fourLevels := Item{Label: "root", URL: urlPtr("/root/"), Children: []Item{
		{Label: "child", URL: urlPtr("/child/"), Children: []Item{
			{Label: "grandchild", URL: urlPtr("/grandchild/"), Children: []Item{
				{Label: "great-grandchild", URL: urlPtr("/great-grandchild/")},
			}},
		}},
	}}

	many := make([]Item, MaxItems+1)
	for i := range many {
		many[i] = validItem("item")
	}

	tests := []struct {
		name string
		in   Input
		ok   bool
	}{
		{"empty menu", Input{Name: "Main"}, true},
		{"three levels", Input{Name: "Main", Items: []Item{threeLevels}}, true},
		{"four levels", Input{Name: "Main", Items: []Item{fourLevels}}, false},
		{"too many items", Input{Name: "Main", Items: many}, false},
		{"heading without target", Input{Name: "Main", Items: []Item{{Label: "Group", Children: []Item{validItem("x")}}}}, true},
		{"heading with url", Input{Name: "Main", Items: []Item{{Label: "Group", Kind: KindHeading, URL: urlPtr("/x/")}}}, false},
		{"url kind without url", Input{Name: "Main", Items: []Item{{Label: "Broken", Kind: KindURL}}}, false},
		{"entry kind with url", Input{Name: "Main", Items: []Item{{Label: "Broken", Kind: KindEntry, URL: urlPtr("/x/")}}}, false},
		{"deleted entry kept", Input{Name: "Main", Items: []Item{{Label: "Gone", Kind: KindEntry}}}, true},
		{"unknown kind", Input{Name: "Main", Items: []Item{{Label: "Odd", Kind: "button"}}}, false},
		{"500 character description", Input{Name: "Main", Description: strings.Repeat("d", 500)}, true},
		{"500 Hebrew character description", Input{Name: "Main", Description: strings.Repeat("ש", 500)}, true},
		{"long description", Input{Name: "Main", Description: strings.Repeat("d", 501)}, false},
		{"both targets", Input{Name: "Main", Items: []Item{{Label: "Broken", EntryID: both, URL: &url}}}, false},
		{"bad url", Input{Name: "Main", Items: []Item{{Label: "Broken", URL: urlPtr("not-a-path-or-url")}}}, false},
		{"backslash url", Input{Name: "Main", Items: []Item{{Label: "Broken", URL: urlPtr("/\\evil.com")}}}, false},
		{"empty label", Input{Name: "Main", Items: []Item{{Label: " ", URL: urlPtr("/x/")}}}, false},
		{"empty name", Input{Name: "", Items: []Item{validItem("x")}}, false},
		{"200 character name", Input{Name: strings.Repeat("n", 200)}, true},
		{"long name", Input{Name: strings.Repeat("n", 201)}, false},
		{"200 character label", Input{Name: "Main", Items: []Item{{Label: strings.Repeat("l", 200), URL: urlPtr("/x/")}}}, true},
		{"long label", Input{Name: "Main", Items: []Item{{Label: strings.Repeat("l", 201), URL: urlPtr("/x/")}}}, false},
		{"2000 character url", Input{Name: "Main", Items: []Item{{Label: "x", URL: urlPtr("/" + strings.Repeat("u", 1999))}}}, true},
		{"long url", Input{Name: "Main", Items: []Item{{Label: "x", URL: urlPtr("/" + strings.Repeat("u", 2000))}}}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.in.validate()
			if tt.ok && err != nil {
				t.Fatalf("validate() unexpected error: %v", err)
			}
			if !tt.ok {
				var validation ValidationError
				if !errors.As(err, &validation) {
					t.Fatalf("validate() error = %T %v, want ValidationError", err, err)
				}
			}
		})
	}

	if err := validateLocation("header"); err != nil {
		t.Fatalf("valid location rejected: %v", err)
	}
	for _, location := range []string{"", "Header", "header_menu", "bad/slash"} {
		if err := validateLocation(location); err == nil {
			t.Errorf("invalid location %q accepted", location)
		}
	}
}

func insertEntry(t *testing.T, pool *pgxpool.Pool, typ, slug, lang, status string) uuid.UUID {
	t.Helper()
	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO entries (id, type, slug, lang, translation_group, status, title, published_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, CASE WHEN $6 = 'published' THEN now() ELSE NULL END)`,
		id, typ, slug, lang, uuid.New(), status, "Menu fixture"); err != nil {
		t.Fatalf("insert entry: %v", err)
	}
	return id
}

func TestPutGetReplaceAndDelete(t *testing.T) {
	pool := testdb.Open(t)
	notify := &testdb.Notifier{}
	store := NewStore(pool, notify)
	ctx := t.Context()
	about := insertEntry(t, pool, "page", "about", "en", "published")
	contact := insertEntry(t, pool, "page", "contact", "en", "published")

	in := Input{Name: "Header", Items: []Item{
		{Label: "About", EntryID: entryPtr(about), Children: []Item{
			{Label: "Contact", EntryID: entryPtr(contact), Children: []Item{
				{Label: "External", URL: urlPtr("https://example.com"), NewTab: true},
			}},
		}},
		{Label: "Home", URL: urlPtr("/")},
	}}
	created, err := store.Put(ctx, "header", "en", in)
	if err != nil {
		t.Fatalf("put: %v", err)
	}
	if created.ID == uuid.Nil || created.Location != "header" || created.Lang != "en" || created.Name != "Header" {
		t.Fatalf("unexpected menu: %+v", created)
	}
	if len(created.Items) != 2 || created.Items[0].Position != 0 || created.Items[1].Position != 1 {
		t.Fatalf("unexpected root order/positions: %+v", created.Items)
	}
	if created.Items[0].ParentID != nil {
		t.Fatalf("root item has parent %v", created.Items[0].ParentID)
	}
	child := created.Items[0].Children[0]
	if child.ParentID == nil || *child.ParentID != created.Items[0].ID || child.Position != 0 {
		t.Fatalf("unexpected child parent/position: %+v", child)
	}
	if len(child.Children) != 1 || child.Children[0].ParentID == nil || *child.Children[0].ParentID != child.ID {
		t.Fatalf("unexpected grandchild: %+v", child.Children)
	}
	if len(notify.Calls()) != 1 || len(notify.Calls()[0]) != 1 || notify.Calls()[0][0] != "site" {
		t.Fatalf("notification calls/tags = %d %#v, want one site tag", len(notify.Calls()), notify.Calls())
	}

	got, err := store.Get(ctx, created.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if len(got.Items) != 2 || len(got.Items[0].Children) != 1 || len(got.Items[0].Children[0].Children) != 1 {
		t.Fatalf("get did not rebuild the nested tree: %+v", got.Items)
	}
	list, err := store.List(ctx)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(list) != 1 || list[0].ID != created.ID || len(list[0].Items) != 2 {
		t.Fatalf("unexpected list: %+v", list)
	}

	missingEntry := uuid.New()
	if _, err := store.Put(ctx, "header", "en", Input{Name: "Broken", Items: []Item{{Label: "Missing", EntryID: entryPtr(missingEntry)}}}); err == nil {
		t.Fatal("replace with an unknown entry succeeded")
	}
	stillOld, err := store.Get(ctx, created.ID)
	if err != nil {
		t.Fatalf("get after failed replacement: %v", err)
	}
	if stillOld.Name != "Header" || len(stillOld.Items) != 2 || len(stillOld.Items[0].Children) != 1 {
		t.Fatalf("failed replacement was not rolled back: %+v", stillOld)
	}
	if len(notify.Calls()) != 1 {
		t.Fatalf("failed replacement called notifier %d times, want still 1", len(notify.Calls()))
	}

	oldRootID := created.Items[0].ID
	replacement := Input{Name: "Replacement", Items: []Item{{Label: "Only", URL: urlPtr("/only/")}}}
	replaced, err := store.Put(ctx, "header", "en", replacement)
	if err != nil {
		t.Fatalf("replace: %v", err)
	}
	if replaced.ID != created.ID || replaced.Name != "Replacement" || len(replaced.Items) != 1 {
		t.Fatalf("unexpected replacement: %+v", replaced)
	}
	var rows int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM menu_items WHERE menu_id = $1`, created.ID).Scan(&rows); err != nil {
		t.Fatalf("count replacement rows: %v", err)
	}
	if rows != 1 {
		t.Fatalf("replacement left %d rows, want 1", rows)
	}
	var oldRows int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM menu_items WHERE id = $1`, oldRootID).Scan(&oldRows); err != nil {
		t.Fatalf("count old row: %v", err)
	}
	if oldRows != 0 {
		t.Fatal("replacing the menu did not remove an old item")
	}
	if len(notify.Calls()) != 2 {
		t.Fatalf("notifier calls after replace = %d, want 2", len(notify.Calls()))
	}

	if _, err := store.Delete(ctx, created.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if len(notify.Calls()) != 3 {
		t.Fatalf("notifier calls after delete = %d, want 3", len(notify.Calls()))
	}
	if _, err := store.Get(ctx, created.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("get deleted error = %v, want ErrNotFound", err)
	}
	var menuRows, itemRows int
	if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM menus), (SELECT count(*) FROM menu_items)`).Scan(&menuRows, &itemRows); err != nil {
		t.Fatalf("count cascade rows: %v", err)
	}
	if menuRows != 0 || itemRows != 0 {
		t.Fatalf("delete left %d menus and %d items", menuRows, itemRows)
	}
}

func TestPublicMenuLeavesOutEntriesWithoutAPage(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool, &testdb.Notifier{})
	page := insertEntry(t, pool, "page", "about", "en", "published")
	// No declared type has the key, as after a type was removed from the model.
	pageless := insertEntry(t, pool, "retired-type", "ada", "en", "published")
	if _, err := store.Put(t.Context(), "header", "en", Input{Name: "Header", Items: []Item{
		{Label: "Ada", EntryID: entryPtr(pageless)},
		{Label: "About", EntryID: entryPtr(page)},
	}}); err != nil {
		t.Fatal(err)
	}
	public, err := store.Public(t.Context(), "header", "en")
	if err != nil {
		t.Fatal(err)
	}
	if len(public.Items) != 1 || public.Items[0].Href != "/about/" {
		t.Errorf("public items = %+v, want only the page: the other entry has no address", public.Items)
	}
}

func TestMenuLinksAHomepageToTheLanguageRoot(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool, &testdb.Notifier{})
	home := insertEntry(t, pool, "page", "about", "en", "published")
	other := insertEntry(t, pool, "post", "hello", "en", "published")
	if _, err := pool.Exec(t.Context(), `INSERT INTO site_language_settings (lang, home_entry_id) VALUES ('en', $1)
		ON CONFLICT (lang) DO UPDATE SET home_entry_id = EXCLUDED.home_entry_id`, home); err != nil {
		t.Fatal(err)
	}
	saved, err := store.Put(t.Context(), "header", "en", Input{Name: "Header", Items: []Item{
		{Label: "About", EntryID: entryPtr(home)},
		{Label: "Hello", EntryID: entryPtr(other)},
	}})
	if err != nil {
		t.Fatal(err)
	}
	public, err := store.Public(t.Context(), "header", "en")
	if err != nil {
		t.Fatal(err)
	}
	for name, items := range map[string][]Item{"admin": saved.Items, "public": public.Items} {
		if len(items) != 2 || items[0].Href != "/" || items[1].Href != "/blog/hello/" {
			t.Errorf("%s items = %+v, want the homepage at / and the post at its own address", name, items)
		}
	}
}

func TestMenuNeverLinksASwitchedOffLanguageToTheSiteHomepage(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool, &testdb.Notifier{})
	testdb.RemoveLanguages(t, pool, "de")
	if _, err := pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix, active) VALUES ('de', 'de', false)`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { testdb.RemoveLanguages(t, pool, "de") })
	chosen := insertEntry(t, pool, "page", "ueber", "de", "published")
	slugHome := insertEntry(t, pool, "page", "home", "de", "published")
	if _, err := pool.Exec(t.Context(), `INSERT INTO site_language_settings (lang, home_entry_id) VALUES ('de', $1)`, chosen); err != nil {
		t.Fatal(err)
	}
	saved, err := store.Put(t.Context(), "header", "en", Input{Name: "Header", Items: []Item{
		{Label: "Chosen in the settings", EntryID: entryPtr(chosen)},
		{Label: "With slug home", EntryID: entryPtr(slugHome)},
	}})
	if err != nil {
		t.Fatal(err)
	}
	public, err := store.Public(t.Context(), "header", "en")
	if err != nil {
		t.Fatal(err)
	}
	for name, items := range map[string][]Item{"admin": saved.Items, "public": public.Items} {
		if len(items) != 2 || items[0].Href != "/de/ueber/" || items[1].Href != "/de/" {
			t.Errorf("%s items = %+v, want both under the language's own prefix", name, items)
		}
	}
}

func TestPublicTreeHidesUnpublishedEntriesAndResolvesHrefs(t *testing.T) {
	pool := testdb.Open(t)
	notify := &testdb.Notifier{}
	store := NewStore(pool, notify)
	ctx := t.Context()
	if _, err := pool.Exec(ctx, `INSERT INTO languages (code, url_prefix) VALUES ('de', 'de') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatalf("insert german language: %v", err)
	}
	published := insertEntry(t, pool, "page", "published-page", "en", "published")
	german := insertEntry(t, pool, "page", "german-page", "de", "published")
	draft := insertEntry(t, pool, "page", "draft-page", "en", "draft")
	childPublished := insertEntry(t, pool, "post", "child-published", "en", "published")

	_, err := store.Put(ctx, "header", "en", Input{Name: "Header", Items: []Item{
		{Label: "Published", EntryID: entryPtr(published), Children: []Item{
			{Label: "Draft child", EntryID: entryPtr(draft)},
		}},
		{Label: "Draft parent", EntryID: entryPtr(draft), Children: []Item{
			{Label: "Published child", EntryID: entryPtr(childPublished)},
		}},
		{Label: "External", URL: urlPtr("https://example.com/external"), NewTab: true},
		{Label: "German", EntryID: entryPtr(german)},
	}})
	if err != nil {
		t.Fatalf("put: %v", err)
	}

	public, err := store.Public(ctx, "header", "en")
	if err != nil {
		t.Fatalf("public: %v", err)
	}
	if public.ID == nil || len(public.Items) != 3 {
		t.Fatalf("unexpected public tree: %+v", public)
	}
	first := public.Items[0]
	if first.Label != "Published" || first.Href != "/published-page/" {
		t.Fatalf("published item = %+v, want href /published-page/", first)
	}
	if len(first.Children) != 0 {
		t.Fatalf("draft child remained public: %+v", first.Children)
	}
	for _, item := range public.Items {
		if item.Label == "Draft parent" {
			t.Fatalf("draft parent remained public: %+v", item)
		}
	}
	external := public.Items[1]
	if external.Label != "External" || external.Href != "https://example.com/external" || !external.NewTab {
		t.Fatalf("unexpected external item: %+v", external)
	}
	germanItem := public.Items[2]
	if germanItem.Label != "German" || germanItem.Href != "/de/german-page/" {
		t.Fatalf("prefixed language href = %+v, want /de/german-page/", germanItem)
	}

	unknown, err := store.Public(ctx, "footer", "en")
	if err != nil {
		t.Fatalf("unknown public menu: %v", err)
	}
	if unknown.ID != nil || unknown.Location != "footer" || unknown.Lang != "en" || len(unknown.Items) != 0 {
		t.Fatalf("unknown menu is not an empty tree: %+v", unknown)
	}
}

func TestDeletedEntryLeavesBrokenItem(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool, &testdb.Notifier{})
	ctx := t.Context()
	about := insertEntry(t, pool, "page", "about", "en", "draft")

	created, err := store.Put(ctx, "header", "en", Input{Name: "Header", Description: "Shown in the header", Items: []Item{
		{Label: "About", EntryID: entryPtr(about), Children: []Item{
			{Label: "Home", URL: urlPtr("/")},
		}},
		{Label: "Group", Children: []Item{{Label: "Docs", URL: urlPtr("/docs/")}}},
	}})
	if err != nil {
		t.Fatalf("put: %v", err)
	}
	first := created.Items[0]
	if first.Kind != KindEntry || first.Href != "/about/" || first.Entry == nil ||
		first.Entry.Title != "Menu fixture" || first.Entry.Status != "draft" || first.EntryDeleted {
		t.Fatalf("resolved entry item = %+v (entry %+v)", first, first.Entry)
	}
	if created.Description != "Shown in the header" || created.Items[1].Kind != KindHeading || created.Items[1].Href != "" {
		t.Fatalf("unexpected description or heading: %q %+v", created.Description, created.Items[1])
	}

	if _, err := pool.Exec(ctx, `DELETE FROM entries WHERE id = $1`, about); err != nil {
		t.Fatalf("delete entry: %v", err)
	}
	got, err := store.Get(ctx, created.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if len(got.Items) != 2 {
		t.Fatalf("deleting the entry removed menu items: %+v", got.Items)
	}
	broken := got.Items[0]
	if broken.Label != "About" || broken.Kind != KindEntry || broken.EntryID != nil || !broken.EntryDeleted ||
		broken.Href != "" || broken.Entry != nil || len(broken.Children) != 1 {
		t.Fatalf("broken item = %+v", broken)
	}

	// Saving the menu back unchanged keeps the item flagged.
	resaved, err := store.Put(ctx, "header", "en", Input{Name: got.Name, Description: got.Description, Items: got.Items})
	if err != nil {
		t.Fatalf("resave: %v", err)
	}
	if !resaved.Items[0].EntryDeleted || resaved.Items[0].Kind != KindEntry {
		t.Fatalf("resaved broken item = %+v", resaved.Items[0])
	}

	public, err := store.Public(ctx, "header", "en")
	if err != nil {
		t.Fatalf("public: %v", err)
	}
	if len(public.Items) != 1 || public.Items[0].Label != "Group" || len(public.Items[0].Children) != 1 {
		t.Fatalf("public tree = %+v, want only the heading and its child", public.Items)
	}
}

func TestCopyFromRetargetsTranslations(t *testing.T) {
	pool := testdb.Open(t)
	notify := &testdb.Notifier{}
	store := NewStore(pool, notify)
	ctx := t.Context()
	if _, err := pool.Exec(ctx, `INSERT INTO languages (code, url_prefix) VALUES ('fr', 'fr') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatalf("insert french language: %v", err)
	}
	group := uuid.New()
	insert := func(slug, lang string) uuid.UUID {
		t.Helper()
		id := uuid.New()
		if _, err := pool.Exec(ctx, `INSERT INTO entries (id, type, slug, lang, translation_group, status, title, published_at)
			VALUES ($1, 'page', $2, $3, $4, 'published', 'Copy fixture', now())`, id, slug, lang, group); err != nil {
			t.Fatalf("insert entry: %v", err)
		}
		return id
	}
	aboutEN := insert("about", "en")
	aboutFR := insert("a-propos", "fr")
	untranslated := insertEntry(t, pool, "page", "only-english", "en", "published")

	if _, err := store.Put(ctx, "header", "en", Input{Name: "Header", Description: "Top", Items: []Item{
		{Label: "Group", Children: []Item{
			{Label: "About", EntryID: entryPtr(aboutEN)},
			{Label: "English only", EntryID: entryPtr(untranslated)},
		}},
		{Label: "External", URL: urlPtr("https://example.com")},
	}}); err != nil {
		t.Fatalf("put: %v", err)
	}
	calls := len(notify.Calls())

	copied, err := store.CopyFrom(ctx, "header", "fr", "en")
	if err != nil {
		t.Fatalf("copy: %v", err)
	}
	if copied.Lang != "fr" || copied.Name != "Header" || copied.Description != "Top" || len(copied.Items) != 2 {
		t.Fatalf("unexpected copy: %+v", copied)
	}
	children := copied.Items[0].Children
	if copied.Items[0].Kind != KindHeading || len(children) != 2 {
		t.Fatalf("copied heading = %+v", copied.Items[0])
	}
	if children[0].EntryID == nil || *children[0].EntryID != aboutFR || children[0].Href != "/fr/a-propos/" {
		t.Fatalf("translated link = %+v, want the French entry", children[0])
	}
	if children[1].EntryID == nil || *children[1].EntryID != untranslated {
		t.Fatalf("untranslated link = %+v, want the source entry", children[1])
	}
	if copied.Items[1].URL == nil || *copied.Items[1].URL != "https://example.com" {
		t.Fatalf("copied url item = %+v", copied.Items[1])
	}
	if len(notify.Calls()) != calls+1 {
		t.Fatalf("copy notified %d times, want 1", len(notify.Calls())-calls)
	}

	if _, err := store.CopyFrom(ctx, "header", "fr", "en"); !errors.Is(err, ErrConflict) {
		t.Fatalf("copy onto an existing menu error = %v, want ErrConflict", err)
	}
	if _, err := store.CopyFrom(ctx, "footer", "fr", "en"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("copy of a missing menu error = %v, want ErrNotFound", err)
	}
	for _, tc := range []struct{ lang, source, field string }{
		{"zz", "en", "lang"},
		{"fr", "zz", "source_lang"},
	} {
		var validation ValidationError
		_, err := store.CopyFrom(ctx, "header", tc.lang, tc.source)
		if !errors.As(err, &validation) || validation.Field != tc.field {
			t.Fatalf("copy %s from %s error = %v, want a ValidationError on %s", tc.lang, tc.source, err, tc.field)
		}
	}
}

func TestCopyFromWaitsForSourceReplacement(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool, &testdb.Notifier{})
	ctx := t.Context()
	if _, err := pool.Exec(ctx, `INSERT INTO languages (code, url_prefix) VALUES ('fr', 'fr') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatalf("insert french language: %v", err)
	}
	src, err := store.Put(ctx, "header", "en", Input{Name: "Old", Items: []Item{validItem("old")}})
	if err != nil {
		t.Fatalf("put: %v", err)
	}

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `UPDATE menus SET name = 'New' WHERE id = $1`, src.ID); err != nil {
		t.Fatalf("update source: %v", err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM menu_items WHERE menu_id = $1`, src.ID); err != nil {
		t.Fatalf("delete source items: %v", err)
	}

	type result struct {
		m   Menu
		err error
	}
	done := make(chan result, 1)
	go func() {
		m, err := store.CopyFrom(ctx, "header", "fr", "en")
		done <- result{m, err}
	}()
	select {
	case r := <-done:
		t.Fatalf("copy finished while the source was being replaced: %+v %v", r.m, r.err)
	case <-time.After(300 * time.Millisecond):
	}
	for i, label := range []string{"new-a", "new-b"} {
		if _, err := tx.Exec(ctx, `INSERT INTO menu_items (id, menu_id, position, label, kind, url) VALUES ($1, $2, $3, $4, 'url', $5)`,
			uuid.New(), src.ID, i, label, "/"+label+"/"); err != nil {
			t.Fatalf("insert source item: %v", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit: %v", err)
	}
	r := <-done
	if r.err != nil {
		t.Fatalf("copy: %v", r.err)
	}
	if r.m.Name != "New" || len(r.m.Items) != 2 || r.m.Items[0].Label != "new-a" {
		t.Fatalf("copy = %q %+v, want the replaced menu", r.m.Name, r.m.Items)
	}
}
