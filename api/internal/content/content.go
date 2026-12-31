// Package content stores entries of the declared content types and their
// translations.
package content

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/comments"
	"gocms/api/internal/db"
	"gocms/api/internal/deploy"
	"gocms/api/internal/model"
	"gocms/api/internal/redirects"
	"gocms/api/internal/slug"
)

var (
	ErrNotFound  = db.NotFound("not found")
	ErrConflict  = db.Conflict("an entry with this type, language and slug already exists")
	ErrForbidden = errors.New("forbidden")
)

// ValidationError is safe to show to API callers. Field names the input field
// the message belongs to, or is empty when no single field is known. For an
// invalid body block, Path locates the value (body[2].images[0].src) and
// BlockType is the block's _type, empty when the block has none.
type ValidationError struct {
	Msg       string
	Field     string
	Path      string
	BlockType string
	// because is the entry of the same release whose pin is the reason, the nil
	// id when the refusal does not depend on another pin.
	because uuid.UUID
}

func (e ValidationError) Error() string { return e.Msg }

// ValidationField names the input field the message belongs to, or "" when no
// single field is known. It marks the error as safe to show to API callers.
func (e ValidationError) ValidationField() string { return e.Field }

// ValidationPath is the JSON path of the invalid value, or "" when the error is
// not about one body block.
func (e ValidationError) ValidationPath() string { return e.Path }

// ValidationBlockType is the _type of the invalid body block, or "".
func (e ValidationError) ValidationBlockType() string { return e.BlockType }

// StaleVersionError refuses a save made against an older version of the entry.
type StaleVersionError struct {
	Current int
}

func (e StaleVersionError) Error() string {
	return fmt.Sprintf("the entry has changed since it was loaded (current version %d)", e.Current)
}

