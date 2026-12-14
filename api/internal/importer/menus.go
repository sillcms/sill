package importer

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/menus"
	"gocms/api/internal/redirects"
)

type importMenu struct {
	sourceID string
	slug     string
	name     string
	items    []*wxrItem
}

type importMenuNode struct {
	sourceID string
	hash     string
	item     menus.Item
	children []*importMenuNode
}

type importMenuItemRecord struct {
	item        *wxrItem
	index       int
	order       int
	parent      string
	target      menus.Item
	unsupported string
	children    []*importMenuItemRecord
}

func importableWXRMenuItem(item *wxrItem) bool {
	return item.fields["post_type"] == "nav_menu_item" && item.fields["status"] == "publish" && item.fields["post_id"] != ""
}

func navMenuRef(item *wxrItem) wxrTermRef {
	for _, ref := range item.terms {
		if ref.Domain == "nav_menu" && (ref.Nicename != "" || ref.Name != "") {
			return ref
		}
	}
	return wxrTermRef{}
}

// collectImportMenus groups menu items by their nav_menu term in document
// order. Item order inside one menu is menu_order, not the grouping order.
func collectImportMenus(doc wxrImportDocument) []importMenu {
	bySlug := map[string]int{}
	out := []importMenu{}
	menuAt := func(slug, sourceID, name string) *importMenu {
		if i, ok := bySlug[slug]; ok {
			return &out[i]
		}
		if sourceID == "" {
			sourceID = slug
		}
		if name == "" {
			name = slug
		}
		bySlug[slug] = len(out)
		out = append(out, importMenu{sourceID: sourceID, slug: slug, name: name})
		return &out[len(out)-1]
	}
	for _, def := range doc.terms {
		if def.legacy != "" || def.flat["term_taxonomy"] != "nav_menu" {
			continue
		}
		slug := def.flat["term_slug"]
		if slug == "" {
			slug = importSlug(def.flat["term_name"], "menu-"+def.flat["term_id"])
		}
		menuAt(slug, def.flat["term_id"], def.flat["term_name"])
	}
	for i := range doc.items {
		item := &doc.items[i]
		if !importableWXRMenuItem(item) {
			continue
		}
		ref := navMenuRef(item)
		slug := ref.Nicename
		if slug == "" {
			slug = importSlug(ref.Name, "")
		}
		if slug == "" {
			continue
		}
		m := menuAt(slug, "", ref.Name)
		m.items = append(m.items, item)
	}
	return out
}

func menuItemOrder(item *wxrItem) int {
	order, err := strconv.Atoi(item.fields["menu_order"])
	if err != nil {
		return 1 << 30
	}
	return order
}

func importMenuItemTarget(item *wxrItem, refs *importReferences) (menus.Item, string) {
	postID := item.fields["post_id"]
	label := item.fields["title"]
	if label == "" {
		label = "Menu item " + postID
	}
	label = truncateBytes(label, 200)
	base := menus.Item{Label: label, NewTab: item.meta["_menu_item_target"] == "_blank"}
	switch item.meta["_menu_item_type"] {
	case "custom":
		rawURL := strings.TrimSpace(item.meta["_menu_item_url"])
		if rawURL == "" || len(rawURL) > 2000 || !redirects.ValidTarget(rawURL) {
			return menus.Item{}, "custom link has no usable URL"
		}
		base.Kind = menus.KindURL
		base.URL = &rawURL
		return base, ""
	case "post_type":
		object := item.meta["_menu_item_object"]
		if object != "post" && object != "page" {
			return menus.Item{}, "custom post type menu items are not supported"
		}
		target, ok := refs.entryTargets[entryRefKey(object, item.meta["_menu_item_object_id"])]
		if !ok {
			return menus.Item{}, "the target post or page was not imported"
		}
		base.Kind = menus.KindEntry
		base.EntryID = &target
		return base, ""
	case "taxonomy":
		return menus.Item{}, "taxonomy menu items are not supported"
	default:
		return menus.Item{}, "menu item type is not supported"
	}
}

func compareMenuItemRecords(a, b *importMenuItemRecord) int {
	if a.order != b.order {
		return cmp.Compare(a.order, b.order)
	}
	return cmp.Compare(a.index, b.index)
}

