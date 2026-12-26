// Package entryviews stores the saved views of the admin entries list: a
// name for a search, filters, sort and columns. A view is personal to its
// owner or shared with everyone who can read entries.
package entryviews

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/db"
	"gocms/api/internal/model"
)

const (
	maxNameRunes   = 80
	maxConfigBytes = 8 << 10
	// MaxPersonal and MaxShared cap how many views one scope holds.
	MaxPersonal = 50
	MaxShared   = 100
	// DefaultLimit and MaxLimit bound one page of the list.
	DefaultLimit = 50
	MaxLimit     = 100
)

// ValidationError is input the API refuses with 422.
type ValidationError struct {
	Msg   string
	Field string
}

func (e ValidationError) Error() string { return e.Msg }

// ValidationField names the input field the message belongs to.
func (e ValidationError) ValidationField() string { return e.Field }

// Actor names who is asking and what they may write. ManageOwn is
// preferences:manage_own, which every write route needs; ManageShared is
// settings:manage, which a shared view needs on top. Both are the caller's
// effective capabilities, token scopes included.
type Actor struct {
	ID           uuid.UUID
	ManageOwn    bool
	ManageShared bool
}

// Input is the body of a create or update. Shared only matters on create: a
// view never moves between personal and shared. An update without Config keeps
// the stored one.
type Input struct {
	Name   string          `json:"name"`
	Shared bool            `json:"shared"`
	Config json.RawMessage `json:"config"`
}

type View struct {
	ID        uuid.UUID       `json:"id"`
	Name      string          `json:"name"`
	Shared    bool            `json:"shared"`
	Config    json.RawMessage `json:"config"`
	CanEdit   bool            `json:"can_edit"`
	CreatedBy *uuid.UUID      `json:"created_by"`
	UpdatedBy *uuid.UUID      `json:"updated_by"`
	CreatedAt time.Time       `json:"created_at"`
	UpdatedAt time.Time       `json:"updated_at"`
}

// List is one page of the views the caller can see, personal first. Total
// counts every visible view. DefaultView is the caller's default view whichever
// page it sits on. CanSave and CanShare say which writes the caller may make.
type List struct {
	Views         []View     `json:"views"`
	Total         int64      `json:"total"`
	DefaultViewID *uuid.UUID `json:"default_view_id"`
	DefaultView   *View      `json:"default_view"`
	CanSave       bool       `json:"can_save"`
	CanShare      bool       `json:"can_share"`
}

type Store struct {
	pool  *pgxpool.Pool
	model *model.Model
}

func NewStore(pool *pgxpool.Pool, m *model.Model) *Store { return &Store{pool: pool, model: m} }

const cols = `v.id, v.name, v.owner_id IS NULL, v.config, v.owner_id, v.created_by, v.updated_by, v.created_at, v.updated_at`

func scan(row pgx.Row, a Actor) (View, error) {
	var v View
	var owner *uuid.UUID
	err := row.Scan(&v.ID, &v.Name, &v.Shared, &v.Config, &owner, &v.CreatedBy, &v.UpdatedBy, &v.CreatedAt, &v.UpdatedAt)
	if err != nil {
		return View{}, err
	}
	v.CanEdit = canEdit(owner, a)
	return v, nil
}

func canEdit(owner *uuid.UUID, a Actor) bool {
	if !a.ManageOwn {
		return false
	}
	if owner == nil {
		return a.ManageShared
	}
	return *owner == a.ID
}