type Entry struct {
	ID                uuid.UUID       `json:"id"`
	Type              string          `json:"type"`
	Slug              string          `json:"slug"`
	Lang              string          `json:"lang"`
	TranslationGroup  uuid.UUID       `json:"translation_group"`
	AuthorID          *uuid.UUID      `json:"author_id,omitempty"`
	Status            string          `json:"status"`
	TranslationStatus string          `json:"translation_status"`
	SourceChanged     bool            `json:"source_changed"`
	Title             string          `json:"title"`
	Body              json.RawMessage `json:"body,omitempty"`
	SEO               json.RawMessage `json:"seo"`
	CoverMediaID      *uuid.UUID      `json:"cover_media_id,omitempty"`
	Excerpt           string          `json:"excerpt"`
	CommentsClosed    bool            `json:"comments_closed"`
	// Fields holds the custom fields the entry's type declares, by key. It is
	// set on admin reads and exports only.
	Fields json.RawMessage `json:"fields,omitempty"`
	// FocusKeyword is the search phrase the editors write the entry for. Like
	// Fields it is set on admin reads and exports only, and no public response
	// has it.
	FocusKeyword string     `json:"focus_keyword,omitempty"`
	PublishedAt  *time.Time `json:"published_at,omitempty"`
	PublishAt    *time.Time `json:"publish_at,omitempty"`
	// TrashedAt is when the entry went into the trash, and PurgeAt when the
	// trash purge deletes it for good; both are nil outside the trash.
	TrashedAt *time.Time `json:"trashed_at,omitempty"`
	PurgeAt   *time.Time `json:"purge_at,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
	// Version starts at 1 and goes up by one on every write to the entry.
	Version int `json:"version"`
	// ShareImageVersion is the Cover.Version of the uploaded file seo.og_image
	// names. Only the public reads set it; it is empty for any other address.
	ShareImageVersion string `json:"-"`
	// WasHomepage is set only on the entry Delete removed: the settings chose
	// it as homepage, which the delete itself clears there.
	WasHomepage bool `json:"-"`
	// DraftID is set only on what a save returns: the draft it saved. The next
	// draft after a publication has another one.
	DraftID *uuid.UUID `json:"-"`
	// HasDraft is set only on admin reads: a published entry has unpublished
	// edits waiting in its working draft. Live holds the published fields the
	// draft replaces. DraftPublishAt, DraftNeedsReview and
	// DraftNeedsReviewReason describe that draft's scheduled publication.
	HasDraft               bool       `json:"has_draft,omitempty"`
	Live                   *EntryLive `json:"live,omitempty"`
	DraftUpdatedAt         *time.Time `json:"draft_updated_at,omitempty"`
	DraftPublishAt         *time.Time `json:"draft_publish_at,omitempty"`
	DraftNeedsReview       bool       `json:"draft_needs_review,omitempty"`
	DraftNeedsReviewReason string     `json:"draft_needs_review_reason,omitempty"`
	// EditorID, ReviewerID, their names and DueAt are set only on admin list
	// reads, from the entry's assignment. The admin detail sets ReviewerID and
	// ReviewerName through WithReview.
	EditorID     *uuid.UUID `json:"editor_id,omitempty"`
	EditorName   *string    `json:"editor_name,omitempty"`
	ReviewerID   *uuid.UUID `json:"reviewer_id,omitempty"`
	ReviewerName *string    `json:"reviewer_name,omitempty"`
	DueAt        *time.Time `json:"due_at,omitempty"`
	// ReviewState and ReviewNote are set only on admin reads; ReviewState is
	// one of ReviewStates.
	ReviewState string `json:"review_state,omitempty"`
	ReviewNote  string `json:"review_note,omitempty"`
	// TermsVersion counts changes to the entry's terms. It is set only on admin
	// reads of one entry, for a reviewer to send as expected_terms_version.
	TermsVersion *int `json:"terms_version,omitempty"`
	// CanSave, ReviewSubmittedBy, CanDecideReview and CanWithdrawReview are set
	// only by WithReview, for the admin entry detail. ReviewSubmittedBy is set
	// while a review round is open.
	CanSave           *bool      `json:"can_save,omitempty"`
	ReviewSubmittedBy *uuid.UUID `json:"review_submitted_by,omitempty"`
	CanDecideReview   *bool      `json:"can_decide_review,omitempty"`
	CanWithdrawReview *bool      `json:"can_withdraw_review,omitempty"`
	// Tags is set only by ListPage, RevisionNote, UpdatedBy and
	// ScheduleFailureReason by ListPage and WithAudit.
	Tags []TermSummary `json:"tags,omitempty"`
	// Categories is set by ListPage with Tags.
	Categories   []TermSummary `json:"categories,omitempty"`
	RevisionNote string        `json:"revision_note,omitempty"`
	UpdatedBy    *UpdatedBy    `json:"updated_by,omitempty"`
	// ScheduleFailureReason says why a draft could not go live at its publish time,
	// for as long as that stands.
	ScheduleFailureReason string `json:"schedule_failure_reason,omitempty"`
	// The fields from CreatedBy to RevisionCount are set only by WithAudit,
	// for the admin entry detail; public routes never carry them.
	CreatedBy        *UpdatedBy `json:"created_by,omitempty"`
	PublishedBy      *UpdatedBy `json:"published_by,omitempty"`
	ScheduledBy      *UpdatedBy `json:"scheduled_by,omitempty"`
	DraftUpdatedBy   *UpdatedBy `json:"draft_updated_by,omitempty"`
	DraftScheduledBy *UpdatedBy `json:"draft_scheduled_by,omitempty"`
	RevisionCount    *int       `json:"revision_count,omitempty"`
	// Cover is set on admin and public reads, Author only on admin reads.
	Cover  *Cover  `json:"cover,omitempty"`
	Author *Author `json:"author,omitempty"`
	// ImportedHTMLCount is set only on admin reads: how many imported HTML
	// blocks in the body still wait for an editor to rewrite them.
	ImportedHTMLCount int `json:"imported_html_count,omitempty"`
	// ScheduledKind is set only on an admin list filtered by a publish window:
	// "new" for a scheduled entry, "change" for a live entry whose working
	// draft is scheduled.
	ScheduledKind string `json:"scheduled_kind,omitempty"`
	// BodyOmitted is true when a text-limited list leaves Body and Fields out.
	BodyOmitted bool `json:"body_omitted,omitempty"`
	// fields is what the row stores. It stays unexported so that no response
	// carries a field the model no longer declares; see StoredFields.
	// openFields is Fields without the admin-only ones; see ForReader.
	fields, openFields json.RawMessage
}

// EntryLive holds the published content fields a working draft replaces, so
// an admin read can compare the draft with what is live without another read.
type EntryLive struct {
	Title          string          `json:"title"`
	Slug           string          `json:"slug"`
	Body           json.RawMessage `json:"body"`
	SEO            json.RawMessage `json:"seo"`
	CoverMediaID   *uuid.UUID      `json:"cover_media_id,omitempty"`
	Excerpt        string          `json:"excerpt"`
	CommentsClosed bool            `json:"comments_closed"`
	Fields         json.RawMessage `json:"fields,omitempty"`
	Cover          *Cover          `json:"cover,omitempty"`

	typ                string
	fields, openFields json.RawMessage
}

// Cover is the media item an entry uses as its cover image.
type Cover struct {
	ID     uuid.UUID `json:"id"`
	URL    string    `json:"url"`
	MIME   string    `json:"mime"`
	Width  *int      `json:"width,omitempty"`
	Height *int      `json:"height,omitempty"`
	Alt    string    `json:"alt"`
	// Blurhash and DominantColor are nil for files without a placeholder.
	Blurhash      *string `json:"blurhash,omitempty"`
	DominantColor *string `json:"dominant_color,omitempty"`
	// FocalX and FocalY are nil when the editor left the focal point at the
	// centre.
	FocalX *float64 `json:"focal_x,omitempty"`
	FocalY *float64 `json:"focal_y,omitempty"`
	// Version is the first 8 hex characters of the file's sha256, which the site
	// puts in resized image URLs so a replaced file gets new addresses.
	Version string `json:"version,omitempty"`
}

// Author is the user an entry is assigned to. Name is the display name when
// the user set one.
type Author struct {
	ID        uuid.UUID `json:"id"`
	Name      string    `json:"name"`
	AvatarURL *string   `json:"avatar_url,omitempty"`
}

// Translation points at another language version of the same entry (for hreflang).
type Translation struct {
	Lang string `json:"lang"`
	Slug string `json:"slug"`
}

type Language struct {
	Code      string `json:"code"`
	URLPrefix string `json:"url_prefix"`
	IsDefault bool   `json:"is_default"`
	Direction string `json:"direction"`
}

// Input is what the admin API accepts for create and update.
type Input struct {
	Type              string          `json:"type"`
	Slug              string          `json:"slug"`
	Lang              string          `json:"lang"`
	TranslationGroup  *uuid.UUID      `json:"translation_group,omitempty"`
	Title             string          `json:"title"`
	Body              json.RawMessage `json:"body"`
	SEO               json.RawMessage `json:"seo"`
	PublishAt         *time.Time      `json:"publish_at,omitempty"`
	TranslationStatus string          `json:"translation_status,omitempty"`
	// CoverMediaID, Excerpt and AuthorID keep the stored value when omitted.
	// A null cover_media_id removes the cover. Only a caller who may edit any
	// entry can assign it to another author.
	CoverMediaID OptionalID `json:"cover_media_id,omitzero"`
	Excerpt      *string    `json:"excerpt,omitempty"`
	// CommentsClosed keeps the stored value when omitted. true closes comments;
	// false only reopens an entry that was closed, never a type comments are off for.
	CommentsClosed *bool      `json:"comments_closed,omitempty"`
	AuthorID       *uuid.UUID `json:"author_id,omitempty"`
	// RevisionNote says what this save changed. A save without one clears the
	// note the previous save left; an autosave keeps it.
	RevisionNote *string `json:"revision_note,omitempty"`
	// Fields holds custom fields by key. A field left out keeps its stored
	// value, or takes its default when it has none, and null clears it.
	Fields json.RawMessage `json:"fields,omitempty"`
	// FocusKeyword keeps the stored value when omitted, and "" clears it.
	FocusKeyword *string `json:"focus_keyword,omitempty"`
	// fields is what resolveFieldsTx made of Fields, as the row stores it, and
	// restore is set by RestoreRevision; see fieldsBase.
	fields  json.RawMessage
	restore bool
}

// OptionalID is a JSON uuid field that tells an omitted value from null: Set
// is true when the field was present, and ID is nil when it was null.
type OptionalID struct {
	Set bool
	ID  *uuid.UUID
}

func (o *OptionalID) UnmarshalJSON(b []byte) error {
	o.Set = true
	o.ID = nil
	if string(b) == "null" {
		return nil
	}
	return json.Unmarshal(b, &o.ID)
}

func (o OptionalID) MarshalJSON() ([]byte, error) {
	return json.Marshal(o.ID)
}

// Entry events announced to outgoing webhooks.
const (
	EventPublished   = "entry.published"
	EventUpdated     = "entry.updated"
	EventUnpublished = "entry.unpublished"
	EventDeleted     = "entry.deleted"
)

// EntryEventNotifier is told, inside the same transaction, about a change to
// a public entry.
type EntryEventNotifier interface {
	EntryEventTx(ctx context.Context, tx pgx.Tx, event string, e Entry) error
}

type Store struct {
	pool   *pgxpool.Pool
	notify deploy.PublicChangeNotifier
	events EntryEventNotifier
	model  *model.Model
	// abandonedModelReads counts the PublishModelChange calls in a row that
	// found the published model of another server unconfirmed.
	abandonedModelReads atomic.Int32
}

func NewStore(pool *pgxpool.Pool, notify deploy.PublicChangeNotifier) *Store {
	return &Store{pool: pool, notify: deploy.RequireNotifier(notify), model: DeclaredModel()}
}

// WithEntryEvents makes the store report public entry changes to n.
func (s *Store) WithEntryEvents(n EntryEventNotifier) *Store {
	s.events = n
	return s
}

// EntryEventFor names the event a write announces, or "" when the entry was
// not public before or after it, or nothing public changed.
func EntryEventFor(before, after Entry, deleted bool) string {
	wasPublic, isPublic := before.Status == "published", after.Status == "published"
	switch {
	case deleted && wasPublic:
		return EventDeleted
	case deleted:
		return ""
	case !wasPublic && isPublic:
		return EventPublished
	case wasPublic && !isPublic:
		return EventUnpublished
	case wasPublic && (navigationChanged(before, after, false) || listContentChanged(before, after)):
		return EventUpdated
	}
	return ""
}

// EntryCols lists the entries columns ScanEntry reads, in order. They are
// unqualified, so a query using them must have entries as its only source of
// these column names.
const EntryCols = entryColsBeforeBody + `, body, ` + entryColsAfterBody + `, fields`

const entryColsBeforeBody = `id, type, slug, lang, translation_group, author_id, status, translation_status, source_changed, title`
const entryColsAfterBody = `seo, published_at, publish_at, created_at, updated_at, version, cover_media_id, excerpt, comments_closed, trashed_at`

// ScanEntry reads one row selected with EntryCols. A missing row is ErrNotFound.
func ScanEntry(row pgx.Row) (Entry, error) {
	return scanEntry(row)
}

// scanEntry reads EntryCols and then the columns selected after them into more.
func scanEntry(row pgx.Row, more ...any) (Entry, error) {
	var e Entry
	err := row.Scan(append([]any{&e.ID, &e.Type, &e.Slug, &e.Lang, &e.TranslationGroup, &e.AuthorID, &e.Status, &e.TranslationStatus,
		&e.SourceChanged, &e.Title, &e.Body, &e.SEO, &e.PublishedAt, &e.PublishAt, &e.CreatedAt, &e.UpdatedAt, &e.Version, &e.CoverMediaID, &e.Excerpt, &e.CommentsClosed, &e.TrashedAt, &e.fields}, more...)...)
	if errors.Is(err, pgx.ErrNoRows) {
		return e, ErrNotFound
	}
	e.PurgeAt = purgeAt(e.TrashedAt)
	return e, err
}

// CollectEntries reads every row of a query selecting EntryCols.
func CollectEntries(rows pgx.Rows, err error) ([]Entry, error) {
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Entry, error) { return ScanEntry(row) })
}

// collectEntriesWithTextOmission reads rows selected with EntryCols and
// trailing imported_html_count and body_omitted columns. Body and fields can
// be SQL NULL.
func collectEntriesWithTextOmission(rows pgx.Rows, err error) ([]Entry, error) {
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Entry, error) {
		var count int
		var omitted bool
		e, err := scanEntry(row, &count, &omitted)
		if omitted {
			e.ImportedHTMLCount = count
		}
		e.BodyOmitted = omitted
		return e, err
	})
}

// ---- public reads: published only ----

func (s *Store) Languages(ctx context.Context) ([]Language, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT code, url_prefix, is_default, direction FROM languages WHERE active ORDER BY is_default DESC, code`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Language{}
	for rows.Next() {
		var l Language
		if err := rows.Scan(&l.Code, &l.URLPrefix, &l.IsDefault, &l.Direction); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// TermSummary is a term as embedded in a public entry response.
type TermSummary struct {
	ID       uuid.UUID `json:"id"`
	Taxonomy string    `json:"taxonomy"`
	Slug     string    `json:"slug"`
	Name     string    `json:"name"`
}

// GetPublished returns a published entry with its published translations and
// its terms in the entry's language and in a taxonomy of its type. With fb, a slug lang lacks is served by
// the default language's entry, if lang has no translation of it.
func (s *Store) GetPublished(ctx context.Context, typ, lang, slug string, fb Fallback) (Entry, []Translation, []TermSummary, error) {
	var e Entry
	termList := []TermSummary{}
	fallbackLang := lang
	if fb.appliesTo(lang) && slices.Contains(fb.Types, typ) {
		fallbackLang = fb.Lang
	}
	err := s.pool.QueryRow(ctx, `SELECT `+EntryCols+`, `+publicCover("entries.cover_media_id", "entries.lang")+`, `+shareImageVersion+`,
		COALESCE((SELECT json_agg(json_build_object('id', t.id, 'taxonomy', t.taxonomy, 'slug', t.slug, 'name', t.name)
			ORDER BY t.taxonomy, t.name)
			FROM entry_terms et JOIN terms t ON t.id = et.term_id AND t.lang = entries.lang
			WHERE et.entry_id = entries.id AND `+model.TermCounts("t.taxonomy", "entries.type", "$5")+`), '[]'::json)
		FROM entries
		WHERE status = 'published' AND type = $2 AND slug = $3 AND lang IN ($1, $4)
		  AND (lang = $1 OR `+untranslatedIn+`)
		ORDER BY lang = $1 DESC
		LIMIT 1`, lang, typ, slug, fallbackLang, s.model.TaxonomyTypes()).Scan(
		&e.ID, &e.Type, &e.Slug, &e.Lang, &e.TranslationGroup, &e.AuthorID, &e.Status, &e.TranslationStatus,
		&e.SourceChanged, &e.Title, &e.Body, &e.SEO, &e.PublishedAt, &e.PublishAt, &e.CreatedAt, &e.UpdatedAt, &e.Version, &e.CoverMediaID, &e.Excerpt, &e.CommentsClosed, &e.TrashedAt, &e.fields, &e.Cover, &e.ShareImageVersion, &termList)
	if errors.Is(err, pgx.ErrNoRows) {
		return e, nil, nil, ErrNotFound
	}
	if err != nil {
		return e, nil, nil, err
	}
	rows, err := s.pool.Query(ctx, `SELECT lang, slug FROM entries
		WHERE translation_group = $1 AND status = 'published' AND id <> $2
		  AND lang IN (SELECT code FROM languages WHERE active) ORDER BY lang`,
		e.TranslationGroup, e.ID)
	if err != nil {
		return e, nil, nil, err
	}
	defer rows.Close()
	tr := []Translation{}
	for rows.Next() {
		var t Translation
		if err := rows.Scan(&t.Lang, &t.Slug); err != nil {
			return e, nil, nil, err
		}
		tr = append(tr, t)
	}
	return e, tr, termList, rows.Err()
}

// ---- admin ----

// ListFilter narrows an admin entry list. Empty strings and nil pointers
// match everything; Limit is clamped to 1..100 (default 50). Q matches title
// or slug as a case-insensitive substring, with % and _ taken literally.
type ListFilter struct {
	AuthorID         *uuid.UUID
	Type             string
	Lang             string
	Status           string
	Q                string
	TranslationGroup *uuid.UUID
	ScheduledChange  *bool
	// Assignee matches entries whose editor or reviewer is this user.
	Assignee *uuid.UUID
	// Author is the author the caller filters by. AuthorID restricts what the
	// caller may see, so ListPage's author counts honour it and ignore Author.
	Author *uuid.UUID
	Tag    *uuid.UUID
	// Category is the category the caller filters by.
	Category *uuid.UUID
	// UpdatedFrom is inclusive and UpdatedTo exclusive.
	UpdatedFrom *time.Time
	UpdatedTo   *time.Time
	// PublishMonth is the first instant of a month; it matches entries
	// published, or scheduled to publish, within that month.
	PublishMonth *time.Time
	// PublishFrom and PublishTo, both inclusive and set together, match
	// scheduled entries that publish in the window and live entries whose
	// working draft does. Each listed entry's ScheduledKind says which.
	PublishFrom *time.Time
	PublishTo   *time.Time
	// ImportedHTML true lists only entries whose body holds an imported HTML
	// block; false excludes them.
	ImportedHTML *bool
	// ReviewState is one of ReviewStates.
	ReviewState string
	// InTrash true lists only entries in the trash; false leaves them out.
	InTrash *bool
	// FileNames asks ListPage for EntryPage.Files, for a caller who may read
	// the media library.
	FileNames bool
	// Sort is one of ListSortsFor's; empty means newest edit first.
	Sort   string
	Limit  int
	Offset int
	// After lists the entries behind this one, as EntryPage.NextCursor names it.
	// It needs the sort -created_at and no Offset.
	After *db.Cursor
	// TextBytes caps the total stored size of the bodies, seo objects,
	// excerpts and custom fields the ordered page counts. Zero means no cap.
	// The first entry whose text does not fit, and every entry after it, has
	// BodyOmitted true instead of body and fields; seo and excerpt stay.
	TextBytes int
	// extra is how many rows ListPage reads past Limit.
	extra int
}

// MaxPublishWindow is the longest publish window an admin list accepts.
const MaxPublishWindow = 62 * 24 * time.Hour

// MaxRevisionNote is the longest revision note a save accepts, in characters.
const MaxRevisionNote = 200

// revisionNote is the note a save stores: nil keeps the stored one, which an
// autosave does, and a save without a note clears it.
func (in Input) revisionNote(autosave bool) *string {
	if autosave {
		return nil
	}
	note := ""
	if in.RevisionNote != nil {
		note = strings.TrimSpace(*in.RevisionNote)
	}
	return &note
}

// recordChangeTx records who changed the entry, through which agent, and with
// a non-nil note the note, and counts the editor out of deciding its review. A
// nil editor is an internal change and leaves the last person's change shown.
func recordChangeTx(ctx context.Context, tx pgx.Tx, id uuid.UUID, editor *auth.User, note *string) error {
	if editor == nil {
		return nil
	}
	if err := recordUpdaterTx(ctx, tx, id, editor, note); err != nil {
		return err
	}
	return recordReviewEditorTx(ctx, tx, id, editor.ID)
}

// recordUpdaterTx is recordChangeTx without counting the editor out of the
// review.
func recordUpdaterTx(ctx context.Context, tx pgx.Tx, id uuid.UUID, editor *auth.User, note *string) error {
	if editor == nil {
		return nil
	}
	_, err := tx.Exec(ctx, `UPDATE entries SET updated_by = $2, updated_by_agent = $3,
		revision_note = coalesce($4, revision_note), updated_by_impersonator = $5 WHERE id = $1`,
		id, editor.ID, editor.Agent, note, deploy.ImpersonatorFrom(ctx))
	return err
}

// editorID is u's id, or nil for an internal caller, recorded as nobody.
func editorID(u *auth.User) *uuid.UUID {
	if u == nil {
		return nil
	}
	return &u.ID
}

// recordPublisherTx records u as who made the entry's current content live
// and ends the entry's review round, so the next change starts from draft.
func recordPublisherTx(ctx context.Context, tx pgx.Tx, id uuid.UUID, u *auth.User) error {
	if err := wentLiveTx(ctx, tx, id, editorID(u)); err != nil {
		return err
	}
	if u == nil {
		return nil
	}
	_, err := tx.Exec(ctx, `UPDATE entries SET published_by = $2 WHERE id = $1`, id, u.ID)
	return err
}

// MaxListQuery is the longest q an admin entry list accepts, in characters.
const MaxListQuery = 200

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

func (s *Store) checkListFilter(ctx context.Context, f ListFilter) error {
	if f.Type != "" {
		if _, err := checkType(s.model, f.Type); err != nil {
			return err
		}
	}
	switch {
	case f.Status != "" && !ValidStatus(f.Status):
		return ValidationError{Msg: "status must be draft, scheduled, published, private or trash", Field: "status"}
	case utf8.RuneCountInString(f.Q) > MaxListQuery:
		return ValidationError{Msg: fmt.Sprintf("q must be at most %d characters", MaxListQuery), Field: "q"}
	case !validText(f.Q):
		return ValidationError{Msg: "q must be valid text", Field: "q"}
	case f.ReviewState != "" && !slices.Contains(ReviewStates, f.ReviewState):
		return ValidationError{Msg: "review_state must be one of " + strings.Join(ReviewStates, ", "), Field: "review_state"}
	case f.After != nil && (f.Sort != newestCreated || f.Offset != 0):
		return ValidationError{Msg: "cursor needs sort=" + newestCreated + " and no offset", Field: "cursor"}
	case (f.PublishFrom == nil) != (f.PublishTo == nil):
		return ValidationError{Msg: "publish_from and publish_to go together", Field: "publish_to"}
	case f.PublishFrom != nil && f.PublishFrom.After(*f.PublishTo):
		return ValidationError{Msg: "publish_from must not be after publish_to", Field: "publish_from"}
	case f.PublishFrom != nil && f.PublishTo.Sub(*f.PublishFrom) > MaxPublishWindow:
		return ValidationError{Msg: "the publish window must be at most 62 days", Field: "publish_to"}
	}
	if f.Lang == "" {
		return nil
	}
	var known bool
	if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM languages WHERE code = $1)`, f.Lang).Scan(&known); err != nil {
		return err
	}
	if !known {
		return ValidationError{Msg: "unknown lang", Field: "lang"}
	}
	return nil
}

// listLimit is the page size a list serves for the one asked for.
func listLimit(n int) int {
	if n <= 0 {
		return 50
	}
	return min(n, 100)
}

// ListAll returns entries matching the filter, newest edit first unless
// f.Sort says otherwise.
func (s *Store) ListAll(ctx context.Context, f ListFilter) ([]Entry, error) {
	if err := s.checkListFilter(ctx, f); err != nil {
		return nil, err
	}
	f.Limit = listLimit(f.Limit)
	f.Offset = max(f.Offset, 0)
	args := append(append(f.args(), f.After.Args()...), f.Limit+f.extra, f.Offset)
	firstOrderArg := len(args) + 1
	if f.TextBytes > 0 {
		firstOrderArg++
	}
	order, orderArgs, err := s.listOrder(f, firstOrderArg)
	if err != nil {
		return nil, err
	}
	queryArgs := slices.Clone(args)
	if f.TextBytes > 0 {
		queryArgs = append(queryArgs, f.TextBytes)
	}
	queryArgs = append(queryArgs, orderArgs...)
	var list []Entry
	if f.TextBytes > 0 {
		list, err = collectEntriesWithTextOmission(s.pool.Query(ctx, `WITH page AS (
			SELECT entries.* FROM entries
			WHERE `+listMatches+` AND `+listAfter+`
			ORDER BY `+order+` LIMIT $23 OFFSET $24
		), measured AS (
			SELECT entries.*,
				sum(octet_length(body::text) + octet_length(seo::text) + octet_length(excerpt) + octet_length(fields::text)) OVER (
					ORDER BY `+order+` ROWS BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW
				) AS text_bytes
			FROM page entries
		)
		SELECT `+entryColsBeforeBody+`,
			CASE WHEN text_bytes <= $25 THEN body END AS body,
			`+entryColsAfterBody+`,
			CASE WHEN text_bytes <= $25 THEN fields END AS fields,
			CASE
				WHEN text_bytes <= $25 THEN 0
				WHEN jsonb_typeof(body) = 'array' THEN (
					SELECT CASE WHEN bool_or(
						jsonb_typeof(block.value) NOT IN ('object', 'null')
						OR (jsonb_typeof(block.value) = 'object' AND block.value ? '_type'
						AND jsonb_typeof(block.value -> '_type') NOT IN ('string', 'null'))
					) THEN 0 ELSE count(*) FILTER (
						WHERE jsonb_typeof(block.value) = 'object' AND block.value ->> '_type' = 'importedHtml'
					)::int END
					FROM jsonb_array_elements(body) AS block
				)
				ELSE 0
			END AS imported_html_count,
			text_bytes > $25 AS body_omitted
		FROM measured entries
		ORDER BY `+order, queryArgs...))
	} else {
		list, err = CollectEntries(s.pool.Query(ctx, `SELECT `+EntryCols+` FROM entries
			WHERE `+listMatches+` AND `+listAfter+`
			ORDER BY `+order+` LIMIT $23 OFFSET $24`,
			queryArgs...))
	}
	if err != nil {
		return nil, err
	}
	if list, err = s.draftFlags(ctx, list); err != nil {
		return nil, err
	}
	if list, err = s.assignmentFields(ctx, list); err != nil {
		return nil, err
	}
	if f.PublishFrom != nil {
		for i := range list {
			list[i].ScheduledKind = "change"
			if list[i].Status == "scheduled" {
				list[i].ScheduledKind = "new"
			}
		}
	}
	return s.listDetails(ctx, list)
}

func (s *Store) Get(ctx context.Context, id uuid.UUID) (Entry, error) {
	e, err := ScanEntry(s.pool.QueryRow(ctx, `SELECT `+EntryCols+` FROM entries WHERE id = $1`, id))
	return s.show(e), err
}

func (s *Store) Create(ctx context.Context, in Input, author *auth.User) (Entry, error) {
	return s.create(ctx, in, author, nil)
}

// create is Create with after, when set, run in the insert's transaction.
func (s *Store) create(ctx context.Context, in Input, author *auth.User, after func(tx pgx.Tx, e Entry) error) (Entry, error) {
	if err := s.validate(&in, author); err != nil {
		return Entry{}, err
	}
	if err := checkBodyLinkLengths(in.Body); err != nil {
		return Entry{}, err
	}
	if author == nil {
		return Entry{}, ErrForbidden
	}
	authorID := author.ID
	if in.AuthorID != nil && *in.AuthorID != author.ID {
		if !author.Has(auth.CapEntriesEditAny) {
			return Entry{}, ErrForbidden
		}
		authorID = *in.AuthorID
	}
	in.fill(Entry{})
	group, err := db.NewID()
	if err != nil {
		return Entry{}, err
	}
	if in.TranslationGroup != nil {
		existing, err := ScanEntry(s.pool.QueryRow(ctx, `SELECT `+EntryCols+` FROM entries
			WHERE translation_group = $1 ORDER BY created_at LIMIT 1`, *in.TranslationGroup))
		if errors.Is(err, ErrNotFound) {
			return Entry{}, ValidationError{Msg: "translation_group does not exist", Field: "translation_group"}
		}
		if err != nil {
			return Entry{}, err
		}
		if !auth.CanEditEntry(author, existing.AuthorID, existing.Status) {
			return Entry{}, ErrForbidden
		}
		group = *in.TranslationGroup
	}
	e, err := db.InTx(ctx, s.pool, func(tx pgx.Tx) (Entry, error) {
		if err := redirects.LockAddressesTx(ctx, tx); err != nil {
			return Entry{}, err
		}
		if err := lockGroupsTx(ctx, tx, group); err != nil {
			return Entry{}, err
		}
		if err := s.checkReservedPathTx(ctx, tx, Entry{}, in); err != nil {
			return Entry{}, err
		}
		if err := checkCover(ctx, tx, in.CoverMediaID.ID); err != nil {
			return Entry{}, err
		}
		if err := s.resolveFieldsTx(ctx, tx, &in, fieldsBase{group: group, editor: author}); err != nil {
			return Entry{}, err
		}
		text, adminText := s.fieldsText(in.Type, in.fields)
		id, err := db.NewID()
		if err != nil {
			return Entry{}, err
		}
		if err := checkAddressFreeTx(ctx, tx, id, group, in, author); err != nil {
			return Entry{}, err
		}
		e, err := ScanEntry(tx.QueryRow(ctx, `INSERT INTO entries (id, type, slug, lang, translation_group, author_id, title, body, seo, publish_at, translation_status, cover_media_id, excerpt, comments_closed, created_by, fields, fields_text, fields_admin_text)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18) RETURNING `+EntryCols,
			id, in.Type, in.Slug, in.Lang, group, authorID, in.Title, in.Body, in.SEO, in.PublishAt, translationStatusOrDefault(in.TranslationStatus),
			in.CoverMediaID.ID, *in.Excerpt, *in.CommentsClosed, author.ID, in.fields, text, adminText))
		if err != nil {
			return e, mapErr(err)
		}
		if after != nil {
			if err := after(tx, e); err != nil {
				return Entry{}, err
			}
		}
		if err := recordChangeTx(ctx, tx, e.ID, author, in.revisionNote(false)); err != nil {
			return e, err
		}
		if in.TranslationGroup != nil {
			if err := recordSourceRevisionTx(ctx, tx, e.ID); err != nil {
				return e, err
			}
			// A new source keeps the entries in the trash like itself.
			result := writeResult{change: publishChange(e, e, false, author)}
			if err := s.shareFieldsTx(ctx, tx, e, author, &result); err != nil {
				return e, err
			}
			if err := s.queueTx(ctx, tx, result); err != nil {
				return e, err
			}
		}
		return e, publishEntryChangedTx(ctx, tx, e, author)
	})
	if err != nil {
		return Entry{}, err
	}
	return s.WithDetails(ctx, e)
}

// SaveOptions controls a save. IfVersion, when not zero, refuses the save with a
// StaleVersionError unless the entry is still at that version. Autosave keeps
// the change out of the revision history.
type SaveOptions struct {
	IfVersion int
	Autosave  bool
}

// Update changes an entry's fields; its status is untouched. A nil editor is an
// internal caller and skips the permission check.
func (s *Store) Update(ctx context.Context, id uuid.UUID, in Input, editor *auth.User) (Entry, error) {
	return s.Save(ctx, id, in, editor, SaveOptions{})
}

// Save is Update with a version check and optional autosave. A save that
// changes nothing but the translation status keeps the entry's schedule and
// approval, and needs only the right to edit the entry.
func (s *Store) Save(ctx context.Context, id uuid.UUID, in Input, editor *auth.User, opts SaveOptions) (Entry, error) {
	e, err := s.save(ctx, id, in, editor, opts)
	if err != nil {
		return Entry{}, err
	}
	return s.WithDetails(ctx, e)
}

func (s *Store) save(ctx context.Context, id uuid.UUID, in Input, editor *auth.User, opts SaveOptions) (Entry, error) {
	if err := s.validate(&in, editor); err != nil {
		return Entry{}, err
	}
	if e, err := s.saveDraft(ctx, id, in, editor, opts); !errors.Is(err, errNotLive) {
		return e, err
	}
	manageRedirects := editor == nil || editor.Has(auth.CapRedirectsManage)
	return s.writeAfter(ctx, id, editor, false, nil, manageRedirects, lockScheduling(ctx, editor, in.PublishAt != nil), func(tx pgx.Tx) (Entry, error) {
		if err := CheckSaveTx(ctx, tx, id, editor); err != nil {
			return Entry{}, err
		}
		before, err := ScanEntry(tx.QueryRow(ctx, `SELECT `+EntryCols+` FROM entries WHERE id = $1`, id))
		if err != nil {
			return Entry{}, err
		}
		if before.Status == "published" {
			// Published since saveDraft looked: the edit must not go live.
			return Entry{}, StaleVersionError{Current: before.Version}
		}
		if err := checkKept(before, in); err != nil {
			return Entry{}, err
		}
		if err := s.checkReservedPathTx(ctx, tx, before, in); err != nil {
			return Entry{}, err
		}
		if movesTo(before, in) {
			if err := checkAddressFreeTx(ctx, tx, id, before.TranslationGroup, in, editor); err != nil {
				return Entry{}, err
			}
		}
		if err := checkReassign(before, in, editor); err != nil {
			return Entry{}, err
		}
		in.fill(before)
		if err := checkBodyLinkLengths(in.Body, before.Body); err != nil {
			return Entry{}, err
		}
		if err := checkCover(ctx, tx, in.CoverMediaID.ID); err != nil {
			return Entry{}, err
		}
		if err := s.resolveFieldsTx(ctx, tx, &in, before.fieldsBase(in, editor)); err != nil {
			return Entry{}, err
		}
		text, adminText := s.fieldsText(in.Type, in.fields)
		if before.Status == "scheduled" && in.PublishAt != nil && !in.PublishAt.After(time.Now()) {
			return Entry{}, ValidationError{Msg: "publish_at must be in the future when status is scheduled", Field: "publish_at"}
		}
		var draftID *uuid.UUID
		e, err := scanEntry(tx.QueryRow(ctx, `UPDATE entries SET type = $2, slug = $3, lang = $4, title = $5,
			body = $6, seo = $7, publish_at = coalesce($8, publish_at),
			translation_status = CASE WHEN $10 = '' THEN translation_status ELSE $10 END,
			source_changed = CASE WHEN $10 = 'done' THEN false ELSE source_changed END,
			cover_media_id = $11, excerpt = $12, comments_closed = $18, author_id = coalesce($13, author_id),
			scheduled_by = CASE WHEN status = 'scheduled' AND $8::timestamptz IS DISTINCT FROM publish_at
				AND $8::timestamptz IS NOT NULL THEN $14 ELSE scheduled_by END,
			fields = $15, fields_text = $16, fields_admin_text = $17,
			version = version + 1, updated_at = now()
			WHERE id = $1 AND ($9 = 0 OR version = $9) RETURNING `+EntryCols+`, draft_id`,
			id, in.Type, in.Slug, in.Lang, in.Title, in.Body, in.SEO, in.PublishAt, opts.IfVersion, in.TranslationStatus,
			in.CoverMediaID.ID, *in.Excerpt, in.AuthorID, editorID(editor), in.fields, text, adminText, *in.CommentsClosed), &draftID)
		e.DraftID = draftID
		if errors.Is(err, ErrNotFound) {
			return Entry{}, staleOrMissingTx(ctx, tx, id)
		}
		if err != nil {
			return e, err
		}
		if in.TranslationStatus == TranslationDone {
			if err := recordSourceRevisionTx(ctx, tx, id); err != nil {
				return Entry{}, err
			}
		}
		if err := recordChangeTx(ctx, tx, id, editor, in.revisionNote(opts.Autosave)); err != nil {
			return Entry{}, err
		}
		if opts.Autosave {
			return e, nil
		}
		return e, s.saveRevisionTx(ctx, tx, before, in, editor)
	})
}

var statuses = map[string]bool{"draft": true, "scheduled": true, "published": true, "private": true, "trash": true}

// ValidStatus reports whether status is one an entry can have.
func ValidStatus(status string) bool {
	return statuses[status]
}

// SetStatus publishes, schedules, unpublishes or trashes an entry for an
// internal caller; see SetStatusAs.
func (s *Store) SetStatus(ctx context.Context, id uuid.UUID, status string, requestedPublishAt ...*time.Time) (Entry, error) {
	var publishAt *time.Time
	if len(requestedPublishAt) > 0 {
		publishAt = requestedPublishAt[0]
	}
	return s.SetStatusAs(ctx, id, status, publishAt, nil)
}

// SetStatusAs publishes, schedules, unpublishes or trashes an entry. u is
// recorded as the editor of a working draft that taking the entry off the
// public site folds into it, and of the source change that flags its
// translations. It is ErrForbidden when u may not publish the entry; a nil u is
// an internal caller. While the site requires
// approval, publishing or scheduling an entry without an approval of its
// current version fails with ErrApprovalRequired. Publishing an entry that is
// already published puts nothing new live, so it needs no approval and leaves
// the review alone.
func (s *Store) SetStatusAs(ctx context.Context, id uuid.UUID, status string, publishAt *time.Time, u *auth.User) (Entry, error) {
	if err := checkStatus(status, publishAt); err != nil {
		return Entry{}, err
	}
	return s.setStatus(ctx, id, status, publishAt, u, false)
}

// PublishOverridingApproval publishes the entry as SetStatusAs does, but
// without a current approval when the site requires one, recording u on the
// entry's review as who overrode it. Only an administrator may; others get
// ErrForbidden. An entry already published is left as SetStatusAs leaves it,
// with no override recorded. The caller checks that u is at the admin in a
// browser session.
func (s *Store) PublishOverridingApproval(ctx context.Context, id uuid.UUID, u *auth.User) (Entry, error) {
	if u == nil || u.Role != auth.RoleAdministrator {
		return Entry{}, ErrForbidden
	}
	return s.setStatus(ctx, id, "published", nil, u, true)
}

func checkStatus(status string, publishAt *time.Time) error {
	if !ValidStatus(status) {
		return ValidationError{Msg: "status must be draft, scheduled, published, private or trash", Field: "status"}
	}
	if status == "scheduled" && publishAt == nil {
		return ValidationError{Msg: "publish_at is required when status is scheduled", Field: "publish_at"}
	}
	if status == "scheduled" && !publishAt.After(time.Now()) {
		return ValidationError{Msg: "publish_at must be in the future when status is scheduled", Field: "publish_at"}
	}
	return nil
}

// setStatus is SetStatusAs after checkStatus. override publishes without a
// current approval, as PublishOverridingApproval describes.
func (s *Store) setStatus(ctx context.Context, id uuid.UUID, status string, publishAt *time.Time, u *auth.User, override bool) (Entry, error) {
	var userID *uuid.UUID
	if u != nil {
		userID = &u.ID
	}
	return s.writeAfter(ctx, id, u, false, mayPublish(u), false, lockScheduling(ctx, u, status == "scheduled"), func(tx pgx.Tx) (Entry, error) {
		// write holds the row locked, so this is the status the change starts from.
		var was string
		if err := tx.QueryRow(ctx, `SELECT status FROM entries WHERE id = $1`, id).Scan(&was); err != nil {
			return Entry{}, err
		}
		// Publishing an entry that is already live puts nothing new on the
		// public site: its working draft stays a draft. The review round, its
		// editors and its approval stay as they are.
		republish := status == "published" && was == "published"
		if (status == "published" || status == "scheduled") && !republish {
			approved, err := approvalCurrentTx(ctx, tx, id)
			if err != nil {
				return Entry{}, err
			}
			if !approved && !override {
				return Entry{}, ErrApprovalRequired
			}
			if !approved {
				if err := recordOverrideTx(ctx, tx, id, u); err != nil {
					return Entry{}, err
				}
			}
		}
		// A nil u is an internal caller, recorded as nobody rather than as
		// whoever published or scheduled the entry last time.
		e, err := ScanEntry(tx.QueryRow(ctx, `UPDATE entries SET status = $2,
			published_at = CASE WHEN $2 = 'published' THEN coalesce(published_at, now()) ELSE published_at END,
			draft_id = CASE WHEN $2 = 'published' THEN gen_random_uuid() ELSE draft_id END,
			published_by = CASE WHEN $2 = 'published' AND status <> 'published' THEN $4 ELSE published_by END,
			publish_at = CASE WHEN $2 = 'scheduled' THEN $3 ELSE publish_at END,
			scheduled_by = CASE WHEN $2 = 'scheduled' THEN $4 ELSE scheduled_by END,
			version = version + 1, updated_at = now() WHERE id = $1 RETURNING `+EntryCols, id, status, publishAt, userID))
		if err != nil {
			return e, err
		}
		if republish {
			// Still a write, so it records who made it, but the republisher
			// does not join the round's editors.
			if err := recordUpdaterTx(ctx, tx, id, u, nil); err != nil {
				return e, err
			}
			return e, keepApprovalTx(ctx, tx, id, e.Version-1, e.Version)
		}
		if err := recordChangeTx(ctx, tx, id, u, nil); err != nil {
			return e, err
		}
		if status == "published" {
			if err := s.checkGoesLiveTx(ctx, tx, e); err != nil {
				return e, err
			}
			return e, wentLiveTx(ctx, tx, id, userID)
		}
		// Once off the public site the entry is edited in place, so pending
		// edits join it rather than hiding in a draft nobody can publish.
		folded, err := s.foldDraftTx(ctx, tx, e, u)
		if err != nil || status != "scheduled" {
			return folded, err
		}
		if err := s.checkGoesLiveTx(ctx, tx, folded); err != nil {
			return folded, err
		}
		// The approval covered the working draft that was just folded in, so
		// it carries across both version bumps. The scheduler checks it again
		// when it publishes.
		return folded, keepApprovalTx(ctx, tx, id, e.Version-1, folded.Version)
	})
}

// Delete removes an entry. One that is due to go live, by itself or in a
// release, needs the right to publish it. A nil user is an internal caller and
// skips the permission check.
func (s *Store) Delete(ctx context.Context, id uuid.UUID, u *auth.User) (Entry, error) {
	return s.writeAfter(ctx, id, u, true, nil, false, func(tx pgx.Tx) error { return comments.LockModerationTx(ctx, tx) }, func(tx pgx.Tx) (Entry, error) {
		if err := checkDeleteTx(ctx, tx, id, u); err != nil {
			return Entry{}, err
		}
		var home bool
		e, err := scanEntry(tx.QueryRow(ctx, `DELETE FROM entries WHERE id = $1 RETURNING `+EntryCols+`, `+redirects.IsHomepage, id), &home)
		e.WasHomepage = home
		return e, err
	})
}

// mayPublish is the check write makes for a change that puts an entry on the
// public site, takes it off or schedules it. A nil u is an internal caller.
func mayPublish(u *auth.User) func(before Entry) bool {
	return func(before Entry) bool { return u == nil || auth.CanPublishEntry(u, before.AuthorID) }
}

// lockScheduling is the first step of a write that may schedule an entry.
func lockScheduling(ctx context.Context, u *auth.User, schedules bool) func(pgx.Tx) error {
	if !schedules {
		return nil
	}
	return func(tx pgx.Tx) error { return auth.LockSchedulingTx(ctx, tx, u) }
}

// write runs a change in a transaction and, when the entry was or now is
// public, records the change and queues a deploy in that same transaction.
// allowed, when set, is checked against the locked row, because what a caller
// read earlier can be stale; a save or delete makes its own check in fn. manageRedirects lets a
// move replace redirects the entry did not create. editor, nil for a change
// without a user, is recorded on translations a source change flags.
func (s *Store) write(ctx context.Context, id uuid.UUID, editor *auth.User, deleted bool, allowed func(before Entry) bool,
	manageRedirects bool, fn func(pgx.Tx) (Entry, error)) (Entry, error) {
	return s.writeAfter(ctx, id, editor, deleted, allowed, manageRedirects, nil, fn)
}

// writeAfter is write with first, when set, run before anything is locked.
func (s *Store) writeAfter(ctx context.Context, id uuid.UUID, editor *auth.User, deleted bool, allowed func(before Entry) bool,
	manageRedirects bool, first func(pgx.Tx) error, fn func(pgx.Tx) (Entry, error)) (Entry, error) {
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) (Entry, error) {
		if first != nil {
			if err := first(tx); err != nil {
				return Entry{}, err
			}
		}
		if err := redirects.LockAddressesTx(ctx, tx); err != nil {
			return Entry{}, err
		}
		before, err := lockWithTranslationsTx(ctx, tx, id)
		if err != nil {
			return Entry{}, err
		}
		return s.writeLockedTx(ctx, tx, before, editor, deleted, allowed, manageRedirects, fn)
	})
}

// writeLockedTx is write with redirects.LockAddressesTx held and the entries
// row already locked in tx, by lockWithTranslationsTx when fn may change what
// the entry shows.
func (s *Store) writeLockedTx(ctx context.Context, tx pgx.Tx, before Entry, editor *auth.User, deleted bool, allowed func(before Entry) bool,
	manageRedirects bool, fn func(pgx.Tx) (Entry, error)) (Entry, error) {
	result, err := s.writeLockedResultTx(ctx, tx, before, editor, deleted, allowed, manageRedirects, fn)
	if err != nil {
		return Entry{}, err
	}
	e := result.entry
	// Any of these can make the entry the source of its group's shared fields.
	if !deleted && (before.Status == "trash" || before.Type != e.Type || before.Lang != e.Lang || !fieldsEqual(before.fields, e.fields)) {
		if err := s.shareFieldsTx(ctx, tx, e, editor, &result); err != nil {
			return Entry{}, err
		}
	}
	return s.show(e), s.queueTx(ctx, tx, result)
}

// queueTx queues the deploy and the webhooks for what a write changed on the
// public site.
func (s *Store) queueTx(ctx context.Context, tx pgx.Tx, result writeResult) error {
	if len(result.tags) > 0 {
		if err := s.notify.PublicContentChangedTx(ctx, tx, result.tags, result.change); err != nil {
			return fmt.Errorf("queue publish: %w", err)
		}
	}
	if s.events == nil {
		return nil
	}
	for _, ev := range result.events {
		if err := s.events.EntryEventTx(ctx, tx, ev.name, ev.entry); err != nil {
			return fmt.Errorf("queue webhooks: %w", err)
		}
	}
	return nil
}

type writeResult struct {
	entry  Entry
	tags   []string
	events []entryEvent
	// change names the write for the deploy history.
	change deploy.Change
}

type entryEvent struct {
	name  string
	entry Entry
}

// writeLockedResultTx runs a locked entry write and returns the public effect
// it has, without queueing the deploy or webhook or sharing fields with the
// entry's translations. Batching several entries in one publish uses the same
// write rules and queues one deploy for them all.
func (s *Store) writeLockedResultTx(ctx context.Context, tx pgx.Tx, before Entry, editor *auth.User, deleted bool, allowed func(before Entry) bool,
	manageRedirects bool, fn func(pgx.Tx) (Entry, error)) (writeResult, error) {
	id := before.ID
	if allowed != nil && !allowed(before) {
		return writeResult{}, ErrForbidden
	}
	// Deleting an entry clears entry_id on its menu items, so membership must
	// be checked before the mutation for delete to see it.
	inMenu, err := entryInAnyMenuTx(ctx, tx, id)
	if err != nil {
		return writeResult{}, err
	}
	termTags, err := entryTermTagsTx(ctx, tx, id)
	if err != nil {
		return writeResult{}, err
	}
	redirectsChanged := false
	if deleted {
		if redirectsChanged, err = redirects.DropEntryHomeRedirectsTx(ctx, tx, id); err != nil {
			return writeResult{}, fmt.Errorf("remove the entry's redirects at the language root: %w", err)
		}
	}
	e, err := fn(tx)
	if err != nil {
		return writeResult{}, mapErr(err)
	}
	if contentChanged(before, e) || s.translatableFieldsChanged(before, e) {
		if err := markTranslationsOutdatedTx(ctx, tx, before, editor); err != nil {
			return writeResult{}, fmt.Errorf("mark translations outdated: %w", err)
		}
	}
	if before.Lang != e.Lang {
		// Terms are per language. A published draft's term set may already
		// hold terms in the new language; every other term goes.
		if _, err := tx.Exec(ctx, `DELETE FROM entry_terms et USING terms t
			WHERE et.entry_id = $1 AND t.id = et.term_id AND t.lang <> $2`, id, e.Lang); err != nil {
			return writeResult{}, err
		}
	}
	entryMoved := before.Status == "published" && e.Status == "published" &&
		(before.Type != e.Type || before.Slug != e.Slug || before.Lang != e.Lang)
	if entryMoved {
		oldRef := redirects.EntryRef{Type: before.Type, Slug: before.Slug, Lang: before.Lang}
		newRef := redirects.EntryRef{Type: e.Type, Slug: e.Slug, Lang: e.Lang}
		if err := redirects.RecordEntryMoveForModelTx(ctx, tx, id, oldRef, newRef, manageRedirects, s.model); err != nil {
			return writeResult{}, fmt.Errorf("record entry redirect: %w", err)
		}
		redirectsChanged = true
	}
	if e.Status == "published" {
		dropped, err := redirects.DropHomeRedirectsTx(ctx, tx, s.model)
		if err != nil {
			return writeResult{}, fmt.Errorf("remove redirects at the language root: %w", err)
		}
		redirectsChanged = redirectsChanged || dropped
	}
	var tags []string
	if before.Status == "published" || e.Status == "published" {
		if !deleted {
			// fn may have tagged the entry, which puts it on another archive.
			added, err := entryTermTagsTx(ctx, tx, id)
			if err != nil {
				return writeResult{}, err
			}
			for _, tag := range added {
				if !slices.Contains(termTags, tag) {
					termTags = append(termTags, tag)
				}
			}
		}
		tags = PublicChangeTags(before, e, deleted, inMenu, redirectsChanged, termTags)
	} else if redirectsChanged {
		tags = []string{"redirects"}
	}
	// Queued here, not in the caller, so a release publish emits the same live
	// event per entry as a single write.
	emit := e
	if deleted {
		emit.ID = before.ID
		emit.AuthorID = before.AuthorID
	}
	if err := publishEntryChangedTx(ctx, tx, emit, editor); err != nil {
		return writeResult{}, err
	}
	result := writeResult{entry: e, tags: tags, change: publishChange(before, e, deleted, editor)}
	if name := EntryEventFor(before, e, deleted); name != "" {
		result.events = append(result.events, entryEvent{name: name, entry: e})
	}
	return result, nil
}

// publishChange names the entry and what happened to it, for the deploy
// history.
func publishChange(before, after Entry, deleted bool, editor *auth.User) deploy.Change {
	entryID := after.ID
	if deleted {
		entryID = before.ID
	}
	c := deploy.Change{Kind: deploy.KindPublish, EntryID: &entryID}
	if editor != nil {
		c.ActorID = &editor.ID
	}
	switch {
	case deleted:
		c.Summary = fmt.Sprintf("Deleted '%s'", before.Title)
	case before.Status != "published" && after.Status != "published":
		// Only its translations are live: it changed a field they share.
		c.Summary = fmt.Sprintf("Updated '%s'", after.Title)
	case before.Status != "published":
		c.Summary = fmt.Sprintf("Published '%s'", after.Title)
	case after.Status != "published":
		c.Summary = fmt.Sprintf("Unpublished '%s'", after.Title)
	default:
		c.Summary = fmt.Sprintf("Updated '%s'", after.Title)
	}
	return c
}

// staleOrMissingTx explains why a version-checked update matched no row.
func staleOrMissingTx(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	var current int
	err := tx.QueryRow(ctx, `SELECT version FROM entries WHERE id = $1`, id).Scan(&current)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	return StaleVersionError{Current: current}
}

// entryTermTagsTx returns the cache tags for term archives containing this
// entry. It runs before the mutation so deleting a published entry still
// invalidates every archive it used to appear on.
func entryTermTagsTx(ctx context.Context, tx pgx.Tx, entryID uuid.UUID) ([]string, error) {
	rows, err := tx.Query(ctx, `SELECT term_id FROM entry_terms WHERE entry_id = $1 ORDER BY term_id`, entryID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	tags := []string{}
	for rows.Next() {
		var termID uuid.UUID
		if err := rows.Scan(&termID); err != nil {
			return nil, err
		}
		tags = append(tags, "term:"+termID.String())
	}
	return tags, rows.Err()
}

// TagsForChange returns the cache tags a published-entry write can affect. The
// entry and group cover detail pages and hreflang alternates. List tags cover
// indexes, and language tags cover navigation. Language tags are included when
// the entry's slug, type, language or status moves it in or out of navigation
// (or the entry is deleted); list tags also follow edits to fields indexes
// display. Old and new values are both included for a move.
func TagsForChange(before, after Entry, deleted bool) []string {
	tags := []string{
		"entry:" + after.ID.String(),
		"group:" + after.TranslationGroup.String(),
	}
	if navigationChanged(before, after, deleted) {
		tags = append(tags,
			"list:"+after.Type+":"+after.Lang,
			"lang:"+after.Lang,
		)
		if before.Type != after.Type || before.Lang != after.Lang {
			tags = append(tags, "list:"+before.Type+":"+before.Lang)
		}
		if before.Lang != after.Lang {
			tags = append(tags, "lang:"+before.Lang)
		}
	}
	if !navigationChanged(before, after, deleted) && listContentChanged(before, after) {
		// Index pages and agent indexes show titles, excerpts and descriptions.
		tags = append(tags, "list:"+after.Type+":"+after.Lang)
	}
	return tags
}

// PublicChangeTags returns every cache tag a write to a public entry purges:
// TagsForChange, the term archives in termTags, "site" when an entry in a menu
// moves in or out of navigation, and "redirects" when the write changed one.
func PublicChangeTags(before, after Entry, deleted, inMenu, redirectsChanged bool, termTags []string) []string {
	tags := append(TagsForChange(before, after, deleted), termTags...)
	if inMenu && navigationChanged(before, after, deleted) {
		tags = append(tags, "site")
	}
	if redirectsChanged {
		tags = append(tags, "redirects")
	}
	return tags
}

func navigationChanged(before, after Entry, deleted bool) bool {
	return deleted || before.Status != after.Status || before.Slug != after.Slug ||
		before.Type != after.Type || before.Lang != after.Lang
}

func listContentChanged(before, after Entry) bool {
	return contentChanged(before, after) || !fieldsEqual(before.fields, after.fields)
}

// contentChanged reports a change to what every entry has, whatever its type.
func contentChanged(before, after Entry) bool {
	return before.Title != after.Title || !bytes.Equal(before.Body, after.Body) || !bytes.Equal(before.SEO, after.SEO) ||
		before.Excerpt != after.Excerpt || !sameID(before.CoverMediaID, after.CoverMediaID)
}

func sameID(a, b *uuid.UUID) bool {
	return a == nil && b == nil || a != nil && b != nil && *a == *b
}

func entryInAnyMenuTx(ctx context.Context, tx pgx.Tx, entryID uuid.UUID) (bool, error) {
	var exists bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM menu_items WHERE entry_id = $1)`, entryID).Scan(&exists)
	return exists, err
}

