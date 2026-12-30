// Package releases groups pinned entries so they can be published together.
package releases

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/db"
)

var ErrNotFound = db.NotFound("not found")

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

var statuses = []string{"open", "scheduled", "publishing", "published", "failed"}

// Release is one group of pinned entries. EntryCount and ReadyCount are set
// on list and detail reads; Entries and CanPublish only on a detail read.
type Release struct {
	ID            uuid.UUID       `json:"id"`
	Name          string          `json:"name"`
	OwnerID       *uuid.UUID      `json:"owner_id,omitempty"`
	Owner         *content.Author `json:"owner,omitempty"`
	Status        string          `json:"status"`
	PublishAt     *time.Time      `json:"publish_at,omitempty"`
	ScheduledBy   *uuid.UUID      `json:"scheduled_by,omitempty"`
	FailureReason string          `json:"failure_reason,omitempty"`
	EntryCount    int64           `json:"entry_count"`
	ReadyCount    int64           `json:"ready_count"`
	CreatedAt     time.Time       `json:"created_at"`
	UpdatedAt     time.Time       `json:"updated_at"`
	Entries       []Entry         `json:"entries,omitempty"`
	// CanPublish says whether the caller may publish, schedule and unschedule
	// the release: it has entries and the caller may publish every one.
	CanPublish *bool `json:"can_publish,omitempty"`
}

// Entry is one pinned entry as a release detail lists it. Stage is the
// entry's current status; Kind is whether the pin was a new entry or an update
// to a live entry.
type Entry struct {
	EntryID         uuid.UUID `json:"entry_id"`
	Title           string    `json:"title"`
	Slug            string    `json:"slug"`
	Lang            string    `json:"lang"`
	Stage           string    `json:"stage"`
	Kind            string    `json:"kind"`
	Ready           bool      `json:"ready"`
	ChangedSincePin bool      `json:"changed_since_pin"`
	// ClosesComments is true when a release that can still publish holds a pin
	// that closes comments on the live entry, even when nothing changed since the pin.
	ClosesComments bool       `json:"closes_comments"`
	PinnedVersion  int        `json:"pinned_version"`
	AddedBy        *uuid.UUID `json:"added_by,omitempty"`
	AddedAt        time.Time  `json:"added_at"`
	// FailureReason says why this entry kept a scheduled run, or a publish
	// with skip_failed, from publishing it.
	FailureReason string `json:"failure_reason,omitempty"`
}

type Store struct {
	pool    *pgxpool.Pool
	content *content.Store
}

func NewStore(pool *pgxpool.Pool, contentStore *content.Store) *Store {
	return &Store{pool: pool, content: contentStore}
}

func validName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > 200 {
		return "", ValidationError{Msg: "name is required (at most 200 characters)", Field: "name"}
	}
	return name, nil
}

const releaseCols = `r.id, r.name, r.owner_id, r.status, r.publish_at, r.scheduled_by, r.failure_reason, r.created_at, r.updated_at,
	coalesce(nullif(u.display_name, ''), u.name, '')`

func scanRelease(row pgx.Row) (Release, error) {
	var r Release
	var ownerName string
	err := row.Scan(&r.ID, &r.Name, &r.OwnerID, &r.Status, &r.PublishAt, &r.ScheduledBy, &r.FailureReason, &r.CreatedAt, &r.UpdatedAt, &ownerName)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, ErrNotFound
	}
	if err != nil {
		return r, err
	}
	if r.OwnerID != nil {
		r.Owner = &content.Author{ID: *r.OwnerID, Name: ownerName}
	}
	return r, nil
}

// approvalCurrentSQL is content's approval rule for the entries row aliased e.
const approvalCurrentSQL = `(NOT coalesce((SELECT require_approval FROM site_settings), false)
	OR EXISTS (SELECT 1 FROM entry_reviews er
		WHERE er.entry_id = e.id AND er.state = 'approved' AND er.approved_version = e.version
			AND er.approved_terms_version IS NOT DISTINCT FROM e.terms_version))`