// buildImportMenuTree converts the flat WordPress parent references into the
// nested replacement input Sill stores. Unsupported nodes are reported here
// so one bad item never keeps the rest of its menu out.
func buildImportMenuTree(menu importMenu, refs *importReferences) ([]*importMenuNode, []MenuItemError) {
	records := map[string]*importMenuItemRecord{}
	ordered := []*importMenuItemRecord{}
	for i, item := range menu.items {
		target, unsupported := importMenuItemTarget(item, refs)
		rec := &importMenuItemRecord{
			item:        item,
			index:       i,
			order:       menuItemOrder(item),
			parent:      item.meta["_menu_item_menu_item_parent"],
			target:      target,
			unsupported: unsupported,
		}
		records[item.fields["post_id"]] = rec
		ordered = append(ordered, rec)
	}
	slices.SortStableFunc(ordered, compareMenuItemRecords)
	roots := []*importMenuItemRecord{}
	for _, rec := range ordered {
		if rec.parent != "" && rec.parent != "0" && rec.parent != rec.item.fields["post_id"] {
			if parent, ok := records[rec.parent]; ok {
				parent.children = append(parent.children, rec)
				continue
			}
		}
		roots = append(roots, rec)
	}

	errs := []MenuItemError{}
	reported := map[string]bool{}
	included := map[string]bool{}
	addError := func(rec *importMenuItemRecord, reason string) {
		sourceID := rec.item.fields["post_id"]
		if reported[sourceID] {
			return
		}
		reported[sourceID] = true
		errs = append(errs, MenuItemError{SourceID: sourceID, Menu: menu.slug, Reason: reason})
	}
	created := 0
	var materialize func([]*importMenuItemRecord, int) []*importMenuNode
	materialize = func(level []*importMenuItemRecord, depth int) []*importMenuNode {
		out := []*importMenuNode{}
		for _, rec := range level {
			sourceID := rec.item.fields["post_id"]
			switch {
			case rec.unsupported != "":
				addError(rec, rec.unsupported)
				continue
			case depth > menus.MaxDepth:
				addError(rec, "menu nesting is deeper than Sill supports")
				continue
			case created >= menus.MaxItems:
				addError(rec, "menu has more items than Sill supports")
				continue
			}
			created++
			included[sourceID] = true
			node := &importMenuNode{sourceID: sourceID, hash: rec.item.fields["post_modified_gmt"], item: rec.target}
			node.children = materialize(rec.children, depth+1)
			out = append(out, node)
		}
		return out
	}
	nodes := materialize(roots, 1)
	for _, rec := range ordered {
		sourceID := rec.item.fields["post_id"]
		if rec.unsupported == "" && !included[sourceID] {
			addError(rec, "the item's parent is not imported")
		}
	}
	return nodes, errs
}

func importMenuInputItems(nodes []*importMenuNode) []menus.Item {
	out := make([]menus.Item, 0, len(nodes))
	for _, node := range nodes {
		item := node.item
		item.Children = importMenuInputItems(node.children)
		out = append(out, item)
	}
	return out
}

func entryRefKey(kind, sourceID string) string { return kind + ":" + sourceID }

func importMenuLocation(slug, sourceID string) string {
	location := importSlug(slug, "menu-"+sourceID)
	if len(location) > 100 {
		location = strings.Trim(location[:100], "-")
	}
	if location == "" {
		location = "menu-imported"
	}
	return location
}

func markImportSkippedTx(ctx context.Context, tx pgx.Tx, runID uuid.UUID, sourceRef string, obj ObjectIdentity, reason string) error {
	_, err := tx.Exec(ctx, `INSERT INTO wordpress_import_map (source_ref, kind, source_id, target_id, target_type, hash, first_run_id, last_run_id, error)
		VALUES ($1, $2, $3, NULL, 'skipped', $4, $5, $5, $6)
		ON CONFLICT (source_ref, kind, source_id) DO UPDATE
		SET target_id = NULL, target_type = 'skipped', last_run_id = EXCLUDED.last_run_id,
			hash = EXCLUDED.hash, error = EXCLUDED.error, updated_at = now()`,
		sourceRef, obj.Kind, obj.SourceID, obj.Hash, runID, reason)
	return err
}

