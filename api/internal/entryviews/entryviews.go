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
)

const (
	maxNameRunes   = 80
	maxConfigBytes = 8 << 10
	// MaxPersonal and MaxShared bound the lists the picker loads whole.
	MaxPersonal = 50
	MaxShared   = 100
)

// ValidationError is input the API refuses with 422.
type ValidationError struct {
	Msg   string
	Field string
}

func (e ValidationError) Error() string { return e.Msg }

// ValidationField names the input field the message belongs to.
func (e ValidationError) ValidationField() string { return e.Field }

// Actor names who is asking: their id and whether they may change shared views.
type Actor struct {
	ID           uuid.UUID
	ManageShared bool
}

// Input is the body of a create or update. Shared only matters on create: a
// view never moves between personal and shared.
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

// List is what the picker needs: the views the caller can see and the one
// their entries list opens with, if any.
type List struct {
	Views         []View     `json:"views"`
	DefaultViewID *uuid.UUID `json:"default_view_id"`
}

type Store struct{ pool *pgxpool.Pool }

func NewStore(pool *pgxpool.Pool) *Store { return &Store{pool: pool} }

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
	if owner == nil {
		return a.ManageShared
	}
	return *owner == a.ID
}

// List returns the caller's own views, then the shared ones, by name.
func (s *Store) List(ctx context.Context, a Actor) (List, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+cols+` FROM entry_views v
		WHERE v.owner_id IS NULL OR v.owner_id = $1
		ORDER BY v.owner_id IS NULL, lower(v.name), v.id`, a.ID)
	if err != nil {
		return List{}, fmt.Errorf("list entry views: %w", err)
	}
	defer rows.Close()
	out := List{Views: []View{}}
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

func clean(in Input) (string, json.RawMessage, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" || utf8.RuneCountInString(name) > maxNameRunes {
		return "", nil, ValidationError{Msg: fmt.Sprintf("name must be 1 to %d characters", maxNameRunes), Field: "name"}
	}
	var obj map[string]json.RawMessage
	if len(in.Config) > maxConfigBytes || json.Unmarshal(in.Config, &obj) != nil || obj == nil {
		return "", nil, ValidationError{Msg: fmt.Sprintf("config must be a JSON object of at most %d bytes", maxConfigBytes), Field: "config"}
	}
	return name, in.Config, nil
}

func isUnique(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "23505"
}

// Create saves a view. A shared view needs a.ManageShared; the caller
// checks that first so the refusal is a 403.
func (s *Store) Create(ctx context.Context, a Actor, in Input) (View, error) {
	name, cfg, err := clean(in)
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

// Update renames a view and replaces its config. The caller may change only
// their own personal views, and shared ones with ManageShared; anything else
// is ErrForbidden.
func (s *Store) Update(ctx context.Context, a Actor, id uuid.UUID, in Input) (View, error) {
	name, cfg, err := clean(in)
	if err != nil {
		return View{}, err
	}
	if _, err := s.editable(ctx, a, id); err != nil {
		return View{}, err
	}
	v, err := scan(s.pool.QueryRow(ctx, `WITH v AS (
			UPDATE entry_views SET name = $2, config = $3, updated_by = $4, updated_at = now()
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
func (s *Store) Delete(ctx context.Context, a Actor, id uuid.UUID) error {
	if _, err := s.editable(ctx, a, id); err != nil {
		return err
	}
	if _, err := s.pool.Exec(ctx, `DELETE FROM entry_views WHERE id = $1`, id); err != nil {
		return fmt.Errorf("delete entry view: %w", err)
	}
	return nil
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
func (s *Store) SetDefault(ctx context.Context, a Actor, id *uuid.UUID) error {
	if id == nil {
		if _, err := s.pool.Exec(ctx, `DELETE FROM entry_view_defaults WHERE user_id = $1`, a.ID); err != nil {
			return fmt.Errorf("clear default entry view: %w", err)
		}
		return nil
	}
	if _, err := s.Get(ctx, a, *id); err != nil {
		return err
	}
	_, err := s.pool.Exec(ctx, `INSERT INTO entry_view_defaults (user_id, view_id) VALUES ($1, $2)
		ON CONFLICT (user_id) DO UPDATE SET view_id = EXCLUDED.view_id`, a.ID, *id)
	if err != nil {
		return fmt.Errorf("set default entry view: %w", err)
	}
	return nil
}