const readyEntrySQL = `e.status <> 'trash'
	AND (re.kind = 'new' OR d.entry_id IS NOT NULL)
	AND ` + approvalCurrentSQL

// Create opens a release owned by u.
func (s *Store) Create(ctx context.Context, name string, u *auth.User) (Release, error) {
	name, err := validName(name)
	if err != nil {
		return Release{}, err
	}
	if u == nil {
		return Release{}, content.ErrForbidden
	}
	id, err := db.NewID()
	if err != nil {
		return Release{}, err
	}
	if _, err := s.pool.Exec(ctx, `INSERT INTO releases (id, name, owner_id) VALUES ($1, $2, $3)`, id, name, u.ID); err != nil {
		return Release{}, err
	}
	return s.Get(ctx, id, u)
}

// List returns releases newest first, with entry and readiness counts limited
// to entries u may see, plus the number of releases in each status. A non-empty
// only keeps the releases in those statuses and leaves the counts alone; an
// unknown status is a ValidationError. A nil u is an internal caller and sees
// every entry.
func (s *Store) List(ctx context.Context, only []string, limit, offset int, u *auth.User) ([]Release, map[string]int64, error) {
	for _, status := range only {
		if !slices.Contains(statuses, status) {
			return nil, nil, ValidationError{Msg: "status must be " + strings.Join(statuses, ", ") + ", or several of them separated by commas", Field: "status"}
		}
	}
	if limit <= 0 {
		limit = 50
	}
	limit = min(limit, 100)
	offset = max(offset, 0)
	visibleAuthor := visibleAuthorID(u)
	rows, err := s.pool.Query(ctx, `SELECT `+releaseCols+`,
		(SELECT count(*) FROM release_entries re JOIN entries e ON e.id = re.entry_id
			WHERE re.release_id = r.id AND ($3::uuid IS NULL OR e.author_id = $3)),
		(SELECT count(*) FROM release_entries re
			JOIN entries e ON e.id = re.entry_id
			LEFT JOIN entry_drafts d ON d.entry_id = e.id
			WHERE re.release_id = r.id AND ($3::uuid IS NULL OR e.author_id = $3) AND `+readyEntrySQL+`)
		FROM releases r LEFT JOIN users u ON u.id = r.owner_id
		WHERE coalesce(cardinality($4::text[]), 0) = 0 OR r.status = ANY($4)
		ORDER BY r.created_at DESC, r.id LIMIT $1 OFFSET $2`, limit, offset, visibleAuthor, only)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	list := []Release{}
	for rows.Next() {
		r, err := scanListedRelease(rows)
		if err != nil {
			return nil, nil, err
		}
		list = append(list, r)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	counts := make(map[string]int64, len(statuses))
	for _, status := range statuses {
		counts[status] = 0
	}
	countRows, err := s.pool.Query(ctx, `SELECT status, count(*) FROM releases GROUP BY status`)
	if err != nil {
		return nil, nil, err
	}
	defer countRows.Close()
	for countRows.Next() {
		var status string
		var count int64
		if err := countRows.Scan(&status, &count); err != nil {
			return nil, nil, err
		}
		counts[status] = count
	}
	return list, counts, countRows.Err()
}

// Get returns one release with the pinned entries u may see. A nil u is an
// internal caller and sees every entry.
func (s *Store) Get(ctx context.Context, id uuid.UUID, u *auth.User) (Release, error) {
	r, err := scanRelease(s.pool.QueryRow(ctx, `SELECT `+releaseCols+`
		FROM releases r LEFT JOIN users u ON u.id = r.owner_id WHERE r.id = $1`, id))
	if err != nil {
		return Release{}, err
	}
	canStillPublish := r.Status == "open" || r.Status == "scheduled" || r.Status == "failed"
	entries, err := s.entries(ctx, id, visibleAuthorID(u), canStillPublish)
	if err != nil {
		return Release{}, err
	}
	authors, err := entryAuthors(ctx, s.pool, id)
	if err != nil {
		return Release{}, err
	}
	canPublish := len(authors) > 0 && mayPublishAll(u, authors)
	r.CanPublish = &canPublish
	r.Entries = entries
	r.EntryCount = int64(len(entries))
	for _, entry := range entries {
		if entry.Ready {
			r.ReadyCount++
		}
	}
	return r, nil
}

func (s *Store) entries(ctx context.Context, releaseID uuid.UUID, visibleAuthor *uuid.UUID, canStillPublish bool) ([]Entry, error) {
	rows, err := s.pool.Query(ctx, `SELECT re.entry_id, coalesce(d.title, e.title), coalesce(d.slug, e.slug), coalesce(d.lang, e.lang),
		e.status, re.kind, re.pinned_version, (e.version <> re.pinned_version OR e.terms_version <> re.pinned_terms_version),
		($3::bool AND re.kind = 'update' AND e.status = 'published' AND re.comments_closed AND NOT e.comments_closed),
		`+readyEntrySQL+`, re.added_by, re.added_at, re.failure_reason
		FROM release_entries re
		JOIN entries e ON e.id = re.entry_id
		LEFT JOIN entry_drafts d ON d.entry_id = e.id
		WHERE re.release_id = $1 AND ($2::uuid IS NULL OR e.author_id = $2)
		ORDER BY re.added_at, re.entry_id`, releaseID, visibleAuthor, canStillPublish)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	entries := []Entry{}
	for rows.Next() {
		var entry Entry
		if err := rows.Scan(&entry.EntryID, &entry.Title, &entry.Slug, &entry.Lang, &entry.Stage, &entry.Kind,
			&entry.PinnedVersion, &entry.ChangedSincePin, &entry.ClosesComments, &entry.Ready, &entry.AddedBy, &entry.AddedAt, &entry.FailureReason); err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}
	return entries, rows.Err()
}

func visibleAuthorID(u *auth.User) *uuid.UUID {
	if u == nil || u.Has(auth.CapEntriesEditAny) {
		return nil
	}
	id := u.ID
	return &id
}

func canManageRelease(u *auth.User, ownerID *uuid.UUID) bool {
	return u != nil && (u.Has(auth.CapEntriesEditAny) || ownerID != nil && *ownerID == u.ID)
}

// Update renames a release. Its owner, or a user who may edit any entry, may
// rename it in any status.
func (s *Store) Update(ctx context.Context, id uuid.UUID, name string, u *auth.User) (Release, error) {
	name, err := validName(name)
	if err != nil {
		return Release{}, err
	}
	r, err := s.Get(ctx, id, u)
	if err != nil {
		return Release{}, err
	}
	if !canManageRelease(u, r.OwnerID) {
		return Release{}, content.ErrForbidden
	}
	if _, err := s.pool.Exec(ctx, `UPDATE releases SET name = $2, updated_at = now() WHERE id = $1`, id, name); err != nil {
		return Release{}, err
	}
	return s.Get(ctx, id, u)
}

// Delete removes an open release. Its entries themselves are unchanged.
func (s *Store) Delete(ctx context.Context, id uuid.UUID, u *auth.User) (Release, error) {
	deleted := Release{ID: id}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var status string
		var ownerID *uuid.UUID
		err := tx.QueryRow(ctx, `SELECT status, owner_id, name FROM releases WHERE id = $1 FOR UPDATE`, id).Scan(&status, &ownerID, &deleted.Name)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if !canManageRelease(u, ownerID) {
			return content.ErrForbidden
		}
		if status != "open" {
			return db.Conflict("only an open release can be deleted")
		}
		_, err = tx.Exec(ctx, `DELETE FROM releases WHERE id = $1`, id)
		return err
	})
	return deleted, err
}