// List returns a page of the caller's own views, then the shared ones, by
// name. A limit outside 1..MaxLimit becomes DefaultLimit or MaxLimit.
func (s *Store) List(ctx context.Context, a Actor, limit, offset int) (List, error) {
	if limit <= 0 {
		limit = DefaultLimit
	}
	limit = min(limit, MaxLimit)
	offset = max(offset, 0)
	out := List{Views: []View{}, CanSave: a.ManageOwn, CanShare: a.ManageOwn && a.ManageShared}
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM entry_views v WHERE v.owner_id IS NULL OR v.owner_id = $1`, a.ID).Scan(&out.Total); err != nil {
		return List{}, fmt.Errorf("count entry views: %w", err)
	}
	rows, err := s.pool.Query(ctx, `SELECT `+cols+` FROM entry_views v
		WHERE v.owner_id IS NULL OR v.owner_id = $1
		ORDER BY v.owner_id IS NULL, lower(v.name), v.id LIMIT $2 OFFSET $3`, a.ID, limit, offset)
	if err != nil {
		return List{}, fmt.Errorf("list entry views: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		v, err := scan(rows, a)
		if err != nil {
			return List{}, fmt.Errorf("scan entry view: %w", err)
		}
		out.Views = append(out.Views, v)
	}
	if err := rows.Err(); err != nil {
		return List{}, fmt.Errorf("list entry views: %w", err)
	}
	err = s.pool.QueryRow(ctx, `SELECT view_id FROM entry_view_defaults WHERE user_id = $1`, a.ID).Scan(&out.DefaultViewID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return List{}, fmt.Errorf("load default entry view: %w", err)
	}
	if out.DefaultViewID != nil {
		// A default the caller can no longer see is simply not resolved; any
		// other failure is real.
		v, err := s.Get(ctx, a, *out.DefaultViewID)
		switch {
		case err == nil:
			out.DefaultView = &v
		case !errors.Is(err, db.ErrNotFound):
			return List{}, err
		}
	}
	return out, nil
}

// Get returns one view the caller can see; another user's personal view is
// not found.
func (s *Store) Get(ctx context.Context, a Actor, id uuid.UUID) (View, error) {
	v, err := scan(s.pool.QueryRow(ctx, `SELECT `+cols+` FROM entry_views v
		WHERE v.id = $1 AND (v.owner_id IS NULL OR v.owner_id = $2)`, id, a.ID), a)
	if errors.Is(err, pgx.ErrNoRows) {
		return View{}, db.NotFound("entry view not found")
	}
	if err != nil {
		return View{}, fmt.Errorf("load entry view: %w", err)
	}
	return v, nil
}

func cleanName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > maxNameRunes {
		return "", ValidationError{Msg: fmt.Sprintf("name must be 1 to %d characters", maxNameRunes), Field: "name"}
	}
	return name, nil
}

func (s *Store) clean(in Input) (string, json.RawMessage, error) {
	name, err := cleanName(in.Name)
	if err != nil {
		return "", nil, err
	}
	cfg, err := ParseConfig(in.Config, s.model)
	if err != nil {
		return "", nil, err
	}
	norm, err := cfg.Normalized()
	if err != nil {
		return "", nil, fmt.Errorf("encode entry view config: %w", err)
	}
	return name, norm, nil
}

func isUnique(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "23505"
}

// Create saves a view. A shared view needs a.ManageShared; the caller
// checks that first so the refusal is a 403.
func (s *Store) Create(ctx context.Context, a Actor, in Input) (View, error) {
	name, cfg, err := s.clean(in)
	if err != nil {
		return View{}, err
	}
	var owner *uuid.UUID
	limit := MaxShared
	if !in.Shared {
		owner, limit = &a.ID, MaxPersonal
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return View{}, fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// Serialize creates in one scope so the cap holds under concurrency.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('entry_views:' || coalesce($1::text, 'shared')))`, owner); err != nil {
		return View{}, fmt.Errorf("lock entry views: %w", err)
	}
	var n int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM entry_views WHERE owner_id IS NOT DISTINCT FROM $1`, owner).Scan(&n); err != nil {
		return View{}, fmt.Errorf("count entry views: %w", err)
	}
	if n >= limit {
		return View{}, ValidationError{Msg: fmt.Sprintf("at most %d views of this kind; delete one first", limit)}
	}
	v, err := scan(tx.QueryRow(ctx, `WITH v AS (
			INSERT INTO entry_views (owner_id, name, config, created_by, updated_by)
			VALUES ($1, $2, $3, $4, $4) RETURNING *)
		SELECT `+cols+` FROM v`, owner, name, cfg, a.ID), a)
	if isUnique(err) {
		return View{}, db.Conflict("a view with this name already exists")
	}
	if err != nil {
		return View{}, fmt.Errorf("create entry view: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return View{}, fmt.Errorf("commit: %w", err)
	}
	return v, nil
}

// Update renames a view and, when in has a Config, replaces its config. The caller may change only
// their own personal views, and shared ones with ManageShared; anything else
// is ErrForbidden.
func (s *Store) Update(ctx context.Context, a Actor, id uuid.UUID, in Input) (View, error) {
	var name string
	var cfg json.RawMessage
	var err error
	if in.Config == nil {
		name, err = cleanName(in.Name)
	} else {
		name, cfg, err = s.clean(in)
	}
	if err != nil {
		return View{}, err
	}
	if _, err := s.editable(ctx, a, id); err != nil {
		return View{}, err
	}
	v, err := scan(s.pool.QueryRow(ctx, `WITH v AS (
			UPDATE entry_views SET name = $2, config = coalesce($3, config), updated_by = $4, updated_at = now()
			WHERE id = $1 RETURNING *)
		SELECT `+cols+` FROM v`, id, name, cfg, a.ID), a)
	if isUnique(err) {
		return View{}, db.Conflict("a view with this name already exists")
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return View{}, db.NotFound("entry view not found")
	}
	if err != nil {
		return View{}, fmt.Errorf("update entry view: %w", err)
	}
	return v, nil
}

// Delete removes a view, and with it every user's default pointing at it.
func (s *Store) Delete(ctx context.Context, a Actor, id uuid.UUID) (View, error) {
	v, err := s.editable(ctx, a, id)
	if err != nil {
		return View{}, err
	}
	err = s.pool.QueryRow(ctx, `DELETE FROM entry_views WHERE id = $1 RETURNING name`, id).Scan(&v.Name)
	if errors.Is(err, pgx.ErrNoRows) {
		return View{}, db.NotFound("entry view not found")
	}
	if err != nil {
		return View{}, fmt.Errorf("delete entry view: %w", err)
	}
	return v, nil
}

// ErrForbidden is returned when the caller sees a view but may not change it.
var ErrForbidden = errors.New("forbidden")

func (s *Store) editable(ctx context.Context, a Actor, id uuid.UUID) (View, error) {
	v, err := s.Get(ctx, a, id)
	if err != nil {
		return View{}, err
	}
	if !v.CanEdit {
		return View{}, ErrForbidden
	}
	return v, nil
}

// SetDefault makes id the caller's default view, or clears it when id is nil.
func (s *Store) SetDefault(ctx context.Context, a Actor, id *uuid.UUID) (View, error) {
	if id == nil {
		if _, err := s.pool.Exec(ctx, `DELETE FROM entry_view_defaults WHERE user_id = $1`, a.ID); err != nil {
			return View{}, fmt.Errorf("clear default entry view: %w", err)
		}
		return View{}, nil
	}
	v, err := s.Get(ctx, a, *id)
	if err != nil {
		return View{}, err
	}
	_, err = s.pool.Exec(ctx, `INSERT INTO entry_view_defaults (user_id, view_id) VALUES ($1, $2)
		ON CONFLICT (user_id) DO UPDATE SET view_id = EXCLUDED.view_id`, a.ID, *id)
	if db.IsForeignKeyViolation(err) {
		// The view was deleted after Get saw it.
		return View{}, db.NotFound("entry view not found")
	}
	if err != nil {
		return View{}, fmt.Errorf("set default entry view: %w", err)
	}
	return v, nil
}

// Columns returns the columns the user chose for a content type ('all', 'post'
// or 'page'), or nil when they never chose any.
func (s *Store) Columns(ctx context.Context, a Actor, contentType string) ([]Column, error) {
	if err := validType(contentType); err != nil {
		return nil, err
	}
	var raw json.RawMessage
	err := s.pool.QueryRow(ctx, `SELECT columns FROM entry_list_columns WHERE user_id = $1 AND content_type = $2`, a.ID, contentType).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("load entry list columns: %w", err)
	}
	var cols []Column
	if err := json.Unmarshal(raw, &cols); err != nil {
		return nil, fmt.Errorf("decode entry list columns: %w", err)
	}
	return cols, nil
}

// SetColumns stores the user's columns for a content type; an empty list
// forgets the choice.
func (s *Store) SetColumns(ctx context.Context, a Actor, contentType string, cols []Column) error {
	if err := validType(contentType); err != nil {
		return err
	}
	if err := validateColumns(s.model, contentType, cols, "columns"); err != nil {
		return err
	}
	if len(cols) == 0 {
		if _, err := s.pool.Exec(ctx, `DELETE FROM entry_list_columns WHERE user_id = $1 AND content_type = $2`, a.ID, contentType); err != nil {
			return fmt.Errorf("clear entry list columns: %w", err)
		}
		return nil
	}
	raw, err := json.Marshal(cols)
	if err != nil {
		return fmt.Errorf("encode entry list columns: %w", err)
	}
	_, err = s.pool.Exec(ctx, `INSERT INTO entry_list_columns (user_id, content_type, columns) VALUES ($1, $2, $3)
		ON CONFLICT (user_id, content_type) DO UPDATE SET columns = EXCLUDED.columns, updated_at = now()`, a.ID, contentType, raw)
	if err != nil {
		return fmt.Errorf("save entry list columns: %w", err)
	}
	return nil
}

func validType(t string) error {
	if t != "all" && t != "post" && t != "page" {
		return ValidationError{Msg: "type must be all, post or page", Field: "type"}
	}
	return nil
}
