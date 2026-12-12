package content

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/auth"
)

// MaxBulkIDs is the most entries one bulk request may name.
const MaxBulkIDs = 100

// Bulk actions.
const (
	BulkStatus    = "status"
	BulkAddTag    = "add_tag"
	BulkSetAuthor = "set_author"
)

// BulkInput is a bulk action on up to MaxBulkIDs entries. Status and
// PublishAt go with BulkStatus, TermID with BulkAddTag and AuthorID with
// BulkSetAuthor.
type BulkInput struct {
	IDs       []uuid.UUID `json:"ids"`
	Action    string      `json:"action"`
	Status    string      `json:"status"`
	PublishAt *time.Time  `json:"publish_at,omitempty"`
	TermID    *uuid.UUID  `json:"term_id,omitempty"`
	AuthorID  *uuid.UUID  `json:"author_id,omitempty"`
}

// BulkResult is one entry's outcome. Error is set when OK is false.
type BulkResult struct {
	ID    uuid.UUID `json:"id"`
	OK    bool      `json:"ok"`
	Error string    `json:"error,omitempty"`
}

// Bulk runs one action on each entry in in.IDs, each in its own transaction
// through write, so a refused entry leaves the others to go ahead. A request
// the caller's role cannot make at all is refused whole with ErrForbidden.
func (s *Store) Bulk(ctx context.Context, in BulkInput, u *auth.User) ([]BulkResult, error) {
	if len(in.IDs) == 0 || len(in.IDs) > MaxBulkIDs {
		return nil, ValidationError{Msg: fmt.Sprintf("ids must name 1 to %d entries", MaxBulkIDs), Field: "ids"}
	}
	var apply func(id uuid.UUID) error
	switch in.Action {
	case BulkStatus:
		if !u.Has(auth.CapEntriesPublishOwn) {
			return nil, ErrForbidden
		}
		if err := checkStatus(in.Status, in.PublishAt); err != nil {
			return nil, err
		}
		allowed := func(before Entry) bool { return auth.CanPublishEntry(u, before.AuthorID) }
		apply = func(id uuid.UUID) error {
			_, err := s.setStatus(ctx, id, in.Status, in.PublishAt, u, allowed)
			return err
		}
	case BulkAddTag:
		if !u.Has(auth.CapEntriesEditOwn) {
			return nil, ErrForbidden
		}
		if in.TermID == nil {
			return nil, ValidationError{Msg: "term_id is required", Field: "term_id"}
		}
		apply = func(id uuid.UUID) error { return s.addTag(ctx, id, *in.TermID, u) }
	case BulkSetAuthor:
		if !u.Has(auth.CapEntriesEditAny) {
			return nil, ErrForbidden
		}
		if err := s.checkAuthor(ctx, in.AuthorID); err != nil {
			return nil, err
		}
		apply = func(id uuid.UUID) error { return s.setAuthor(ctx, id, *in.AuthorID, u) }
	default:
		return nil, ValidationError{Msg: "action must be status, add_tag or set_author", Field: "action"}
	}
	results := make([]BulkResult, 0, len(in.IDs))
	for _, id := range in.IDs {
		err := apply(id)
		results = append(results, BulkResult{ID: id, OK: err == nil, Error: bulkError(ctx, id, err)})
	}
	return results, nil
}

// bulkError is the text a client sees for one entry's failure. Unexpected
// errors are logged here because the request as a whole still succeeds.
func bulkError(ctx context.Context, id uuid.UUID, err error) string {
	if err == nil {
		return ""
	}
	if ve, ok := errors.AsType[ValidationError](err); ok {
		return ve.Msg
	}
	if sv, ok := errors.AsType[StaleVersionError](err); ok {
		return sv.Error()
	}
	switch {
	case errors.Is(err, ErrForbidden):
		return "forbidden"
	case errors.Is(err, ErrNotFound):
		return "not found"
	case errors.Is(err, ErrConflict):
		return ErrConflict.Error()
	}
	slog.ErrorContext(ctx, "bulk entry action failed", "event", "entries.bulk_failed", "entry_id", id, "err", err)
	return "internal error"
}

// checkAuthor refuses an author_id that does not name an active user whose
// role may edit entries.
func (s *Store) checkAuthor(ctx context.Context, id *uuid.UUID) error {
	if id == nil {
		return ValidationError{Msg: "author_id is required", Field: "author_id"}
	}
	var role string
	var active bool
	err := s.pool.QueryRow(ctx, `SELECT role, deactivated_at IS NULL FROM users WHERE id = $1`, *id).Scan(&role, &active)
	if errors.Is(err, pgx.ErrNoRows) {
		return errUnknownAuthor
	}
	if err != nil {
		return err
	}
	if !active || !(&auth.User{Role: auth.Role(role)}).Has(auth.CapEntriesEditOwn) {
		return ValidationError{Msg: "author_id must name an active user who may edit entries", Field: "author_id"}
	}
	return nil
}