// mayChangeMember reports whether u may add, re-pin or remove an entry by
// authorID in a release with this status. A scheduled release publishes with
// the rights of whoever scheduled it, so changing what it holds needs the
// right to publish the entry, as scheduling it did.
func mayChangeMember(u *auth.User, status string, authorID *uuid.UUID) bool {
	return status != "scheduled" || auth.CanPublishEntry(u, authorID)
}

// AddEntry pins entryID's current editable content in the release: the working
// draft of a live entry, or the entry itself before it is live. It reports
// whether this call added the entry. An entry already in the release keeps its
// pin; Use re-pins it. u must be able to edit the entry, and to publish it when
// the release is scheduled.
func (s *Store) AddEntry(ctx context.Context, releaseID, entryID uuid.UUID, u *auth.User) (Release, bool, error) {
	var created bool
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := auth.LockSchedulingTx(ctx, tx, u); err != nil {
			return err
		}
		var status string
		err := tx.QueryRow(ctx, `SELECT status FROM releases WHERE id = $1 FOR NO KEY UPDATE`, releaseID).Scan(&status)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if status != "open" && status != "scheduled" {
			return db.Conflict("entries can be added only to an open or scheduled release")
		}
		entry, err := s.content.GetForEditTx(ctx, tx, entryID)
		if err != nil {
			return err
		}
		if u == nil || !auth.CanEditEntry(u, entry.AuthorID, entry.Status) || !mayChangeMember(u, status, entry.AuthorID) {
			return content.ErrForbidden
		}
		var termsVersion int
		if err := tx.QueryRow(ctx, `SELECT terms_version FROM entries WHERE id = $1`, entryID).Scan(&termsVersion); err != nil {
			return err
		}
		kind := "new"
		if entry.Status == "published" {
			kind = "update"
		}
		// The insert itself decides created, so two concurrent adds cannot
		// both report it.
		err = tx.QueryRow(ctx, `INSERT INTO release_entries
			(release_id, entry_id, kind, pinned_version, pinned_terms_version, type, lang, title, slug, body, seo, cover_media_id, excerpt, comments_closed, added_by, release_status, fields)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17)
			ON CONFLICT (release_id, entry_id) DO NOTHING
			RETURNING true`,
			releaseID, entryID, kind, entry.Version, termsVersion, entry.Type, entry.Lang, entry.Title, entry.Slug, entry.Body, entry.SEO, entry.CoverMediaID, entry.Excerpt, entry.CommentsClosed, u.ID, status, entry.StoredFields()).Scan(&created)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if db.IsUniqueViolation(err) {
			return db.Conflict("the entry is already in an open or scheduled release")
		}
		if err != nil {
			return err
		}
		if status == "scheduled" {
			if err := content.ReserveAddressesTx(ctx, tx, entryID); err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, `UPDATE releases SET updated_at = now() WHERE id = $1`, releaseID)
		return err
	})
	if err != nil {
		return Release{}, false, err
	}
	r, err := s.Get(ctx, releaseID, u)
	return r, created, err
}