// checkReservedPathTx rejects entries whose public path is a content list or
// language home, which the site renders itself. A switched-off language's paths
// are only closed to an entry that moves there from before: a language added
// switched off may share a page's address, and that page stays editable. tx must
// hold redirects.LockAddressesTx: a page slug can collide with a language URL
// prefix, which languages.Store checks after taking a conflicting lock.
func (s *Store) checkReservedPathTx(ctx context.Context, tx pgx.Tx, before Entry, in Input) error {
	languages := redirects.AllLanguages
	if !movesTo(before, in) {
		languages = redirects.ActiveLanguages
	}
	langs, err := languages(ctx, tx)
	if err != nil {
		return err
	}
	if redirects.EntryPathReservedForModel(redirects.EntryRef{Type: in.Type, Slug: in.Slug, Lang: in.Lang}, langs, s.model) {
		return errReservedPath
	}
	return nil
}

// checkGoesLiveTx is checkReservedPathTx for an entry that is not live and that
// a write publishes or schedules. The site has nothing at its address yet, so a
// switched-off language's paths are closed to it also when it has the slug
// already, as a draft made before the language was added can.
func (s *Store) checkGoesLiveTx(ctx context.Context, tx pgx.Tx, e Entry) error {
	return s.checkReservedPathTx(ctx, tx, Entry{}, Input{Type: e.Type, Slug: e.Slug, Lang: e.Lang})
}

