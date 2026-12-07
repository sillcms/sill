// Package menus stores navigation menus as ordered trees.
package menus

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/redirects"
)

var (
	ErrNotFound = errors.New("not found")
	ErrConflict = errors.New("a menu with this location and language already exists")
)

// ValidationError is safe to show to API callers. Field names the input field
// the message belongs to, or is empty when no single field is known.
type ValidationError struct {
	Msg   string
	Field string
}

func (e ValidationError) Error() string { return e.Msg }

const (
	MaxDepth = 3
	MaxItems = 200
)

type Menu struct {
	ID        uuid.UUID `json:"id"`
	Location  string    `json:"location"`
	Lang      string    `json:"lang"`
	Name      string    `json:"name"`
	Items     []Item    `json:"items"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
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
	EntryID  *uuid.UUID `json:"entry_id,omitempty"`
	URL      *string    `json:"url,omitempty"`
	NewTab   bool       `json:"new_tab"`
	Href     string     `json:"href,omitempty"`
	Children []Item     `json:"children"`
}

// Input replaces one whole menu. Item positions are the order of the nested
// arrays; client-supplied ids, parents and positions are not trusted.
type Input struct {
	Name  string `json:"name"`
	Items []Item `json:"items"`
}

// PublicChangeNotifier is told, inside the same transaction, that public content changed.
type PublicChangeNotifier interface {
	PublicContentChangedTx(ctx context.Context, tx pgx.Tx, tags []string) error
}

type Store struct {
	pool   *pgxpool.Pool
	notify PublicChangeNotifier
}

func NewStore(pool *pgxpool.Pool, notify PublicChangeNotifier) *Store {
	return &Store{pool: pool, notify: notify}
}

const menuCols = `id, location, lang, name, created_at, updated_at`

func scanMenu(row pgx.Row) (Menu, error) {
	var m Menu
	err := row.Scan(&m.ID, &m.Location, &m.Lang, &m.Name, &m.CreatedAt, &m.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return m, ErrNotFound
	}
	m.Items = []Item{}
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
		items, err := s.loadItems(ctx, out[i].ID)
		if err != nil {
			return nil, err
		}
		out[i].Items = items
	}
	return out, nil
}

func (s *Store) Get(ctx context.Context, id uuid.UUID) (Menu, error) {
	m, err := scanMenu(s.pool.QueryRow(ctx, `SELECT `+menuCols+` FROM menus WHERE id = $1`, id))
	if err != nil {
		return m, err
	}
	m.Items, err = s.loadItems(ctx, id)
	return m, err
}

func (s *Store) byLocationLang(ctx context.Context, location, lang string) (Menu, error) {
	m, err := scanMenu(s.pool.QueryRow(ctx, `SELECT `+menuCols+` FROM menus WHERE location = $1 AND lang = $2`, location, lang))
	if err != nil {
		return m, err
	}
	m.Items, err = s.loadItems(ctx, m.ID)
	return m, err
}

// Put creates or replaces one whole menu and records the site-wide publish tag
// in the same transaction.
func (s *Store) Put(ctx context.Context, location, lang string, in Input) (Menu, error) {
	if err := validateLocation(location); err != nil {
		return Menu{}, err
	}
	if strings.TrimSpace(lang) == "" {
		return Menu{}, ValidationError{Msg: "lang is required", Field: "lang"}
	}
	if err := in.validate(); err != nil {
		return Menu{}, err
	}
	return s.write(ctx, func(tx pgx.Tx) (Menu, error) {
		m, err := scanMenu(tx.QueryRow(ctx, `INSERT INTO menus (id, location, lang, name)
			VALUES ($1, $2, $3, $4)
			ON CONFLICT (location, lang) DO UPDATE SET name = EXCLUDED.name, updated_at = now()
			RETURNING `+menuCols, uuid.New(), location, lang, in.Name))
		if err != nil {
			return m, err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM menu_items WHERE menu_id = $1`, m.ID); err != nil {
			return m, err
		}
		items, err := insertItems(ctx, tx, m.ID, nil, in.Items)
		if err != nil {
			return m, err
		}
		m.Items = items
		return m, nil
	})
}

