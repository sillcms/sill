// Package menus stores navigation menus as ordered trees.
package menus

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/db"
	"gocms/api/internal/deploy"
	"gocms/api/internal/redirects"
)

var (
	ErrNotFound = db.NotFound("not found")
	ErrConflict = db.Conflict("a menu with this location and language already exists")
)

// ValidationError is safe to show to API callers. Field names the input field
// the message belongs to, or is empty when no single field is known.
type ValidationError struct {
	Msg   string
	Field string
}

func (e ValidationError) Error() string { return e.Msg }

// ValidationField names the input field the message belongs to, or "" when no
// single field is known. It marks the error as safe to show to API callers.
func (e ValidationError) ValidationField() string { return e.Field }

const (
	MaxDepth = 3
	MaxItems = 200
)

// Item kinds. An entry item with no entry_id points at a deleted entry.
const (
	KindEntry   = "entry"
	KindURL     = "url"
	KindHeading = "heading"
)

type Menu struct {
	ID          uuid.UUID `json:"id"`
	Location    string    `json:"location"`
	Lang        string    `json:"lang"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Items       []Item    `json:"items"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// PublicMenu is the navigation tree exposed to the renderer. ID is omitted for
// an unknown location/language pair, which is a valid empty menu publicly.
type PublicMenu struct {
	ID        *uuid.UUID `json:"id,omitempty"`
	Location  string     `json:"location"`
	Lang      string     `json:"lang"`
	Name      string     `json:"name"`
	Items     []Item     `json:"items"`
	CreatedAt *time.Time `json:"created_at,omitempty"`
	UpdatedAt *time.Time `json:"updated_at,omitempty"`
}

type Item struct {
	ID       uuid.UUID  `json:"id,omitempty"`
	ParentID *uuid.UUID `json:"parent_id,omitempty"`
	Position int        `json:"position"`
	Label    string     `json:"label"`
	Kind     string     `json:"kind"`
	EntryID  *uuid.UUID `json:"entry_id,omitempty"`
	URL      *string    `json:"url,omitempty"`
	NewTab   bool       `json:"new_tab"`
	Href     string     `json:"href,omitempty"`
	// Entry and EntryDeleted are set on admin reads only.
	Entry        *ItemEntry `json:"entry,omitempty"`
	EntryDeleted bool       `json:"entry_deleted,omitempty"`
	Children     []Item     `json:"children"`
}

// ItemEntry describes the entry an item links to.
type ItemEntry struct {
	Title  string `json:"title"`
	Status string `json:"status"`
	Lang   string `json:"lang"`
}

// Input replaces one whole menu. Item positions are the order of the nested
// arrays; client-supplied ids, parents and positions are not trusted. An item
// without a kind is an entry, url or heading item by which target it sets.
type Input struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Items       []Item `json:"items"`
}

type Store struct {
	pool   *pgxpool.Pool
	notify deploy.PublicChangeNotifier
}

func NewStore(pool *pgxpool.Pool, notify deploy.PublicChangeNotifier) *Store {
	return &Store{pool: pool, notify: deploy.RequireNotifier(notify)}
}

const menuCols = `id, location, lang, name, description, created_at, updated_at`

func scanMenuRow(row pgx.Row) (Menu, error) {
	var m Menu
	err := row.Scan(&m.ID, &m.Location, &m.Lang, &m.Name, &m.Description, &m.CreatedAt, &m.UpdatedAt)
	m.Items = []Item{}
	return m, err
}

func scanMenu(row pgx.Row) (Menu, error) {
	m, err := scanMenuRow(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return m, ErrNotFound
	}
	return m, err
}