// ReservedPathReason is what a refused save or publish says about a slug whose
// address the site keeps for itself.
const ReservedPathReason = "slug would take over a content list or a language home page"

var errReservedPath = ValidationError{Msg: ReservedPathReason, Field: "slug"}

// Validate checks what does not depend on the content model, and fills empty
// Body and SEO with their defaults. See ValidateFor.
func (in *Input) Validate() error {
	return in.validate()
}

func (in *Input) validate() error {
	switch {
	case in.Type == "":
		return ValidationError{Msg: "type is required", Field: "type"}
	case !utf8.ValidString(in.Slug):
		return ValidationError{Msg: "slug must be valid UTF-8", Field: "slug"}
	case in.Lang == "":
		return ValidationError{Msg: "lang is required", Field: "lang"}
	case in.Title == "" || len(in.Title) > 500:
		return ValidationError{Msg: "title is required (at most 500 characters)", Field: "title"}
	case in.TranslationStatus != "" && !ValidTranslationStatus(in.TranslationStatus):
		return ValidationError{Msg: "translation_status must be in_progress, needs_review or done", Field: "translation_status"}
	case in.Excerpt != nil && utf8.RuneCountInString(*in.Excerpt) > MaxExcerpt:
		return ValidationError{Msg: fmt.Sprintf("excerpt must be at most %d characters", MaxExcerpt), Field: "excerpt"}
	case in.Excerpt != nil && !validText(*in.Excerpt):
		return ValidationError{Msg: "excerpt must be valid text", Field: "excerpt"}
	case in.RevisionNote != nil && utf8.RuneCountInString(*in.RevisionNote) > MaxRevisionNote:
		return ValidationError{Msg: fmt.Sprintf("revision_note must be at most %d characters", MaxRevisionNote), Field: "revision_note"}
	case in.RevisionNote != nil && !validText(*in.RevisionNote):
		return ValidationError{Msg: "revision_note must be valid text", Field: "revision_note"}
	}
	canonical, slugErr := slug.Canonical(in.Slug)
	if slugErr != nil {
		return ValidationError{Msg: "slug must be lowercase letters, decimal digits, combining marks and single dashes", Field: "slug"}
	}
	in.Slug = canonical
	if in.FocusKeyword != nil {
		if err := checkFocusKeyword(*in.FocusKeyword); err != nil {
			return err
		}
	}
	// A JSON null body is stored as an empty one: the renderers iterate the
	// body as an array.
	if len(in.Body) == 0 || string(in.Body) == "null" {
		in.Body = json.RawMessage(`[]`)
	}
	if err := checkBodySize(in.Body); err != nil {
		return err
	}
	var blocks []map[string]any
	if err := json.Unmarshal(in.Body, &blocks); err != nil {
		return ValidationError{Msg: "body must be an array of Portable Text blocks", Field: "body"}
	}
	if err := validateBody(blocks); err != nil {
		return err
	}
	if len(in.SEO) == 0 || string(in.SEO) == "null" {
		in.SEO = json.RawMessage(`{}`)
	}
	if StoredSize(in.SEO) > MaxSEOBytes {
		return ValidationError{Msg: fmt.Sprintf("seo is too large: at most %d KiB", MaxSEOBytes>>10), Field: "seo"}
	}
	var seo map[string]any
	if err := json.Unmarshal(in.SEO, &seo); err != nil {
		return ValidationError{Msg: "seo must be an object", Field: "seo"}
	}
	// ai_usage is checked first so a malformed value answers 400 even when
	// another SEO field is also invalid.
	if usage, present := seo["ai_usage"]; present {
		if err := validateAIUsage(usage, present); err != nil {
			return err
		}
	}
	for _, key := range seoTextKeys {
		for seoKey, v := range seo {
			if !strings.EqualFold(seoKey, key) {
				continue
			}
			if err := checkSEOText(key, v); err != nil {
				return err
			}
		}
	}
	return nil
}