// ForEntry returns the open and scheduled releases that hold entryID, with
// entry and readiness counts limited to entries u may see. An entry is in at
// most one of them; the caller checks read access to the entry.
func (s *Store) ForEntry(ctx context.Context, entryID uuid.UUID, u *auth.User) ([]Release, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+releaseCols+`,
		(SELECT count(*) FROM release_entries re JOIN entries e ON e.id = re.entry_id
			WHERE re.release_id = r.id AND ($2::uuid IS NULL OR e.author_id = $2)),
		(SELECT count(*) FROM release_entries re
			JOIN entries e ON e.id = re.entry_id
			LEFT JOIN entry_drafts d ON d.entry_id = e.id
			WHERE re.release_id = r.id AND ($2::uuid IS NULL OR e.author_id = $2) AND `+readyEntrySQL+`)
		FROM release_entries m
		JOIN releases r ON r.id = m.release_id
		LEFT JOIN users u ON u.id = r.owner_id
		WHERE m.entry_id = $1 AND r.status IN ('open', 'scheduled')
		ORDER BY r.created_at DESC, r.id`, entryID, visibleAuthorID(u))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []Release{}
	for rows.Next() {
		r, err := scanListedRelease(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, r)
	}
	return list, rows.Err()
}

func scanListedRelease(row pgx.Row) (Release, error) {
	var r Release
	var ownerName string
	if err := row.Scan(&r.ID, &r.Name, &r.OwnerID, &r.Status, &r.PublishAt, &r.ScheduledBy, &r.FailureReason, &r.CreatedAt, &r.UpdatedAt, &ownerName, &r.EntryCount, &r.ReadyCount); err != nil {
		return r, err
	}
	if r.OwnerID != nil {
		r.Owner = &content.Author{ID: *r.OwnerID, Name: ownerName}
	}
	return r, nil
}

