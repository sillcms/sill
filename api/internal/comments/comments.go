// Package comments stores visitor comments and moderates their state. The
// store never renders or accepts a comment; those belong to the public form.
package comments

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/mail"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/db"
	"gocms/api/internal/deploy"
)

const (
	StatePending  = "pending"
	StateApproved = "approved"
	StateSpam     = "spam"
	StateTrash    = "trash"
)

var (
	ErrNotFound = db.NotFound("comment not found")
	ErrStale    = db.Conflict("a comment changed since it was read; reload it and save again")
)

// ValidationError is safe to show to API callers.
type ValidationError struct {
	Msg   string
	Field string
}

func (e ValidationError) Error() string { return e.Msg }

// ValidationField names the input field the message belongs to.
func (e ValidationError) ValidationField() string { return e.Field }

// EntryRef is the entry a comment belongs to. Restricted is set, and all but
// the id and language left out, for one the caller may not open. The list
// filters by language, so that is no secret.
type EntryRef struct {
	ID         uuid.UUID  `json:"id"`
	Type       string     `json:"type,omitempty"`
	Slug       string     `json:"slug,omitempty"`
	Lang       string     `json:"lang,omitempty"`
	Title      string     `json:"title,omitempty"`
	Status     string     `json:"status,omitempty"`
	Restricted bool       `json:"restricted,omitempty"`
	AuthorID   *uuid.UUID `json:"-"`
}

// For is what u may see of the entry: everything of a published one, which
// visitors can read too, and otherwise only what the entry itself would show u.
func (e EntryRef) For(u *auth.User) EntryRef {
	if e.Status == "published" || u.Has(auth.CapEntriesRead) && auth.CanAccessEntry(u, e.AuthorID) {
		return e
	}
	return EntryRef{ID: e.ID, Lang: e.Lang, Restricted: true}
}