// seoTextKeys are the known text fields of a seo object. encoding/json readers
// match struct fields case-insensitively, so a differently cased spelling of a
// known key is still that key to them: compare with strings.EqualFold.
var seoTextKeys = []string{"title", "description", "robots", "canonical", "og_image"}

func checkSEOText(key string, v any) error {
	str, ok := v.(string)
	if !ok {
		return ValidationError{Msg: "seo." + key + " must be a string", Field: "seo"}
	}
	if (key == "canonical" || key == "og_image") && !redirects.ValidTarget(str) {
		return ValidationError{Msg: "seo." + key + " must be a site path or an absolute http(s) URL", Field: "seo"}
	}
	return nil
}

// CheckedSEO returns a stored seo object without the text fields a save would
// refuse today, for a reader of entries stored before that check. An object
// that passes comes back unchanged, and anything but an object as {}. The
// fields that stay keep their stored value, large numbers included.
func CheckedSEO(stored json.RawMessage) json.RawMessage {
	var seo map[string]json.RawMessage
	if err := json.Unmarshal(stored, &seo); err != nil {
		return json.RawMessage(`{}`)
	}
	before := len(seo)
	for _, key := range seoTextKeys {
		maps.DeleteFunc(seo, func(seoKey string, raw json.RawMessage) bool {
			if !strings.EqualFold(seoKey, key) {
				return false
			}
			var v any
			return json.Unmarshal(raw, &v) != nil || checkSEOText(key, v) != nil
		})
	}
	if len(seo) == before {
		return stored
	}
	out, err := json.Marshal(seo)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return out
}