// RemoveEntry removes one entry from an open or scheduled release without
// changing the entry itself. Removing it from a scheduled release needs the
// right to publish it.
func (s *Store) RemoveEntry(ctx context.Context, releaseID, entryID uuid.UUID, u *auth.User) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var status string
		var ownerID *uuid.UUID
		err := tx.QueryRow(ctx, `SELECT status, owner_id FROM releases WHERE id = $1 FOR NO KEY UPDATE`, releaseID).Scan(&status, &ownerID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if status != "open" && status != "scheduled" {
			return db.Conflict("entries can be removed only from an open or scheduled release")
		}
		var authorID *uuid.UUID
		var entryStatus string
		err = tx.QueryRow(ctx, `SELECT author_id, status FROM entries WHERE id = $1 FOR UPDATE`, entryID).Scan(&authorID, &entryStatus)
		if errors.Is(err, pgx.ErrNoRows) {
			return content.ErrNotFound
		}
		if err != nil {
			return err
		}
		if !canManageRelease(u, ownerID) && !auth.CanEditEntry(u, authorID, entryStatus) {
			return content.ErrForbidden
		}
		if !mayChangeMember(u, status, authorID) {
			return content.ErrForbidden
		}
		tag, err := tx.Exec(ctx, `DELETE FROM release_entries WHERE release_id = $1 AND entry_id = $2`, releaseID, entryID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		_, err = tx.Exec(ctx, `UPDATE releases SET updated_at = now() WHERE id = $1`, releaseID)
		return err
	})
}

// Publish makes every pinned entry live in one transaction and marks the
// release published. Any permission, readiness or pin failure rolls the whole
// publish back. A failed scheduled release may be published again. seen is the
// UpdatedAt u last read, when given: a release that changed since is refused.
func (s *Store) Publish(ctx context.Context, id uuid.UUID, seen *time.Time, u *auth.User) (Release, error) {
	r, _, err := s.publish(ctx, id, seen, u, false)
	return r, err
}

// PublishAvailable publishes the entries that can go and leaves the others in
// the release with the reason each was skipped, which it also returns. u still
// needs permission to publish every entry. With nothing left to publish it
// fails as Publish does. seen is as in Publish.
func (s *Store) PublishAvailable(ctx context.Context, id uuid.UUID, seen *time.Time, u *auth.User) (Release, []Skipped, error) {
	return s.publish(ctx, id, seen, u, true)
}