// Comment is one stored comment. Email is shown only behind comments:moderate.
type Comment struct {
	ID             uuid.UUID  `json:"id"`
	EntryID        uuid.UUID  `json:"entry_id"`
	ParentID       *uuid.UUID `json:"parent_id,omitempty"`
	Name           string     `json:"name"`
	Email          *string    `json:"email,omitempty"`
	Body           string     `json:"body"`
	State          string     `json:"state"`
	Version        int        `json:"version"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
	StateChangedAt time.Time  `json:"state_changed_at"`
	Source         string     `json:"source,omitempty"`
	OriginalID     string     `json:"original_id,omitempty"`
	OriginalDate   *time.Time `json:"original_date,omitempty"`
	Entry          EntryRef   `json:"entry"`
}

// ListFilter narrows the moderation list. Email is normalized before it is
// matched, as it will be when comments are stored.
type ListFilter struct {
	State   string
	EntryID *uuid.UUID
	Lang    string
	Email   string
	Limit   int
	Offset  int
}

type Store struct {
	pool   *pgxpool.Pool
	notify deploy.PublicChangeNotifier
}

func NewStore(pool *pgxpool.Pool, notify deploy.PublicChangeNotifier) *Store {
	return &Store{pool: pool, notify: deploy.RequireNotifier(notify)}
}

func validState(state string) bool {
	switch state {
	case StatePending, StateApproved, StateSpam, StateTrash:
		return true
	}
	return false
}

func checkState(state string) error {
	if !validState(state) {
		return ValidationError{Msg: "state must be pending, approved, spam or trash", Field: "state"}
	}
	return nil
}

// NormalizeEmail is the exact form stored and matched for an address.
func NormalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

func checkEmail(email string) error {
	if email == "" || len(email) > 254 || !utf8.ValidString(email) || strings.IndexFunc(email, unicode.IsControl) >= 0 {
		return ValidationError{Msg: "email must be an email address", Field: "email"}
	}
	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Address != email {
		return ValidationError{Msg: "email must be an email address", Field: "email"}
	}
	return nil
}

const selectCols = `c.id, c.entry_id, c.parent_id, c.name, c.email, c.body, c.state, c.version,
	c.created_at, c.updated_at, c.state_changed_at, c.source, c.original_id, c.original_date,
	e.type, e.slug, e.lang, e.title, e.status, e.author_id`

func scanComment(row pgx.Row) (Comment, error) {
	var out Comment
	err := row.Scan(&out.ID, &out.EntryID, &out.ParentID, &out.Name, &out.Email, &out.Body, &out.State, &out.Version,
		&out.CreatedAt, &out.UpdatedAt, &out.StateChangedAt, &out.Source, &out.OriginalID, &out.OriginalDate,
		&out.Entry.Type, &out.Entry.Slug, &out.Entry.Lang, &out.Entry.Title, &out.Entry.Status, &out.Entry.AuthorID)
	out.Entry.ID = out.EntryID
	if errors.Is(err, pgx.ErrNoRows) {
		return out, ErrNotFound
	}
	return out, err
}

func collectComments(rows pgx.Rows, err error) ([]Comment, error) {
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Comment, error) {
		var out Comment
		err := row.Scan(&out.ID, &out.EntryID, &out.ParentID, &out.Name, &out.Email, &out.Body, &out.State, &out.Version,
			&out.CreatedAt, &out.UpdatedAt, &out.StateChangedAt, &out.Source, &out.OriginalID, &out.OriginalDate,
			&out.Entry.Type, &out.Entry.Slug, &out.Entry.Lang, &out.Entry.Title, &out.Entry.Status, &out.Entry.AuthorID)
		out.Entry.ID = out.EntryID
		return out, err
	})
}

// PublicComment is what a visitor may read of one approved comment. It has
// no email address or moderation state, so neither can be exposed by the
// public API.
type PublicComment struct {
	ID        uuid.UUID  `json:"id"`
	ParentID  *uuid.UUID `json:"parent_id,omitempty"`
	Name      string     `json:"name"`
	Body      string     `json:"body"`
	CreatedAt time.Time  `json:"created_at"`
}

// MaxPublicComments is how many comments of one entry visitors may read at once.
const MaxPublicComments = 200

// ListTimeout bounds the visitor read, as content.ListTimeout does for the
// other public lists.
const ListTimeout = 3 * time.Second

// ListApprovedForEntry returns the approved comments of one published entry,
// oldest first and a first comment before its replies, and whether more than
// MaxPublicComments are visible. An approved reply is visible only under an
// approved first comment. It is ErrNotFound when the entry is not published or
// its type is not one of types, and db.ErrTimeout past ListTimeout. The
// single query keeps the visitor read to one database round trip.
func (s *Store) ListApprovedForEntry(ctx context.Context, entryID uuid.UUID, types []string) ([]PublicComment, bool, error) {
	type answer struct {
		published bool
		list      []PublicComment
	}
	found, err := db.ReadWithin(ctx, s.pool, ListTimeout, func(rows pgx.Rows, err error) (answer, error) {
		if err != nil {
			return answer{}, err
		}
		return pgx.CollectExactlyOneRow(rows, func(row pgx.CollectableRow) (answer, error) {
			var a answer
			err := row.Scan(&a.published, &a.list)
			return a, err
		})
	}, `WITH visible AS (
		SELECT c.id, c.parent_id, c.name, c.body, c.created_at
		FROM comments c
		WHERE c.entry_id = $1 AND c.state = 'approved'
			AND (c.parent_id IS NULL OR EXISTS (
				SELECT 1 FROM comments parent
				WHERE parent.id = c.parent_id AND parent.entry_id = c.entry_id AND parent.state = 'approved'
			))
		ORDER BY c.created_at, c.parent_id IS NOT NULL, c.id
		LIMIT 201
	)
	SELECT EXISTS (SELECT 1 FROM entries WHERE id = $1 AND status = 'published' AND type = ANY($2)
			AND lang IN (SELECT code FROM languages WHERE active)),
		COALESCE((SELECT json_agg(json_build_object(
			'id', id, 'parent_id', parent_id, 'name', name, 'body', body, 'created_at', created_at
		) ORDER BY created_at, parent_id IS NOT NULL, id) FROM visible), '[]'::json)`, entryID, types)
	if err != nil {
		return nil, false, err
	}
	if !found.published {
		return nil, false, ErrNotFound
	}
	if len(found.list) > MaxPublicComments {
		return found.list[:MaxPublicComments], true, nil
	}
	return found.list, false, nil
}

// List returns one page and the number of comments the filters match.
func (s *Store) List(ctx context.Context, f ListFilter) ([]Comment, int, error) {
	if f.State == "" {
		f.State = StatePending
	}
	if err := checkState(f.State); err != nil {
		return nil, 0, err
	}
	args := []any{f.State}
	where := `c.state = $1`
	if f.EntryID != nil {
		args = append(args, *f.EntryID)
		where += fmt.Sprintf(` AND c.entry_id = $%d`, len(args))
	}
	if f.Lang != "" {
		args = append(args, f.Lang)
		where += fmt.Sprintf(` AND e.lang = $%d`, len(args))
	}
	if f.Email != "" {
		email := NormalizeEmail(f.Email)
		if err := checkEmail(email); err != nil {
			return nil, 0, err
		}
		args = append(args, email)
		where += fmt.Sprintf(` AND lower(c.email) = $%d`, len(args))
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 100 {
		limit = 100
	}
	countArgs := args
	args = append(args[:len(args):len(args)], limit, max(f.Offset, 0))
	// One snapshot, so that the page and the total agree.
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	list, err := collectComments(tx.Query(ctx, `SELECT `+selectCols+`
		FROM comments c JOIN entries e ON e.id = c.entry_id
		WHERE `+where+` ORDER BY c.created_at DESC, c.id DESC LIMIT $`+fmt.Sprint(len(args)-1)+` OFFSET $`+fmt.Sprint(len(args)), args...))
	if err != nil {
		return nil, 0, err
	}
	var total int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM comments c JOIN entries e ON e.id = c.entry_id WHERE `+where, countArgs...).Scan(&total); err != nil {
		return nil, 0, err
	}
	return list, total, nil
}