func (s *Store) List(ctx context.Context) ([]Menu, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+menuCols+` FROM menus ORDER BY location, lang`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Menu{}
	for rows.Next() {
		m, err := scanMenu(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		items, err := loadItems(ctx, s.pool, out[i].ID)
		if err != nil {
			return nil, err
		}
		out[i].Items = items
	}
	return out, nil
}

// Get returns one menu with each item's resolved href and linked entry, and
// flags entry items whose entry was deleted.
func (s *Store) Get(ctx context.Context, id uuid.UUID) (Menu, error) {
	m, err := scanMenu(s.pool.QueryRow(ctx, `SELECT `+menuCols+` FROM menus WHERE id = $1`, id))
	if err != nil {
		return m, err
	}
	if m.Items, err = loadItems(ctx, s.pool, id); err != nil {
		return m, err
	}
	return m, s.resolve(ctx, m.Items)
}

func (s *Store) byLocationLang(ctx context.Context, location, lang string) (Menu, error) {
	m, err := scanMenu(s.pool.QueryRow(ctx, `SELECT `+menuCols+` FROM menus WHERE location = $1 AND lang = $2`, location, lang))
	if err != nil {
		return m, err
	}
	m.Items, err = loadItems(ctx, s.pool, m.ID)
	return m, err
}

// Put creates or replaces one whole menu and records the site-wide publish tag
// in the same transaction.
func (s *Store) Put(ctx context.Context, location, lang string, in Input) (Menu, error) {
	return s.save(ctx, location, lang, in, true)
}

// Create stores a new menu and returns ErrConflict when the location already
// has a menu in lang, so a create can never empty an existing menu.
func (s *Store) Create(ctx context.Context, location, lang string, in Input) (Menu, error) {
	return s.save(ctx, location, lang, in, false)
}

// CreateTx is Create inside the caller's transaction, so an import can commit
// the menu atomically with the source-ID map rows that own it and its items.
// Its site publish notification is recorded in the same transaction. The
// returned items are not resolved with entry details or hrefs; callers that
// need the admin representation read the menu after the transaction commits.
func (s *Store) CreateTx(ctx context.Context, tx pgx.Tx, location, lang string, in Input) (Menu, error) {
	if err := validateMenuInput(location, lang, in); err != nil {
		return Menu{}, err
	}
	m, _, err := createMenuTx(ctx, tx, location, lang, in, menuConflictError)
	if err != nil {
		return Menu{}, mapErr(err)
	}
	if err := s.notify.PublicContentChangedTx(ctx, tx, []string{"site"}, menuChange(ctx, "Created", m)); err != nil {
		return Menu{}, fmt.Errorf("queue publish: %w", err)
	}
	return m, nil
}

// CreateIfAbsentTx is Create inside the caller's transaction, except a menu
// already at location in lang is left unchanged. The boolean is false for
// that existing menu; no item is written and no publish notification is
// queued because nothing changed.
func (s *Store) CreateIfAbsentTx(ctx context.Context, tx pgx.Tx, location, lang string, in Input) (Menu, bool, error) {
	if err := validateMenuInput(location, lang, in); err != nil {
		return Menu{}, false, err
	}
	m, created, err := createMenuTx(ctx, tx, location, lang, in, menuConflictIgnore)
	if err != nil {
		return Menu{}, false, mapErr(err)
	}
	if !created {
		return Menu{}, false, nil
	}
	if err := s.notify.PublicContentChangedTx(ctx, tx, []string{"site"}, menuChange(ctx, "Created", m)); err != nil {
		return Menu{}, false, fmt.Errorf("queue publish: %w", err)
	}
	return m, true, nil
}

func validateMenuInput(location, lang string, in Input) error {
	if err := validateLocation(location); err != nil {
		return err
	}
	if strings.TrimSpace(lang) == "" {
		return ValidationError{Msg: "lang is required", Field: "lang"}
	}
	return in.validate()
}

type menuConflictMode int

const (
	menuConflictError menuConflictMode = iota
	menuConflictReplace
	menuConflictIgnore
)

func createMenuTx(ctx context.Context, tx pgx.Tx, location, lang string, in Input, conflict menuConflictMode) (Menu, bool, error) {
	onConflict := ""
	switch conflict {
	case menuConflictReplace:
		onConflict = `ON CONFLICT (location, lang) DO UPDATE SET name = EXCLUDED.name, description = EXCLUDED.description, updated_at = now()`
	case menuConflictIgnore:
		onConflict = `ON CONFLICT (location, lang) DO NOTHING`
	}
	id, err := db.NewID()
	if err != nil {
		return Menu{}, false, err
	}
	m, err := scanMenuRow(tx.QueryRow(ctx, `INSERT INTO menus (id, location, lang, name, description)
		VALUES ($1, $2, $3, $4, $5) `+onConflict+`
		RETURNING `+menuCols, id, location, lang, in.Name, in.Description))
	if errors.Is(err, pgx.ErrNoRows) && conflict == menuConflictIgnore {
		return Menu{}, false, nil
	}
	if err != nil {
		return m, false, err
	}
	if conflict == menuConflictReplace {
		if _, err := tx.Exec(ctx, `DELETE FROM menu_items WHERE menu_id = $1`, m.ID); err != nil {
			return m, false, err
		}
	}
	items, err := insertItems(ctx, tx, m.ID, nil, in.Items)
	if err != nil {
		return m, false, err
	}
	m.Items = items
	return m, true, nil
}

func (s *Store) save(ctx context.Context, location, lang string, in Input, replace bool) (Menu, error) {
	if err := validateMenuInput(location, lang, in); err != nil {
		return Menu{}, err
	}
	conflict := menuConflictError
	if replace {
		conflict = menuConflictReplace
	}
	m, err := s.write(ctx, "Saved", func(tx pgx.Tx) (Menu, error) {
		m, _, err := createMenuTx(ctx, tx, location, lang, in, conflict)
		return m, err
	})
	if err != nil {
		return m, err
	}
	return m, s.resolve(ctx, m.Items)
}

// CopyFrom creates the location's menu in lang as a copy of its menu in
// sourceLang. Entry items point at the entry's translation in lang when one
// exists and keep the source entry otherwise.
func (s *Store) CopyFrom(ctx context.Context, location, lang, sourceLang string) (Menu, error) {
	if err := validateLocation(location); err != nil {
		return Menu{}, err
	}
	m, err := s.write(ctx, "Copied", func(tx pgx.Tx) (Menu, error) {
		for _, l := range []struct{ code, field string }{{lang, "lang"}, {sourceLang, "source_lang"}} {
			var known bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM languages WHERE code = $1)`, l.code).Scan(&known); err != nil {
				return Menu{}, err
			}
			if !known {
				return Menu{}, ValidationError{Msg: "unknown language", Field: l.field}
			}
		}
		// The share lock keeps a concurrent replace or delete of the source
		// from mixing old menu fields with new items.
		src, err := scanMenu(tx.QueryRow(ctx, `SELECT `+menuCols+` FROM menus WHERE location = $1 AND lang = $2 FOR SHARE`,
			location, sourceLang))
		if err != nil {
			return src, err
		}
		if src.Items, err = loadItems(ctx, tx, src.ID); err != nil {
			return src, err
		}
		translations, err := translations(ctx, tx, flattenItems(src.Items), lang)
		if err != nil {
			return src, err
		}
		id, err := db.NewID()
		if err != nil {
			return src, err
		}
		m, err := scanMenu(tx.QueryRow(ctx, `INSERT INTO menus (id, location, lang, name, description)
			VALUES ($1, $2, $3, $4, $5) RETURNING `+menuCols, id, location, lang, src.Name, src.Description))
		if err != nil {
			return m, err
		}
		m.Items, err = insertItems(ctx, tx, m.ID, nil, retarget(src.Items, translations))
		return m, err
	})
	if err != nil {
		return m, err
	}
	return m, s.resolve(ctx, m.Items)
}

// translations maps each linked entry to its translation in lang.
func translations(ctx context.Context, q redirects.Querier, items []Item, lang string) (map[uuid.UUID]uuid.UUID, error) {
	ids := []uuid.UUID{}
	for _, item := range items {
		if item.EntryID != nil {
			ids = append(ids, *item.EntryID)
		}
	}
	out := map[uuid.UUID]uuid.UUID{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := q.Query(ctx, `SELECT src.id, tr.id FROM entries src
		JOIN entries tr ON tr.translation_group = src.translation_group AND tr.lang = $2
		WHERE src.id = ANY($1::uuid[])`, ids, lang)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var src, tr uuid.UUID
		if err := rows.Scan(&src, &tr); err != nil {
			return nil, err
		}
		out[src] = tr
	}
	return out, rows.Err()
}

func retarget(items []Item, translations map[uuid.UUID]uuid.UUID) []Item {
	out := make([]Item, 0, len(items))
	for _, item := range items {
		if item.EntryID != nil {
			if tr, ok := translations[*item.EntryID]; ok {
				item.EntryID = &tr
			}
		}
		item.Children = retarget(item.Children, translations)
		out = append(out, item)
	}
	return out
}

func (s *Store) Delete(ctx context.Context, id uuid.UUID) error {
	_, err := s.write(ctx, "Deleted", func(tx pgx.Tx) (Menu, error) {
		return scanMenu(tx.QueryRow(ctx, `DELETE FROM menus WHERE id = $1 RETURNING `+menuCols, id))
	})
	return err
}

// Public returns one menu tree for rendering. Entry items whose entries are
// deleted or unpublished disappear with their whole subtrees; an unknown
// menu is an empty tree rather than an error.
func (s *Store) Public(ctx context.Context, location, lang string) (PublicMenu, error) {
	m, err := s.byLocationLang(ctx, location, lang)
	if errors.Is(err, ErrNotFound) {
		return PublicMenu{Location: location, Lang: lang, Items: []Item{}}, nil
	}
	if err != nil {
		return PublicMenu{}, err
	}

	entryIDs := []uuid.UUID{}
	for _, item := range flattenItems(m.Items) {
		if item.EntryID != nil {
			entryIDs = append(entryIDs, *item.EntryID)
		}
	}
	entries, err := s.entryStates(ctx, entryIDs)
	if err != nil {
		return PublicMenu{}, err
	}
	langs, err := redirects.ActiveLanguages(ctx, s.pool)
	if err != nil {
		return PublicMenu{}, err
	}
	items := publicItems(m.Items, entries, langs)
	id := m.ID
	createdAt := m.CreatedAt
	updatedAt := m.UpdatedAt
	return PublicMenu{
		ID:        &id,
		Location:  m.Location,
		Lang:      m.Lang,
		Name:      m.Name,
		Items:     items,
		CreatedAt: &createdAt,
		UpdatedAt: &updatedAt,
	}, nil
}

// write runs a menu change and its deploy notification in one transaction.
// verb starts the change's summary: "<verb> menu 'Main'".
func (s *Store) write(ctx context.Context, verb string, fn func(pgx.Tx) (Menu, error)) (Menu, error) {
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) (Menu, error) {
		m, err := fn(tx)
		if err != nil {
			return Menu{}, mapErr(err)
		}
		if err := s.notify.PublicContentChangedTx(ctx, tx, []string{"site"}, menuChange(ctx, verb, m)); err != nil {
			return Menu{}, fmt.Errorf("queue publish: %w", err)
		}
		return m, nil
	})
}

type itemRow struct {
	Item
	MenuID uuid.UUID
}

func loadItems(ctx context.Context, q redirects.Querier, menuID uuid.UUID) ([]Item, error) {
	rows, err := q.Query(ctx, `SELECT id, menu_id, parent_id, position, label, kind, entry_id, url, new_tab
		FROM menu_items WHERE menu_id = $1 ORDER BY position, id`, menuID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	flat := []itemRow{}
	for rows.Next() {
		var r itemRow
		if err := rows.Scan(&r.ID, &r.MenuID, &r.ParentID, &r.Position, &r.Label, &r.Kind, &r.EntryID, &r.URL, &r.NewTab); err != nil {
			return nil, err
		}
		r.Children = []Item{}
		flat = append(flat, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return buildTree(flat), nil
}

type node struct {
	item     Item
	children []*node
}

func buildTree(flat []itemRow) []Item {
	nodes := make(map[uuid.UUID]*node, len(flat))
	for _, row := range flat {
		item := row.Item
		item.Children = []Item{}
		nodes[item.ID] = &node{item: item, children: []*node{}}
	}
	roots := []*node{}
	for _, row := range flat {
		n := nodes[row.Item.ID]
		if row.ParentID == nil {
			roots = append(roots, n)
			continue
		}
		if parent, ok := nodes[*row.ParentID]; ok {
			parent.children = append(parent.children, n)
		}
	}
	return materialize(roots)
}

func materialize(nodes []*node) []Item {
	out := make([]Item, 0, len(nodes))
	for _, n := range nodes {
		item := n.item
		item.Children = materialize(n.children)
		out = append(out, item)
	}
	return out
}

func insertItems(ctx context.Context, tx pgx.Tx, menuID uuid.UUID, parentID *uuid.UUID, items []Item) ([]Item, error) {
	out := make([]Item, 0, len(items))
	for i, in := range items {
		id, err := db.NewID()
		if err != nil {
			return nil, err
		}
		kind := itemKind(in)
		if _, err := tx.Exec(ctx, `INSERT INTO menu_items (id, menu_id, parent_id, position, label, kind, entry_id, url, new_tab)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
			id, menuID, parentID, i, in.Label, kind, in.EntryID, in.URL, in.NewTab); err != nil {
			return nil, err
		}
		children, err := insertItems(ctx, tx, menuID, &id, in.Children)
		if err != nil {
			return nil, err
		}
		out = append(out, Item{
			ID:       id,
			ParentID: parentID,
			Position: i,
			Label:    in.Label,
			Kind:     kind,
			EntryID:  in.EntryID,
			URL:      in.URL,
			NewTab:   in.NewTab,
			Children: children,
		})
	}
	return out, nil
}

func flattenItems(items []Item) []Item {
	out := []Item{}
	var walk func([]Item)
	walk = func(level []Item) {
		for _, item := range level {
			out = append(out, item)
			walk(item.Children)
		}
	}
	walk(items)
	return out
}

type entryState struct {
	Type   string
	Slug   string
	Lang   string
	Status string
	Title  string
	// Homepage is redirects.EntryRef.Homepage.
	Homepage bool
}

func (s *Store) entryStates(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]entryState, error) {
	out := map[uuid.UUID]entryState{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT id, type, slug, lang, status, title, `+redirects.IsHomepage+` FROM entries WHERE id = ANY($1::uuid[])`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id uuid.UUID
		var state entryState
		if err := rows.Scan(&id, &state.Type, &state.Slug, &state.Lang, &state.Status, &state.Title, &state.Homepage); err != nil {
			return nil, err
		}
		out[id] = state
	}
	return out, rows.Err()
}

func publicItems(items []Item, entries map[uuid.UUID]entryState, langs []redirects.Language) []Item {
	out := make([]Item, 0, len(items))
	for _, item := range items {
		switch item.Kind {
		case KindEntry:
			if item.EntryID == nil {
				continue
			}
			entry, ok := entries[*item.EntryID]
			if !ok || entry.Status != "published" {
				continue
			}
			item.Href = entryHref(entry, langs)
			if item.Href == "" { // Its type has no pages.
				continue
			}
		case KindURL:
			item.Href = *item.URL
		}
		item.Children = publicItems(item.Children, entries, langs)
		out = append(out, item)
	}
	return out
}

func entryHref(entry entryState, langs []redirects.Language) string {
	return redirects.EntryPath(redirects.EntryRef{Type: entry.Type, Slug: entry.Slug, Lang: entry.Lang, Homepage: entry.Homepage}, langs)
}

// resolve fills each item's href and linked entry for the admin tree, whatever
// the entry's status, and flags entry items whose entry is gone.
func (s *Store) resolve(ctx context.Context, items []Item) error {
	entryIDs := []uuid.UUID{}
	for _, item := range flattenItems(items) {
		if item.EntryID != nil {
			entryIDs = append(entryIDs, *item.EntryID)
		}
	}
	entries, err := s.entryStates(ctx, entryIDs)
	if err != nil {
		return err
	}
	langs, err := redirects.ActiveLanguages(ctx, s.pool)
	if err != nil {
		return err
	}
	resolveItems(items, entries, langs)
	return nil
}

func resolveItems(items []Item, entries map[uuid.UUID]entryState, langs []redirects.Language) {
	for i := range items {
		item := &items[i]
		switch item.Kind {
		case KindEntry:
			var entry entryState
			ok := false
			if item.EntryID != nil {
				entry, ok = entries[*item.EntryID]
			}
			if !ok {
				item.EntryDeleted = true
				break
			}
			item.Href = entryHref(entry, langs)
			item.Entry = &ItemEntry{Title: entry.Title, Status: entry.Status, Lang: entry.Lang}
		case KindURL:
			item.Href = *item.URL
		}
		resolveItems(item.Children, entries, langs)
	}
}

var locationRe = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

func validateLocation(location string) error {
	if !locationRe.MatchString(location) || len(location) > 100 {
		return ValidationError{Msg: "location must be a short lowercase slug", Field: "location"}
	}
	return nil
}

func (in Input) validate() error {
	if strings.TrimSpace(in.Name) == "" {
		return ValidationError{Msg: "name is required", Field: "name"}
	}
	if len(in.Name) > 200 {
		return ValidationError{Msg: "name must be at most 200 characters", Field: "name"}
	}
	if utf8.RuneCountInString(in.Description) > 500 {
		return ValidationError{Msg: "description must be at most 500 characters", Field: "description"}
	}
	count := 0
	return validateItems(in.Items, 1, &count)
}

func validateItems(items []Item, depth int, count *int) error {
	if len(items) > 0 && depth > MaxDepth {
		return ValidationError{Msg: "items may be nested at most 3 levels", Field: "items"}
	}
	for _, item := range items {
		*count++
		if *count > MaxItems {
			return ValidationError{Msg: "menus may contain at most 200 items", Field: "items"}
		}
		if strings.TrimSpace(item.Label) == "" {
			return ValidationError{Msg: "every item label is required", Field: "items"}
		}
		if len(item.Label) > 200 {
			return ValidationError{Msg: "item labels must be at most 200 characters", Field: "items"}
		}
		if err := validateTarget(item); err != nil {
			return err
		}
		if item.URL != nil && len(*item.URL) > 2000 {
			return ValidationError{Msg: "url must be at most 2000 characters", Field: "items"}
		}
		if item.URL != nil && !redirects.ValidTarget(*item.URL) {
			return ValidationError{Msg: "url must be a site path or an absolute http(s) URL", Field: "items"}
		}
		if err := validateItems(item.Children, depth+1, count); err != nil {
			return err
		}
	}
	return nil
}

// itemKind is the item's kind, or the kind its targets imply when it has none.
// An entry kind without entry_id keeps a deleted entry's broken link.
func itemKind(item Item) string {
	switch {
	case item.Kind != "":
		return item.Kind
	case item.EntryID != nil:
		return KindEntry
	case item.URL != nil:
		return KindURL
	}
	return KindHeading
}

func validateTarget(item Item) error {
	switch itemKind(item) {
	case KindEntry:
		if item.URL != nil {
			return ValidationError{Msg: "entry items cannot set url", Field: "items"}
		}
	case KindURL:
		if item.URL == nil || item.EntryID != nil {
			return ValidationError{Msg: "url items need url and no entry_id", Field: "items"}
		}
	case KindHeading:
		if item.EntryID != nil || item.URL != nil {
			return ValidationError{Msg: "heading items cannot set entry_id or url", Field: "items"}
		}
	default:
		return ValidationError{Msg: "item kind must be entry, url or heading", Field: "items"}
	}
	return nil
}

func mapErr(err error) error {
	switch {
	case db.IsUniqueViolation(err):
		return ErrConflict
	case db.IsForeignKeyViolation(err):
		return ValidationError{Msg: "unknown language or entry"}
	case db.IsCheckViolation(err):
		return ValidationError{Msg: "invalid menu"}
	}
	return err
}

// menuChange names a menu write for the deploy history.
func menuChange(ctx context.Context, verb string, m Menu) deploy.Change {
	name := m.Name
	if name == "" {
		name = m.Location
	}
	return deploy.ChangeFor(ctx, fmt.Sprintf("%s menu '%s'", verb, name))
}
