package content

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/auth"
	"gocms/api/internal/db"
	"gocms/api/internal/model"
	"gocms/api/internal/redirects"
	"gocms/api/internal/slug"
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
		if !u.Has(auth.CapEntriesPublishOwn) && !u.Has(auth.CapEntriesPublishAny) {
			return nil, ErrForbidden
		}
		if err := checkStatus(in.Status, in.PublishAt); err != nil {
			return nil, err
		}
		apply = func(id uuid.UUID) error {
			// Bulk never overrides the approval gate.
			_, err := s.setStatus(ctx, id, in.Status, in.PublishAt, u, false)
			return err
		}
	case BulkAddTag:
		if !u.Has(auth.CapEntriesEditOwn) && !u.Has(auth.CapEntriesEditAny) {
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
		if err := checkAuthor(ctx, s.pool, in.AuthorID, ""); err != nil {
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
	case errors.Is(err, ErrApprovalRequired):
		return ErrApprovalRequired.Error()
	case errors.Is(err, ErrConflict):
		return ErrConflict.Error()
	// Its own text names the other entry.
	case errors.Is(err, ErrAddressReserved):
		return ErrAddressReserved.Error()
	case errors.Is(err, db.ErrConflict):
		return err.Error()
	}
	slog.ErrorContext(ctx, "bulk entry action failed", "event", "entries.bulk_failed", "entry_id", id, "err", err)
	return "internal error"
}

// checkAuthor refuses an author_id that does not name an active user whose
// role may edit entries. lock is appended to the query, so a transaction can
// pass "FOR SHARE" to hold the user row until it commits.
func checkAuthor(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, id *uuid.UUID, lock string) error {
	if id == nil {
		return ValidationError{Msg: "author_id is required", Field: "author_id"}
	}
	var author auth.User
	var active bool
	err := q.QueryRow(ctx, `SELECT `+auth.RoleColumn("users.role")+`, deactivated_at IS NULL FROM users WHERE id = $1 `+lock, *id).
		Scan(author.ScanRole(), &active)
	if errors.Is(err, pgx.ErrNoRows) {
		return errUnknownAuthor
	}
	if err != nil {
		return err
	}
	if !active || !author.Has(auth.CapEntriesEditOwn) {
		return ValidationError{Msg: "author_id must name an active user who may edit entries", Field: "author_id"}
	}
	return nil
}

func (s *Store) setAuthor(ctx context.Context, id, authorID uuid.UUID, u *auth.User) error {
	allowed := func(before Entry) bool { return auth.CanSetAuthor(u, before.AuthorID, &authorID) }
	_, err := s.write(ctx, id, u, false, allowed, false, func(tx pgx.Tx) (Entry, error) {
		if err := CheckSaveTx(ctx, tx, id, u); err != nil {
			return Entry{}, err
		}
		// The request checked the author up front; check again under a row
		// lock, since the user may have been deactivated since.
		if err := checkAuthor(ctx, tx, &authorID, "FOR SHARE"); err != nil {
			return Entry{}, err
		}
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
// already has the tag is left as it is. Where TermsInDraftTx says so, the tag
// goes to the working draft and the public site is left alone.
func (s *Store) addTag(ctx context.Context, id, termID uuid.UUID, u *auth.User) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := redirects.LockAddressesTx(ctx, tx); err != nil {
			return err
		}
		before, err := ScanEntry(tx.QueryRow(ctx, `SELECT `+EntryCols+` FROM entries WHERE id = $1 FOR UPDATE`, id))
		if err != nil {
			return err
		}
		if err := CheckSaveTx(ctx, tx, id, u); err != nil {
			return err
		}
		inDraft, err := TermsInDraftTx(ctx, tx, id, before.Status)
		if err != nil {
			return err
		}
		if !inDraft {
			_, err := s.writeLockedTx(ctx, tx, before, u, false, nil, false, func(tx pgx.Tx) (Entry, error) {
				if err := checkTagTx(ctx, tx, termID, before.Lang); err != nil {
					return Entry{}, err
				}
				tag, err := tx.Exec(ctx, `INSERT INTO entry_terms (entry_id, term_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`, id, termID)
				if err != nil || tag.RowsAffected() == 0 {
					return before, err
				}
				return before, tagAddedTx(ctx, tx, id, u)
			})
			return err
		}
		lang, err := EditedLangTx(ctx, tx, id, before.Lang)
		if err != nil {
			return err
		}
		if err := checkTagTx(ctx, tx, termID, lang); err != nil {
			return err
		}
		ids, err := EditedTermIDsTx(ctx, tx, id, true)
		if err != nil || slices.Contains(ids, termID) {
			return err
		}
		if err := SaveDraftTermsTx(ctx, tx, id, append(ids, termID), editorID(u)); err != nil {
			return err
		}
		if err := tagAddedTx(ctx, tx, id, u); err != nil {
			return err
		}
		return publishEntryChangedTx(ctx, tx, before, u)
	})
}

func checkTagTx(ctx context.Context, tx pgx.Tx, termID uuid.UUID, entryLang string) error {
	var taxonomy, lang string
	err := tx.QueryRow(ctx, `SELECT taxonomy, lang FROM terms WHERE id = $1 FOR SHARE`, termID).Scan(&taxonomy, &lang)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && taxonomy != "tag" {
		return ValidationError{Msg: "term_id does not name a tag", Field: "term_id"}
	}
	if err != nil {
		return err
	}
	if lang != entryLang {
		return ValidationError{Msg: "the tag is in another language than the entry", Field: "term_id"}
	}
	return nil
}