// AIUsageError is a malformed seo.ai_usage. It answers 400, as a malformed
// site AI policy does when its JSON body fails to decode.
type AIUsageError struct{ Msg string }

func (e AIUsageError) Error() string { return e.Msg }

// aiUsageKeys are the purposes an entry may override; an absent key inherits
// the site value.
var aiUsageKeys = []string{"search", "ai_input", "ai_train"}

func validateAIUsage(v any, present bool) error {
	if !present {
		return nil
	}
	usage, ok := v.(map[string]any)
	if !ok {
		return AIUsageError{Msg: "seo.ai_usage must be an object"}
	}
	for key, value := range usage {
		if !slices.Contains(aiUsageKeys, key) {
			return AIUsageError{Msg: "seo.ai_usage has an unknown key (known: search, ai_input, ai_train)"}
		}
		if _, ok := value.(bool); !ok {
			return AIUsageError{Msg: "seo.ai_usage." + key + " must be true, false or absent"}
		}
	}
	return nil
}

func mapErr(err error) error {
	switch {
	case db.IsUniqueViolation(err):
		return ErrConflict
	case db.IsForeignKeyViolation(err):
		switch db.Constraint(err) {
		case "entries_cover_media_id_fkey", "entry_drafts_cover_media_id_fkey":
			return errUnknownCover
		case "entries_author_id_fkey":
			return errUnknownAuthor
		}
		return ValidationError{Msg: "unknown language", Field: "lang"}
	}
	return err
}