// Get reads one comment with its entry.
func (s *Store) Get(ctx context.Context, id uuid.UUID) (Comment, error) {
	return get(ctx, s.pool, id)
}

// get reads from a pool or a transaction.
func get(ctx context.Context, q interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}, id uuid.UUID) (Comment, error) {
	return scanComment(q.QueryRow(ctx, `SELECT `+selectCols+`
		FROM comments c JOIN entries e ON e.id = c.entry_id WHERE c.id = $1`, id))
}

// VersionedItem names one row a bulk state change must still match.
type VersionedItem struct {
	ID      uuid.UUID `json:"id"`
	Version int       `json:"version"`
}

type rowState struct {
	id       uuid.UUID
	entryID  uuid.UUID
	parentID *uuid.UUID
	state    string
	version  int
	email    *string
}

func visible(row rowState, states map[uuid.UUID]rowState) bool {
	if row.state != StateApproved {
		return false
	}
	if row.parentID == nil {
		return true
	}
	parent, ok := states[*row.parentID]
	return ok && parent.state == StateApproved
}

func copyRows(rows map[uuid.UUID]rowState) map[uuid.UUID]rowState {
	out := make(map[uuid.UUID]rowState, len(rows))
	for id, row := range rows {
		out[id] = row
	}
	return out
}

// visibilityChanges compares every loaded comment row, not only whether an
// entry still has one visible comment: a newly visible reply under an already
// visible first comment changes the page too.
func visibilityChanges(before, after map[uuid.UUID]rowState) map[uuid.UUID]bool {
	out := map[uuid.UUID]bool{}
	for id, beforeRow := range before {
		afterRow, ok := after[id]
		if visible(beforeRow, before) != (ok && visible(afterRow, after)) {
			out[beforeRow.entryID] = true
		}
	}
	for id, afterRow := range after {
		if _, ok := before[id]; !ok && visible(afterRow, after) {
			out[afterRow.entryID] = true
		}
	}
	return out
}