// tagAddedTx records a tag added to the entry or its working draft.
func tagAddedTx(ctx context.Context, tx pgx.Tx, id uuid.UUID, u *auth.User) error {
	// Terms carry their own version, as in the terms API, so adding one
	// leaves the entry's version alone: bumping it would make open editors
	// stale and a scheduled draft need review. terms_version goes up
	// instead, which outdates an approval of the old term set.
	if _, err := tx.Exec(ctx, `UPDATE entries SET terms_version = terms_version + 1 WHERE id = $1`, id); err != nil {
		return err
	}
	return recordChangeTx(ctx, tx, id, u, nil)
}

// Duplicate copies an entry as a new draft owned by u, outside the source's
// translation group: for a live entry with a working draft it copies the
// draft. The copy's slug is the first free one of <slug>-copy, <slug>-copy-2,
// <slug>-copy-3 and so on, in the source's type and language.
func (s *Store) Duplicate(ctx context.Context, id uuid.UUID, u *auth.User) (Entry, error) {
	// Copying hands back the source's content, so it needs read access too.
	if !u.Has(auth.CapEntriesRead) {
		return Entry{}, ErrForbidden
	}
	src, err := s.GetForEdit(ctx, id)
	if err != nil {
		return Entry{}, err
	}
	if !auth.CanAccessEntry(u, src.AuthorID) {
		return Entry{}, ErrForbidden
	}
	excerpt := src.Excerpt
	fields, err := s.copiedFields(src)
	if err != nil {
		return Entry{}, err
	}
	commentsClosed := src.CommentsClosed
	in := Input{Type: src.Type, Fields: fields, Lang: src.Lang, Title: copyTitle(src.Title), Body: src.Body, SEO: src.SEO,
		CoverMediaID: OptionalID{Set: true, ID: src.CoverMediaID}, Excerpt: &excerpt, CommentsClosed: &commentsClosed, FocusKeyword: &src.FocusKeyword}
	// A concurrent create can take the chosen slug before the insert; pick
	// again a few times before passing the conflict on.
	for attempt := 1; ; attempt++ {
		if in.Slug, err = s.copySlug(ctx, src); err != nil {
			return Entry{}, err
		}
		e, err := s.create(ctx, in, u, func(tx pgx.Tx, e Entry) error {
			// The terms the admin shows for the source: its working draft's
			// term set when the draft holds one, as with its content.
			_, err := tx.Exec(ctx, `INSERT INTO entry_terms (entry_id, term_id)
				SELECT $1, et.term_id FROM (
					SELECT term_id FROM entry_draft_terms
					WHERE entry_id = $2 AND EXISTS (SELECT 1 FROM entry_drafts WHERE entry_id = $2 AND has_terms)
					UNION ALL
					SELECT term_id FROM entry_terms
					WHERE entry_id = $2 AND NOT EXISTS (SELECT 1 FROM entry_drafts WHERE entry_id = $2 AND has_terms)
				) et JOIN terms t ON t.id = et.term_id AND t.lang = $3`, e.ID, src.ID, e.Lang)
			return err
		})
		if errors.Is(err, ErrConflict) && attempt < 5 {
			continue
		}
		return e, err
	}
}

// copiedFields is src's custom fields for a copy, without the unique ones.
func (s *Store) copiedFields(src Entry) (json.RawMessage, error) {
	t, _ := s.model.Type(src.Type)
	stored, err := model.ParseValues(src.fields)
	if err != nil {
		return nil, fmt.Errorf("decode stored fields: %w", err)
	}
	values := t.Visible(stored)
	for _, f := range t.Fields {
		if f.Unique && f.Required {
			return nil, refuseField(f, "must be unique and is required, so this entry cannot be duplicated")
		}
		if f.Unique {
			delete(values, f.Key)
		}
	}
	return values.JSON()
}

// copySuffix is what Duplicate appends to the source's title.
const copySuffix = " (copy)"

// copyTitle is title with copySuffix, cutting title on a UTF-8 boundary so
// the result stays within the 500-byte title limit.
func copyTitle(title string) string {
	limit := 500 - len(copySuffix)
	if len(title) > limit {
		title = title[:limit]
		for !utf8.ValidString(title) {
			title = title[:len(title)-1]
		}
	}
	return title + copySuffix
}

// copySlug picks the first free copy slug for src. A concurrent duplicate can
// still take it first, which the insert reports as ErrConflict.
func (s *Store) copySlug(ctx context.Context, src Entry) (string, error) {
	// Room for "-copy-NNN" within the 200-character slug limit.
	base := strings.TrimRight(slug.TruncateBytes(src.Slug, 190), "-") + "-copy"
	rows, err := s.pool.Query(ctx, `SELECT slug FROM (SELECT type, lang, slug FROM entries
		UNION ALL SELECT type, lang, slug FROM `+reservedAddressesSQL+` r) a
		WHERE type = $1 AND lang = $2 AND (slug = $3 OR slug LIKE $3 || '-%')`,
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