// validText rejects what a PostgreSQL text column cannot store.
func validText(s string) bool {
	return utf8.ValidString(s) && !strings.ContainsRune(s, 0)
}

// MaxExcerpt is the longest excerpt an entry accepts, in characters.
const MaxExcerpt = 1000

var (
	errUnknownCover  = ValidationError{Msg: "cover_media_id does not name an uploaded file", Field: "cover_media_id"}
	errUnknownAuthor = ValidationError{Msg: "author_id does not name a user", Field: "author_id"}
)

// fill gives the optional fields in leaves out the values cur has.
func (in *Input) fill(cur Entry) {
	if !in.CoverMediaID.Set {
		in.CoverMediaID = OptionalID{Set: true, ID: cur.CoverMediaID}
	}
	if in.Excerpt == nil {
		in.Excerpt = &cur.Excerpt
	}
	if in.CommentsClosed == nil {
		in.CommentsClosed = &cur.CommentsClosed
	}
}

// fieldsBase is where editor's save of in starts for e's custom fields.
func (e Entry) fieldsBase(in Input, editor *auth.User) fieldsBase {
	base := fieldsBase{id: e.ID, group: e.TranslationGroup, stored: e.fields, typ: e.Type, live: e.fields, liveType: e.Type, editor: editor, follow: in.restore}
	if e.Live != nil {
		base.live, base.liveType = e.Live.fields, e.Live.typ
	}
	return base
}

