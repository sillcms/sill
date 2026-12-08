package content

import (
	"context"
	"testing"

	"github.com/google/uuid"
)

func TestMenuEntryNavigationChangesTagSite(t *testing.T) {
	pool := testPool(t)
	notify := &countingNotifier{}
	contentStore := NewStore(pool, notify)
	ctx := context.Background()
	unique := token()
	oldSlug := "menu-old-" + unique
	newSlug := "menu-new-" + unique

	entry, err := createAs(t, contentStore, pool, Input{
		Type: "page", Slug: oldSlug, Lang: "en", Title: "Menu entry",
	})
	if err != nil {
		t.Fatalf("create entry: %v", err)
	}
	menuID := uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO menus (id, location, lang, name) VALUES ($1, $2, 'en', 'Header')`,
		menuID, "test"+unique[:12]); err != nil {
		t.Fatalf("insert menu: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO menu_items (id, menu_id, position, label, entry_id)
		VALUES ($1, $2, 0, 'Menu entry', $3)`, uuid.New(), menuID, entry.ID); err != nil {
		t.Fatalf("insert menu item: %v", err)
	}

	if _, err := contentStore.SetStatus(ctx, entry.ID, "published"); err != nil {
		t.Fatalf("publish entry: %v", err)
	}
	if notify.calls != 1 {
		t.Fatalf("notifier calls after publish = %d, want 1", notify.calls)
	}
	if !hasTag(notify.tags[0], "site") {
		t.Fatalf("publish tags %#v missing site for an entry in a menu", notify.tags[0])
	}

	if _, err := contentStore.updateLive(ctx, entry.ID, Input{
		Type: "page", Slug: newSlug, Lang: "en", Title: "Menu entry",
	}, nil); err != nil {
		t.Fatalf("update entry slug: %v", err)
	}
	last := notify.tags[len(notify.tags)-1]
	if !hasTag(last, "site") {
		t.Fatalf("slug update tags %#v missing site for an entry in a menu", last)
	}

	if _, err := contentStore.updateLive(ctx, entry.ID, Input{
		Type: "page", Slug: newSlug, Lang: "en", Title: "Retitled menu entry",
	}, nil); err != nil {
		t.Fatalf("update entry title: %v", err)
	}
	last = notify.tags[len(notify.tags)-1]
	if hasTag(last, "site") {
		t.Fatalf("title-only update tags %#v include site although menu output does not change", last)
	}

	if err := contentStore.Delete(ctx, entry.ID, nil); err != nil {
		t.Fatalf("delete entry: %v", err)
	}
	last = notify.tags[len(notify.tags)-1]
	if !hasTag(last, "site") {
		t.Fatalf("delete tags %#v missing site for an entry in a menu", last)
	}
}
