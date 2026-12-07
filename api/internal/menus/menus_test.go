package menus

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/testdb"
)

type captureNotifier struct {
	calls int
	tags  [][]string
}

func (n *captureNotifier) PublicContentChangedTx(_ context.Context, _ pgx.Tx, tags []string) error {
	n.calls++
	n.tags = append(n.tags, append([]string{}, tags...))
	return nil
}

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
		{"neither target", Input{Name: "Main", Items: []Item{{Label: "Broken"}}}, false},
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
	notify := &captureNotifier{}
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
	if notify.calls != 1 || len(notify.tags) != 1 || len(notify.tags[0]) != 1 || notify.tags[0][0] != "site" {
		t.Fatalf("notification calls/tags = %d %#v, want one site tag", notify.calls, notify.tags)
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
	if notify.calls != 1 {
		t.Fatalf("failed replacement called notifier %d times, want still 1", notify.calls)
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
	if notify.calls != 2 {
		t.Fatalf("notifier calls after replace = %d, want 2", notify.calls)
	}

	if err := store.Delete(ctx, created.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if notify.calls != 3 {
		t.Fatalf("notifier calls after delete = %d, want 3", notify.calls)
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

func TestPublicTreeHidesUnpublishedEntriesAndResolvesHrefs(t *testing.T) {
	pool := testdb.Open(t)
	notify := &captureNotifier{}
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
