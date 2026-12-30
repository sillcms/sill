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
	"gocms/api/internal/deploy"
	"gocms/api/internal/model"
)

type Revision struct {
	ID      uuid.UUID       `json:"id"`
	EntryID uuid.UUID       `json:"entry_id"`
	Title   string          `json:"title"`
	Slug    string          `json:"slug"`
	Status  string          `json:"status"`
	Body    json.RawMessage `json:"body,omitempty"`
	SEO     json.RawMessage `json:"seo,omitempty"`
	// Fields holds the custom fields the entry's type declares today, set with
	// Body and SEO.
	Fields json.RawMessage `json:"fields,omitempty"`
	// FocusKeyword is set with Body too.
	FocusKeyword   string     `json:"focus_keyword,omitempty"`
	CommentsClosed bool       `json:"comments_closed"`
	AuthorID       *uuid.UUID `json:"author_id,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
	// AuthorName, Note and ActorType describe the save that replaced this
	// version: who made it, what they said it changed, and whether they
	// worked through an API token or OAuth app ("agent") or not ("person").
	AuthorName string `json:"author_name"`
	Note       string `json:"note"`
	ActorType  string `json:"actor_type"`
	// Impersonator is the administrator who made the save while viewing the
	// admin as its author, or null.
	Impersonator *Impersonator `json:"impersonator,omitempty"`

	// fields is what the revision stored, and fieldsType the entry's type then.
	fields     json.RawMessage
	fieldsType string
	// excerpt is kept in fields under revisionExcerptKey: the table predates
	// excerpts, and the key cannot collide with a custom field.
	excerpt    string
	hasExcerpt bool
}

// Actor types a revision records.
const (
	ActorPerson = "person"
	ActorAgent  = "agent"
)

// revisionCols reads a revision joined with its author as users u.
// and with its impersonator as users iu (revisionFrom).
const revisionCols = `r.id, r.entry_id, r.title, r.slug, r.status, r.author_id, r.created_at,
	coalesce(nullif(u.display_name, ''), u.name, ''), r.note, r.actor_type, r.comments_closed,
	iu.id, coalesce(nullif(iu.display_name, ''), iu.name, '')`

const revisionFrom = ` FROM entry_revisions r LEFT JOIN users u ON u.id = r.author_id
	LEFT JOIN users iu ON iu.id = r.impersonator_id`

func scanRevisionFields(r *Revision) []any {
	r.Impersonator = &Impersonator{}
	return []any{&r.ID, &r.EntryID, &r.Title, &r.Slug, &r.Status, &r.AuthorID, &r.CreatedAt, &r.AuthorName, &r.Note, &r.ActorType, &r.CommentsClosed,
		&r.Impersonator.ID, &r.Impersonator.Name}
}

// dropEmptyImpersonator clears the impersonator scanRevisionFields prepared
// when the revision has none.
func dropEmptyImpersonator(r *Revision) {
	if r.Impersonator != nil && r.Impersonator.ID == nil {
		r.Impersonator = nil
	}
}

func (s *Store) saveRevisionTx(ctx context.Context, tx pgx.Tx, before Entry, in Input, editor *auth.User) error {
	if before.Title == in.Title && before.Slug == in.Slug && jsonEqual(before.Body, in.Body) && jsonEqual(before.SEO, in.SEO) &&
		before.Excerpt == *in.Excerpt && before.CommentsClosed == *in.CommentsClosed && fieldsEqual(before.fields, in.fields) {
		return nil
	}
	var authorID *uuid.UUID
	actorType := ActorPerson
	if editor != nil {
		authorID = &editor.ID
		if editor.Agent != "" {
			actorType = ActorAgent
		}
	}
	fields, err := withRevisionExcerpt(before.fields, before.Excerpt)
	if err != nil {
		return err
	}
	id, err := db.NewID()
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO entry_revisions
		(id, entry_id, title, slug, status, body, seo, author_id, note, actor_type, impersonator_id, fields, fields_type, comments_closed)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)`, id, before.ID, before.Title,
		before.Slug, before.Status, before.Body, before.SEO, authorID, *in.revisionNote(false), actorType,
		deploy.ImpersonatorFrom(ctx), fields, before.Type, before.CommentsClosed); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `DELETE FROM entry_revisions WHERE id IN (
		SELECT id FROM entry_revisions WHERE entry_id = $1
		ORDER BY created_at DESC, id DESC OFFSET 50
	)`, before.ID)
	return err
}

