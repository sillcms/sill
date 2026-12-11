package content

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/auth"
	"gocms/api/internal/db"
)

type Revision struct {
	ID        uuid.UUID       `json:"id"`
	EntryID   uuid.UUID       `json:"entry_id"`
	Title     string          `json:"title"`
	Slug      string          `json:"slug"`
	Status    string          `json:"status"`
	Body      json.RawMessage `json:"body,omitempty"`
	SEO       json.RawMessage `json:"seo,omitempty"`
	AuthorID  *uuid.UUID      `json:"author_id,omitempty"`
	CreatedAt time.Time       `json:"created_at"`
}

func (s *Store) saveRevisionTx(ctx context.Context, tx pgx.Tx, before Entry, in Input, editor *auth.User) error {
	if before.Title == in.Title && before.Slug == in.Slug && jsonEqual(before.Body, in.Body) && jsonEqual(before.SEO, in.SEO) {
		return nil
	}
	var authorID *uuid.UUID
	if editor != nil {
		authorID = &editor.ID
	}
	id, err := db.NewID()
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO entry_revisions
		(id, entry_id, title, slug, status, body, seo, author_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`, id, before.ID, before.Title,
		before.Slug, before.Status, before.Body, before.SEO, authorID); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `DELETE FROM entry_revisions WHERE id IN (
		SELECT id FROM entry_revisions WHERE entry_id = $1
		ORDER BY created_at DESC, id DESC OFFSET 50
	)`, before.ID)
	return err
}

func jsonEqual(a, b json.RawMessage) bool {
	var av, bv any
	return json.Unmarshal(a, &av) == nil && json.Unmarshal(b, &bv) == nil && reflect.DeepEqual(av, bv)
}

func (s *Store) ListRevisions(ctx context.Context, entryID uuid.UUID) ([]Revision, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, entry_id, title, slug, status, author_id, created_at
		FROM entry_revisions WHERE entry_id = $1 ORDER BY created_at DESC, id DESC`, entryID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Revision{}
	for rows.Next() {
		var r Revision
		if err := rows.Scan(&r.ID, &r.EntryID, &r.Title, &r.Slug, &r.Status, &r.AuthorID, &r.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) GetRevision(ctx context.Context, entryID, revisionID uuid.UUID) (Revision, error) {
	var r Revision
	err := s.pool.QueryRow(ctx, `SELECT id, entry_id, title, slug, status, body, seo, author_id, created_at
		FROM entry_revisions WHERE entry_id = $1 AND id = $2`, entryID, revisionID).Scan(
		&r.ID, &r.EntryID, &r.Title, &r.Slug, &r.Status, &r.Body, &r.SEO, &r.AuthorID, &r.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, ErrNotFound
	}
	return r, err
}

func (s *Store) RestoreRevision(ctx context.Context, entryID, revisionID uuid.UUID, editor *auth.User) (Entry, error) {
	r, err := s.GetRevision(ctx, entryID, revisionID)
	if err != nil {
		return Entry{}, err
	}
	current, err := s.Get(ctx, entryID)
	if err != nil {
		return Entry{}, err
	}
	group := current.TranslationGroup
	return s.Update(ctx, entryID, Input{Type: current.Type, Slug: r.Slug, Lang: current.Lang,
		TranslationGroup: &group, Title: r.Title, Body: r.Body, SEO: r.SEO}, editor)
}