func scanStateRows(rows pgx.Rows, err error) (map[uuid.UUID]rowState, error) {
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (rowState, error) {
		var r rowState
		err := row.Scan(&r.id, &r.entryID, &r.parentID, &r.state, &r.version, &r.email)
		return r, err
	})
	if err != nil {
		return nil, err
	}
	byID := map[uuid.UUID]rowState{}
	for _, row := range out {
		byID[row.id] = row
	}
	return byID, nil
}

// Moderate changes one comment's state when version is current. It is
// ErrStale when the row changed since version was read.
func (s *Store) Moderate(ctx context.Context, id uuid.UUID, state string, version int) (Comment, error) {
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) (Comment, error) {
		if _, err := s.moderateTx(ctx, tx, []VersionedItem{{ID: id, Version: version}}, state); err != nil {
			return Comment{}, err
		}
		return get(ctx, tx, id)
	})
}

// BulkModerate changes every item to state, or none when an id is missing,
// repeated or stale. Visibility changes queue their comments:<entry id> tags
// in the same transaction.
func (s *Store) BulkModerate(ctx context.Context, items []VersionedItem, state string) ([]uuid.UUID, error) {
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) ([]uuid.UUID, error) {
		return s.moderateTx(ctx, tx, items, state)
	})
}

// LockModerationTx makes moderation, deletion by email, purges and permanent
// entry deletion take turns. Row locks alone can deadlock: a deletion learns of
// a late reply only when it already holds the first comment. Visitors' comments
// don't wait for this lock. Entry deletion takes it before the entry row, so a
// slow save can keep moderators waiting as long as the database lock timeout;
// that bounded wait is deliberate, because taking the entry first would make
// deletion an exception to the lock order that prevents comment deadlocks.
func LockModerationTx(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('comment_moderation'))`)
	return err
}

func (s *Store) moderateTx(ctx context.Context, tx pgx.Tx, items []VersionedItem, state string) ([]uuid.UUID, error) {
	if err := checkState(state); err != nil {
		return nil, err
	}
	if len(items) < 1 || len(items) > 100 {
		return nil, ValidationError{Msg: "items must hold 1 to 100 comments", Field: "items"}
	}
	ids := make([]uuid.UUID, len(items))
	versions := map[uuid.UUID]int{}
	for i, item := range items {
		if item.Version < 1 {
			return nil, ValidationError{Msg: "version must be at least 1", Field: "items"}
		}
		if _, dup := versions[item.ID]; dup {
			return nil, ValidationError{Msg: "items must not repeat a comment", Field: "items"}
		}
		versions[item.ID] = item.Version
		ids[i] = item.ID
	}
	if err := LockModerationTx(ctx, tx); err != nil {
		return nil, err
	}
	rows, err := scanStateRows(tx.Query(ctx, `SELECT c.id, c.entry_id, c.parent_id, c.state, c.version, c.email FROM comments c
		WHERE c.id = ANY($1)
		   OR c.parent_id = ANY($1)
		   OR c.id IN (SELECT parent_id FROM comments WHERE id = ANY($1) AND parent_id IS NOT NULL)
		ORDER BY c.id FOR UPDATE`, ids))
	if err != nil {
		return nil, err
	}
	for id, version := range versions {
		row, ok := rows[id]
		if !ok {
			return nil, ErrNotFound
		}
		if row.version != version {
			return nil, ErrStale
		}
	}
	before := copyRows(rows)
	if _, err := tx.Exec(ctx, `UPDATE comments SET state = $2, version = version + 1,
		updated_at = now(), state_changed_at = CASE WHEN state <> $2 THEN now() ELSE state_changed_at END WHERE id = ANY($1)`, ids, state); err != nil {
		return nil, err
	}
	for id := range versions {
		row := rows[id]
		row.state = state
		rows[id] = row
	}
	changed := visibilityChanges(before, rows)
	summary := "Moderated a comment"
	if len(ids) != 1 {
		summary = fmt.Sprintf("Moderated %d comments", len(ids))
	}
	if err := s.notifyVisibilityTx(ctx, tx, changed, summary); err != nil {
		return nil, err
	}
	return ids, nil
}

func (s *Store) notifyVisibilityTx(ctx context.Context, tx pgx.Tx, entries map[uuid.UUID]bool, summary string) error {
	tags := make([]string, 0, len(entries))
	for id := range entries {
		tags = append(tags, "comments:"+id.String())
	}
	if len(tags) == 0 {
		return nil
	}
	return s.notify.PublicContentChangedTx(ctx, tx, tags, deploy.ChangeFor(ctx, summary))
}

// DeleteByEmail permanently deletes every comment with email, normalized as
// stored addresses are. Replies of a deleted first comment become first
// comments; those that were hidden with it wait for a moderator again. It
// returns only how many rows were deleted.
func (s *Store) DeleteByEmail(ctx context.Context, email string) (int64, error) {
	email = NormalizeEmail(email)
	if err := checkEmail(email); err != nil {
		return 0, err
	}
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) (int64, error) {
		if err := LockModerationTx(ctx, tx); err != nil {
			return 0, err
		}
		// Deleting a first comment changes what its replies thread under, so lock
		// every comment of every entry the address appears on before changing any.
		rows, err := scanStateRows(tx.Query(ctx, `SELECT c.id, c.entry_id, c.parent_id, c.state, c.version, c.email FROM comments c
			WHERE c.entry_id IN (SELECT entry_id FROM comments WHERE lower(email) = $1)
			ORDER BY c.id FOR UPDATE`, email))
		if err != nil {
			return 0, err
		}
		roots := []uuid.UUID{}
		for id, row := range rows {
			if row.email != nil && *row.email == email {
				roots = append(roots, id)
			}
		}
		// A reply can arrive while the query above waits for its first comment.
		// None can once that one is locked.
		late, err := scanStateRows(tx.Query(ctx, `SELECT id, entry_id, parent_id, state, version, email FROM comments
			WHERE parent_id = ANY($1) ORDER BY id FOR UPDATE`, roots))
		if err != nil {
			return 0, err
		}
		maps.Copy(rows, late)
		doomed := []uuid.UUID{}
		doomedSet := map[uuid.UUID]bool{}
		for id, row := range rows {
			if row.email != nil && *row.email == email {
				doomed = append(doomed, id)
				doomedSet[id] = true
			}
		}
		if len(doomed) == 0 {
			return 0, nil
		}
		before := copyRows(rows)
		after := map[uuid.UUID]rowState{}
		hidden := []uuid.UUID{}
		for id, row := range rows {
			if doomedSet[id] {
				continue
			}
			if row.parentID != nil && doomedSet[*row.parentID] {
				if row.state == StateApproved && rows[*row.parentID].state != StateApproved {
					row.state = StatePending
					hidden = append(hidden, id)
				}
				row.parentID = nil
			}
			after[id] = row
		}
		if _, err := tx.Exec(ctx, `UPDATE comments SET state = 'pending', state_changed_at = now() WHERE id = ANY($1)`, hidden); err != nil {
			return 0, err
		}
		// The new version makes a moderator who read the reply in its old thread
		// read it again.
		if _, err := tx.Exec(ctx, `UPDATE comments SET parent_id = NULL, version = version + 1, updated_at = now()
			WHERE parent_id = ANY($1)`, doomed); err != nil {
			return 0, err
		}
		deleted, err := tx.Exec(ctx, `DELETE FROM comments WHERE id = ANY($1)`, doomed)
		if err != nil {
			return 0, err
		}
		count := deleted.RowsAffected()
		summary := "Deleted a comment by email"
		if count != 1 {
			summary = fmt.Sprintf("Deleted %d comments by email", count)
		}
		if err := s.notifyVisibilityTx(ctx, tx, visibilityChanges(before, after), summary); err != nil {
			return 0, err
		}
		return count, nil
	})
}