func (s *Store) Delete(ctx context.Context, id uuid.UUID) error {
	_, err := s.write(ctx, func(tx pgx.Tx) (Menu, error) {
		return scanMenu(tx.QueryRow(ctx, `DELETE FROM menus WHERE id = $1 RETURNING `+menuCols, id))
	})
	return err
}

// Public returns one menu tree for rendering. Entry-backed items whose entries
// are missing or unpublished disappear with their whole subtrees; an unknown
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
	langs, err := activeLanguages(ctx, s.pool)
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
func (s *Store) write(ctx context.Context, fn func(pgx.Tx) (Menu, error)) (Menu, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Menu{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	m, err := fn(tx)
	if err != nil {
		return Menu{}, mapErr(err)
	}
	if err := s.notify.PublicContentChangedTx(ctx, tx, []string{"site"}); err != nil {
		return Menu{}, fmt.Errorf("queue publish: %w", err)
	}
	return m, tx.Commit(ctx)
}

type itemRow struct {
	Item
	MenuID uuid.UUID
}

func (s *Store) loadItems(ctx context.Context, menuID uuid.UUID) ([]Item, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, menu_id, parent_id, position, label, entry_id, url, new_tab
		FROM menu_items WHERE menu_id = $1 ORDER BY position, id`, menuID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	flat := []itemRow{}
	for rows.Next() {
		var r itemRow
		if err := rows.Scan(&r.ID, &r.MenuID, &r.ParentID, &r.Position, &r.Label, &r.EntryID, &r.URL, &r.NewTab); err != nil {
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
		id := uuid.New()
		if _, err := tx.Exec(ctx, `INSERT INTO menu_items (id, menu_id, parent_id, position, label, entry_id, url, new_tab)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
			id, menuID, parentID, i, in.Label, in.EntryID, in.URL, in.NewTab); err != nil {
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
}

func (s *Store) entryStates(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]entryState, error) {
	out := map[uuid.UUID]entryState{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT id, type, slug, lang, status FROM entries WHERE id = ANY($1::uuid[])`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id uuid.UUID
		var state entryState
		if err := rows.Scan(&id, &state.Type, &state.Slug, &state.Lang, &state.Status); err != nil {
			return nil, err
		}
		out[id] = state
	}
	return out, rows.Err()
}

func activeLanguages(ctx context.Context, pool *pgxpool.Pool) ([]redirects.Language, error) {
	rows, err := pool.Query(ctx, `SELECT code, url_prefix, is_default FROM languages WHERE active`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []redirects.Language{}
	for rows.Next() {
		var lang redirects.Language
		if err := rows.Scan(&lang.Code, &lang.URLPrefix, &lang.IsDefault); err != nil {
			return nil, err
		}
		out = append(out, lang)
	}
	return out, rows.Err()
}

func publicItems(items []Item, entries map[uuid.UUID]entryState, langs []redirects.Language) []Item {
	out := make([]Item, 0, len(items))
	for _, item := range items {
		if item.EntryID != nil {
			entry, ok := entries[*item.EntryID]
			if !ok || entry.Status != "published" {
				continue
			}
			item.Href = redirects.EntryPath(redirects.EntryRef{Type: entry.Type, Slug: entry.Slug, Lang: entry.Lang}, langs)
		} else if item.URL != nil {
			item.Href = *item.URL
		}
		item.Children = publicItems(item.Children, entries, langs)
		out = append(out, item)
	}
	return out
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
		if (item.EntryID == nil) == (item.URL == nil) {
			return ValidationError{Msg: "exactly one of entry_id and url must be set"}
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

func mapErr(err error) error {
	if err == nil {
		return nil
	}
	var pgErr interface{ SQLState() string }
	if errors.As(err, &pgErr) {
		switch pgErr.SQLState() {
		case "23505":
			return ErrConflict
		case "23503":
			return ValidationError{Msg: "unknown language or entry"}
		case "23514":
			return ValidationError{Msg: "invalid menu"}
		}
	}
	return err
}