func (s *Store) setAuthor(ctx context.Context, id, authorID uuid.UUID, u *auth.User) error {
	allowed := func(before Entry) bool { return auth.CanEditEntry(u, before.AuthorID, before.Status) }
	_, err := s.write(ctx, id, u, false, allowed, false, func(tx pgx.Tx) (Entry, error) {
		e, err := ScanEntry(tx.QueryRow(ctx, `UPDATE entries SET author_id = $2, version = version + 1, updated_at = now()
			WHERE id = $1 RETURNING `+EntryCols, id, authorID))
		if err != nil {
			return Entry{}, err
		}
		return e, recordChangeTx(ctx, tx, id, u, nil)
	})
	return err
}

// addTag adds the tag termID to an entry in the tag's language. An entry that
// already has the tag is left as it is.
func (s *Store) addTag(ctx context.Context, id, termID uuid.UUID, u *auth.User) error {
	allowed := func(before Entry) bool { return auth.CanEditEntry(u, before.AuthorID, before.Status) }
	_, err := s.write(ctx, id, u, false, allowed, false, func(tx pgx.Tx) (Entry, error) {
		var taxonomy, lang string
		err := tx.QueryRow(ctx, `SELECT taxonomy, lang FROM terms WHERE id = $1 FOR SHARE`, termID).Scan(&taxonomy, &lang)
		if errors.Is(err, pgx.ErrNoRows) || err == nil && taxonomy != "tag" {
			return Entry{}, ValidationError{Msg: "term_id does not name a tag", Field: "term_id"}
		}
		if err != nil {
			return Entry{}, err
		}
		before, err := ScanEntry(tx.QueryRow(ctx, `SELECT `+EntryCols+` FROM entries WHERE id = $1`, id))
		if err != nil {
			return Entry{}, err
		}
		if lang != before.Lang {
			return Entry{}, ValidationError{Msg: "the tag is in another language than the entry", Field: "term_id"}
		}
		tag, err := tx.Exec(ctx, `INSERT INTO entry_terms (entry_id, term_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`, id, termID)
		if err != nil {
			return Entry{}, err
		}
		if tag.RowsAffected() == 0 {
			return before, nil
		}
		e, err := bumpVersionTx(ctx, tx, id)
		if err != nil {
			return Entry{}, err
		}
		return e, recordChangeTx(ctx, tx, id, u, nil)
	})
	return err
}

// Duplicate copies an entry as a new draft owned by u, outside the source's
// translation group: for a live entry with a working draft it copies the
// draft. The copy's slug is the first free one of <slug>-copy, <slug>-copy-2,
// <slug>-copy-3 and so on, in the source's type and language.
func (s *Store) Duplicate(ctx context.Context, id uuid.UUID, u *auth.User) (Entry, error) {
	src, err := s.GetForEdit(ctx, id)
	if err != nil {
		return Entry{}, err
	}
	if !auth.CanAccessEntry(u, src.AuthorID) {
		return Entry{}, ErrForbidden
	}
	slug, err := s.copySlug(ctx, src)
	if err != nil {
		return Entry{}, err
	}
	excerpt := src.Excerpt
	in := Input{Type: src.Type, Slug: slug, Lang: src.Lang, Title: src.Title + " (copy)", Body: src.Body, SEO: src.SEO,
		CoverMediaID: OptionalID{Set: true, ID: src.CoverMediaID}, Excerpt: &excerpt}
	return s.create(ctx, in, u, func(tx pgx.Tx, e Entry) error {
		_, err := tx.Exec(ctx, `INSERT INTO entry_terms (entry_id, term_id)
			SELECT $1, et.term_id FROM entry_terms et JOIN terms t ON t.id = et.term_id AND t.lang = $3
			WHERE et.entry_id = $2`, e.ID, src.ID, e.Lang)
		return err
	})
}

// copySlug picks the first free copy slug for src. A concurrent duplicate can
// still take it first, which the insert reports as ErrConflict.
func (s *Store) copySlug(ctx context.Context, src Entry) (string, error) {
	// Room for "-copy-NNN" within the 200-character slug limit.
	base := strings.TrimRight(src.Slug[:min(len(src.Slug), 190)], "-") + "-copy"
	rows, err := s.pool.Query(ctx, `SELECT slug FROM entries WHERE type = $1 AND lang = $2 AND (slug = $3 OR slug LIKE $3 || '-%')`,
		src.Type, src.Lang, base)
	if err != nil {
		return "", err
	}
	taken, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return "", err
	}
	used := make(map[string]bool, len(taken))
	for _, slug := range taken {
		used[slug] = true
	}
	slug := base
	for n := 2; used[slug]; n++ {
		slug = fmt.Sprintf("%s-%d", base, n)
	}
	return slug, nil
}