// checkReassign refuses a change of author that auth.CanSetAuthor does not allow
// the editor. A nil editor is an internal caller.
func checkReassign(before Entry, in Input, editor *auth.User) error {
	if in.AuthorID == nil || sameID(before.AuthorID, in.AuthorID) || editor == nil || auth.CanSetAuthor(editor, before.AuthorID, in.AuthorID) {
		return nil
	}
	return ErrForbidden
}

type rowQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// checkCover refuses a cover that is not an uploaded image.
func checkCover(ctx context.Context, q rowQuerier, id *uuid.UUID) error {
	if id == nil {
		return nil
	}
	var mime string
	err := q.QueryRow(ctx, `SELECT mime FROM media WHERE id = $1 AND status = 'live'`, *id).Scan(&mime)
	if errors.Is(err, pgx.ErrNoRows) {
		return errUnknownCover
	}
	if err != nil {
		return err
	}
	if !strings.HasPrefix(mime, "image/") {
		return ValidationError{Msg: "the cover must be an image", Field: "cover_media_id"}
	}
	return nil
}

// WithDetails adds the cover, author and terms version an admin read of one
// entry shows.
func (s *Store) WithDetails(ctx context.Context, e Entry) (Entry, error) {
	list, err := s.listDetails(ctx, []Entry{e})
	if err != nil {
		return Entry{}, err
	}
	var termsVersion int
	if err := s.pool.QueryRow(ctx, `SELECT terms_version FROM entries WHERE id = $1`, e.ID).Scan(&termsVersion); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Entry{}, ErrNotFound
		}
		return Entry{}, err
	}
	list[0].TermsVersion = &termsVersion
	return list[0], nil
}

func (s *Store) listDetails(ctx context.Context, list []Entry) ([]Entry, error) {
	list = s.showAll(list)
	if err := s.reviewFields(ctx, list); err != nil {
		return nil, err
	}
	var covers, authors []uuid.UUID
	for i, e := range list {
		if !e.BodyOmitted {
			list[i].ImportedHTMLCount = ImportedHTMLCount(e.Body)
		}
		if e.CoverMediaID != nil {
			covers = append(covers, *e.CoverMediaID)
		}
		if e.Live != nil && e.Live.CoverMediaID != nil {
			covers = append(covers, *e.Live.CoverMediaID)
		}
		if e.AuthorID != nil {
			authors = append(authors, *e.AuthorID)
		}
	}
	coverByID := map[uuid.UUID]*Cover{}
	if len(covers) > 0 {
		rows, err := s.pool.Query(ctx, `SELECT id, storage_key, mime, width, height, alt FROM media WHERE id = ANY($1)`, covers)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var c Cover
			var key string
			if err := rows.Scan(&c.ID, &key, &c.MIME, &c.Width, &c.Height, &c.Alt); err != nil {
				return nil, err
			}
			c.URL = "/media/" + key
			coverByID[c.ID] = &c
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	authorByID := map[uuid.UUID]*Author{}
	if len(authors) > 0 {
		rows, err := s.pool.Query(ctx, `SELECT u.id, CASE WHEN u.display_name <> '' THEN u.display_name ELSE u.name END, m.storage_key
			FROM users u LEFT JOIN media m ON m.id = u.avatar_media_id WHERE u.id = ANY($1)`, authors)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var a Author
			var key *string
			if err := rows.Scan(&a.ID, &a.Name, &key); err != nil {
				return nil, err
			}
			if key != nil {
				url := "/media/" + *key
				a.AvatarURL = &url
			}
			authorByID[a.ID] = &a
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	for i, e := range list {
		if e.CoverMediaID != nil {
			list[i].Cover = coverByID[*e.CoverMediaID]
		}
		if e.Live != nil && e.Live.CoverMediaID != nil {
			list[i].Live.Cover = coverByID[*e.Live.CoverMediaID]
		}
		if e.AuthorID != nil {
			list[i].Author = authorByID[*e.AuthorID]
		}
	}
	return list, nil
}