const menuLocationConflictReason = "a menu already exists at the location"

func addMenuCollisionReport(state *executeState, menu *importMenu, location string) {
	state.report.MenusSkipped++
	state.report.MenuItemsSkipped += len(menu.items)
	state.report.MenuErrors = append(state.report.MenuErrors, MenuError{
		SourceID: menu.sourceID,
		Menu:     menu.slug,
		Location: location,
		Reason:   menuLocationConflictReason,
	})
}

func markImportMenuSkippedTx(ctx context.Context, tx pgx.Tx, runID uuid.UUID, sourceRef string, menu *importMenu) error {
	obj := ObjectIdentity{Kind: "menu", SourceID: menu.sourceID}
	if err := markImportSkippedTx(ctx, tx, runID, sourceRef, obj, menuLocationConflictReason); err != nil {
		return err
	}
	for _, item := range menu.items {
		itemObj := ObjectIdentity{Kind: "menu_item", SourceID: item.fields["post_id"], Hash: item.fields["post_modified_gmt"]}
		if err := markImportSkippedTx(ctx, tx, runID, sourceRef, itemObj, menuLocationConflictReason); err != nil {
			return err
		}
	}
	return nil
}

func (w *ExecuteWorker) processMenu(ctx context.Context, tx pgx.Tx, runID uuid.UUID, sourceRef string,
	menu *importMenu, state *executeState, refs *importReferences) error {
	obj := ObjectIdentity{Kind: "menu", SourceID: menu.sourceID}
	targetID, targetType, err := importTargetTx(ctx, tx, sourceRef, obj.Kind, obj.SourceID)
	if err != nil {
		return err
	}
	location := importMenuLocation(menu.slug, menu.sourceID)
	if targetType == "skipped" {
		addMenuCollisionReport(state, menu, location)
		return markImportMenuSkippedTx(ctx, tx, runID, sourceRef, menu)
	}
	if targetID != nil {
		state.report.MenusSkipped++
		state.report.MenuItemsSkipped += len(menu.items)
		return nil
	}
	nodes, itemErrors := buildImportMenuTree(*menu, refs)
	created, inserted, err := w.menus.CreateIfAbsentTx(ctx, tx, location, refs.lang, menus.Input{
		Name:  truncateBytes(menu.name, 200),
		Items: importMenuInputItems(nodes),
	})
	if err != nil {
		return err
	}
	if !inserted {
		addMenuCollisionReport(state, menu, location)
		return markImportMenuSkippedTx(ctx, tx, runID, sourceRef, menu)
	}
	state.report.MenusCreated++
	for _, itemErr := range itemErrors {
		state.report.MenuItemErrors = append(state.report.MenuItemErrors, itemErr)
		itemObj := ObjectIdentity{Kind: "menu_item", SourceID: itemErr.SourceID}
		if err := markImportSkippedTx(ctx, tx, runID, sourceRef, itemObj, itemErr.Reason); err != nil {
			return err
		}
	}
	if err := markImportTargetTx(ctx, tx, runID, sourceRef, obj, &created.ID, "menu"); err != nil {
		return err
	}
	return markImportMenuItemTargetsTx(ctx, tx, runID, sourceRef, nodes, created.Items, state)
}

func markImportMenuItemTargetsTx(ctx context.Context, tx pgx.Tx, runID uuid.UUID, sourceRef string,
	nodes []*importMenuNode, items []menus.Item, state *executeState) error {
	if len(nodes) != len(items) {
		return errors.New("imported menu tree does not match its input")
	}
	for i, node := range nodes {
		itemObj := ObjectIdentity{Kind: "menu_item", SourceID: node.sourceID, Hash: node.hash}
		targetID := items[i].ID
		if err := markImportTargetTx(ctx, tx, runID, sourceRef, itemObj, &targetID, "menu_item"); err != nil {
			return err
		}
		state.report.MenuItemsCreated++
		if err := markImportMenuItemTargetsTx(ctx, tx, runID, sourceRef, node.children, items[i].Children, state); err != nil {
			return err
		}
	}
	return nil
}