// revisionExcerptKey is where a revision's stored custom fields hold the
// excerpt. The model refuses a field key that starts with "_", so no type can
// declare it, and it never reaches the entry or the public site.
const revisionExcerptKey = "_excerpt"

func revisionExcerpt(stored json.RawMessage) (string, bool) {
	values, err := model.ParseValues(stored)
	if err != nil {
		return "", false
	}
	raw, ok := values[revisionExcerptKey]
	if !ok {
		return "", false
	}
	var excerpt string
	if json.Unmarshal(raw, &excerpt) != nil {
		return "", false
	}
	return excerpt, true
}

func withRevisionExcerpt(stored json.RawMessage, excerpt string) (json.RawMessage, error) {
	values, err := model.ParseValues(stored)
	if err != nil {
		return nil, err
	}
	if values[revisionExcerptKey], err = json.Marshal(excerpt); err != nil {
		return nil, err
	}
	return values.JSON()
}

func jsonEqual(a, b json.RawMessage) bool {
	var av, bv any
	return json.Unmarshal(a, &av) == nil && json.Unmarshal(b, &bv) == nil && reflect.DeepEqual(av, bv)
}

func (s *Store) ListRevisions(ctx context.Context, entryID uuid.UUID) ([]Revision, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+revisionCols+revisionFrom+`
		WHERE r.entry_id = $1 ORDER BY r.created_at DESC, r.id DESC`, entryID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Revision{}
	for rows.Next() {
		var r Revision
		if err := rows.Scan(scanRevisionFields(&r)...); err != nil {
			return nil, err
		}
		dropEmptyImpersonator(&r)
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) GetRevision(ctx context.Context, entryID, revisionID uuid.UUID) (Revision, error) {
	var r Revision
	var typ string
	err := s.pool.QueryRow(ctx, `SELECT `+revisionCols+`, r.body, r.seo, r.fields, r.fields_type,
		(SELECT type FROM entries WHERE id = r.entry_id)`+revisionFrom+`
		WHERE r.entry_id = $1 AND r.id = $2`, entryID, revisionID).Scan(
		append(scanRevisionFields(&r), &r.Body, &r.SEO, &r.fields, &r.fieldsType, &typ)...)
	dropEmptyImpersonator(&r)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, ErrNotFound
	}
	if err != nil {
		return r, err
	}
	r.excerpt, r.hasExcerpt = revisionExcerpt(r.fields)
	carried, err := s.carryFields(r.fieldsType, typ, r.fields)
	r.Fields, _ = s.visibleFields(typ, carried)
	r.FocusKeyword = FocusKeyword(carried)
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
	t, err := checkType(s.model, current.Type)
	if err != nil {
		return Entry{}, err
	}
	fields, err := s.restoredFields(r, t)
	if err != nil {
		return Entry{}, err
	}
	excerpt := current.Excerpt
	if r.hasExcerpt {
		excerpt = r.excerpt
	}
	group := current.TranslationGroup
	return s.Update(ctx, entryID, Input{Type: current.Type, Slug: r.Slug, Lang: current.Lang,
		TranslationGroup: &group, Title: r.Title, Body: r.Body, SEO: r.SEO, Fields: fields, Excerpt: &excerpt,
		FocusKeyword: &r.FocusKeyword, CommentsClosed: &r.CommentsClosed, restore: true}, editor)
}