func (s *Store) publish(ctx context.Context, id uuid.UUID, seen *time.Time, u *auth.User, skipFailed bool) (Release, []Skipped, error) {
	if u == nil {
		return Release{}, nil, content.ErrForbidden
	}
	var skipped []Skipped
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var status, name string
		var updatedAt time.Time
		// FOR UPDATE would also hold back a save that updates its own pin twice, whose
		// foreign key check reads this row while the publish waits for the saved entry.
		err := tx.QueryRow(ctx, `SELECT status, name, updated_at FROM releases WHERE id = $1 FOR NO KEY UPDATE`, id).Scan(&status, &name, &updatedAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if status != "open" && status != "scheduled" && status != "failed" {
			return db.Conflict("only an open, scheduled or failed release can be published")
		}
		if skipFailed && status != "failed" {
			return db.Conflict("blocked entries can be skipped only when publishing a failed release")
		}
		if seen != nil && !seen.Equal(updatedAt) {
			return db.Conflict("the release changed since you opened it; check its entries and publish it again")
		}
		pins, err := pinnedEntriesTx(ctx, tx, id)
		if err != nil {
			return err
		}
		if len(pins) == 0 {
			return db.Conflict("the release has no entries")
		}
		skipped, err = s.publishPinsTx(ctx, tx, pins, u, name, skipFailed)
		if err != nil {
			return err
		}
		return markPublishedTx(ctx, tx, id, skipped)
	})
	if err != nil {
		return Release{}, nil, err
	}
	r, err := s.Get(ctx, id, u)
	return r, skipped, err
}

// publishPinsTx publishes pins in tx. With skipFailed it drops each entry a
// publish names as blocked and tries the rest, until a publish succeeds or no
// entry is left. A refused attempt leaves nothing to undo.
func (s *Store) publishPinsTx(ctx context.Context, tx pgx.Tx, pins []content.PinnedEntry, u *auth.User, name string, skipFailed bool) ([]Skipped, error) {
	skipped := []Skipped{}
	for {
		err := s.content.PublishPinnedTx(ctx, tx, pins, u, name)
		var conflict content.PublishConflictError
		if err == nil || !skipFailed || !errors.As(err, &conflict) {
			return skipped, err
		}
		blocked := make(map[uuid.UUID]bool, len(conflict.Blockers))
		for _, b := range conflict.Blockers {
			if !blocked[b.EntryID] {
				skipped = append(skipped, Skipped{EntryID: b.EntryID, Title: b.Title, Reason: entryReason(b.Reason)})
			}
			blocked[b.EntryID] = true
		}
		pins = slices.DeleteFunc(pins, func(p content.PinnedEntry) bool { return blocked[p.EntryID] })
		if len(pins) == 0 {
			return nil, err
		}
	}
}

// markPublishedTx marks the release published. Each skipped entry stays in it
// with its reason, and is free to join another release.
func markPublishedTx(ctx context.Context, tx pgx.Tx, id uuid.UUID, skipped []Skipped) error {
	if _, err := tx.Exec(ctx, `UPDATE releases SET status = 'published', failure_reason = '', updated_at = now() WHERE id = $1`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE release_entries SET release_status = 'published', failure_reason = '' WHERE release_id = $1`, id); err != nil {
		return err
	}
	for _, sk := range skipped {
		if _, err := tx.Exec(ctx, `UPDATE release_entries SET release_status = 'failed', failure_reason = $3
			WHERE release_id = $1 AND entry_id = $2`, id, sk.EntryID, sk.Reason); err != nil {
			return err
		}
	}
	return nil
}

func pinnedEntriesTx(ctx context.Context, tx pgx.Tx, releaseID uuid.UUID) ([]content.PinnedEntry, error) {
	rows, err := tx.Query(ctx, `SELECT re.entry_id, re.pinned_version, re.pinned_terms_version, re.type, re.lang,
		re.title, re.slug, re.body, re.seo, re.cover_media_id, re.excerpt, re.comments_closed, re.fields
		FROM release_entries re
		WHERE re.release_id = $1
		ORDER BY re.entry_id`, releaseID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	pins := []content.PinnedEntry{}
	for rows.Next() {
		var pin content.PinnedEntry
		var body, seo json.RawMessage
		if err := rows.Scan(&pin.EntryID, &pin.PinnedVersion, &pin.PinnedTermsVersion, &pin.Type, &pin.Lang, &pin.Title, &pin.Slug, &body, &seo, &pin.CoverMediaID, &pin.Excerpt, &pin.CommentsClosed, &pin.Fields); err != nil {
			return nil, err
		}
		pin.Body, pin.SEO = body, seo
		pins = append(pins, pin)
	}
	return pins, rows.Err()
}
