package content

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/auth"
	"gocms/api/internal/db"
	"gocms/api/internal/redirects"
)

// ErrNoDraft is returned when publishing or discarding a working draft that
// does not exist.
var ErrNoDraft = db.NotFound("the entry has no working draft")

// ErrNoScheduledChange is returned when cancelling a working draft that has no
// scheduled publication.
var ErrNoScheduledChange = db.NotFound("the entry has no scheduled change")

// errNotLive sends a save of an entry that is not published to the in-place path.
var errNotLive = errors.New("entry is not published")

type draft struct {
	in                Input
	updatedAt         time.Time
	id                uuid.UUID
	publishAt         *time.Time
	scheduledVersion  *int
	scheduledBy       *uuid.UUID
	needsReview       bool
	needsReviewReason *string
}

// GetForEdit returns an entry as the admin edits it: a published entry's
// working draft, when there is one, overlaid on the entry.
func (s *Store) GetForEdit(ctx context.Context, id uuid.UUID) (Entry, error) {
	e, err := db.InTx(ctx, s.pool, func(tx pgx.Tx) (Entry, error) {
		return getForEditTx(ctx, tx, id, "", "")
	})
	return s.show(e), err
}

// GetForEditTx is GetForEdit inside the caller's transaction, locking the
// entry and its working draft.
func (s *Store) GetForEditTx(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Entry, error) {
	e, err := getForEditTx(ctx, tx, id, "FOR UPDATE", "FOR UPDATE")
	return s.show(e), err
}

func getForEditTx(ctx context.Context, tx pgx.Tx, id uuid.UUID, entryLock, draftLock string) (Entry, error) {
	e, err := ScanEntry(tx.QueryRow(ctx, `SELECT `+EntryCols+` FROM entries WHERE id = $1 `+entryLock, id))
	if err != nil {
		return Entry{}, err
	}
	d, ok, err := draftTx(ctx, tx, id, draftLock)
	if err != nil || !ok {
		return e, err
	}
	return overlay(e, d), nil
}

const draftCols = `type, slug, lang, title, body, seo, cover_media_id, excerpt, comments_closed, updated_at, publish_at, scheduled_version, scheduled_by, needs_review, needs_review_reason, fields`

func draftTx(ctx context.Context, tx pgx.Tx, id uuid.UUID, lock string) (draft, bool, error) {
	return scanDraft(tx.QueryRow(ctx, `SELECT `+draftCols+` FROM entry_drafts WHERE entry_id = $1 `+lock, id))
}

func scanDraft(row pgx.Row) (draft, bool, error) {
	var d draft
	var excerpt string
	var commentsClosed bool
	d.in.CoverMediaID.Set = true
	d.in.Excerpt = &excerpt
	d.in.CommentsClosed = &commentsClosed
	err := row.Scan(&d.in.Type, &d.in.Slug, &d.in.Lang, &d.in.Title, &d.in.Body, &d.in.SEO, &d.in.CoverMediaID.ID, d.in.Excerpt, d.in.CommentsClosed,
		&d.updatedAt, &d.publishAt, &d.scheduledVersion, &d.scheduledBy, &d.needsReview, &d.needsReviewReason, &d.in.fields)
	if errors.Is(err, pgx.ErrNoRows) {
		return d, false, nil
	}
	return d, err == nil, err
}

func overlay(e Entry, d draft) Entry {
	e.Live = &EntryLive{
		Title:          e.Title,
		Slug:           e.Slug,
		Body:           e.Body,
		SEO:            e.SEO,
		CoverMediaID:   e.CoverMediaID,
		Excerpt:        e.Excerpt,
		CommentsClosed: e.CommentsClosed,
		typ:            e.Type,
		fields:         e.fields,
	}
	e.Type, e.Slug, e.Lang, e.Title, e.Body, e.SEO = d.in.Type, d.in.Slug, d.in.Lang, d.in.Title, d.in.Body, d.in.SEO
	e.CoverMediaID, e.Excerpt = d.in.CoverMediaID.ID, *d.in.Excerpt
	e.CommentsClosed = *d.in.CommentsClosed
	e.fields = d.in.fields
	e.HasDraft = true
	e.DraftUpdatedAt = &d.updatedAt
	e.DraftPublishAt = d.publishAt
	e.DraftNeedsReview = d.needsReview
	if d.needsReviewReason != nil {
		e.DraftNeedsReviewReason = *d.needsReviewReason
	}
	return e
}

// checkKept refuses a save that would change a field a save does not store,
// rather than dropping it: the translation group is fixed at create, and a
// published entry is rescheduled through its working draft, not edited in place.
func checkKept(before Entry, in Input) error {
	if in.TranslationGroup != nil && *in.TranslationGroup != before.TranslationGroup {
		return ValidationError{Msg: "translation_group cannot change after the entry is created", Field: "translation_group"}
	}
	if before.Status == "published" && in.PublishAt != nil && (before.PublishAt == nil || !in.PublishAt.Equal(*before.PublishAt)) {
		return ValidationError{Msg: "publish_at of a published entry cannot be saved; schedule its working draft with POST /entries/{id}/draft/schedule", Field: "publish_at"}
	}
	return nil
}

// saveDraft stores the edit of a published entry in its working draft and
// leaves the entries row, which the public site reads, as it was apart from
// its version. It returns errNotLive when the entry is not
// published. A save of the translation status alone is done here for any entry.
func (s *Store) saveDraft(ctx context.Context, id uuid.UUID, in Input, editor *auth.User, opts SaveOptions) (Entry, error) {
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) (Entry, error) {
		if err := redirects.LockAddressesTx(ctx, tx); err != nil {
			return Entry{}, err
		}
		before, err := ScanEntry(tx.QueryRow(ctx, `SELECT `+EntryCols+` FROM entries WHERE id = $1 FOR UPDATE`, id))
		if err != nil {
			return Entry{}, err
		}
		if in.TranslationStatus != "" {
			if e, err := s.saveTranslationStatusTx(ctx, tx, before, in, editor, opts); !errors.Is(err, errChangesContent) {
				return e, err
			}
		}
		if before.Status != "published" {
			return Entry{}, errNotLive
		}
		if err := CheckSaveTx(ctx, tx, id, editor); err != nil {
			return Entry{}, err
		}
		if opts.IfVersion != 0 && opts.IfVersion != before.Version {
			return Entry{}, StaleVersionError{Current: before.Version}
		}
		if err := checkKept(before, in); err != nil {
			return Entry{}, err
		}
		if err := s.checkReservedPathTx(ctx, tx, before, in); err != nil {
			return Entry{}, err
		}
		if err := checkReassign(before, in, editor); err != nil {
			return Entry{}, err
		}
		// The unique keys are only checked when the draft is published, so a
		// clash is reported now, while the editor is still on the page.
		var taken bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM entries WHERE id <> $1
			AND ((type = $2 AND lang = $3 AND slug = $4) OR (translation_group = $5 AND lang = $3)))`,
			id, in.Type, in.Lang, in.Slug, before.TranslationGroup).Scan(&taken); err != nil {
			return Entry{}, err
		}
		if taken {
			return Entry{}, ErrConflict
		}
		working := before
		if d, ok, err := draftTx(ctx, tx, id, "FOR UPDATE"); err != nil {
			return Entry{}, err
		} else if ok {
			working = overlay(before, d)
		}
		if movesTo(working, in) {
			if err := checkAddressFreeTx(ctx, tx, id, before.TranslationGroup, in, editor); err != nil {
				return Entry{}, err
			}
		}
		in.fill(working)
		if err := checkBodyLinkLengths(in.Body, before.Body, working.Body); err != nil {
			return Entry{}, err
		}
		if err := checkCover(ctx, tx, in.CoverMediaID.ID); err != nil {
			return Entry{}, err
		}
		if err := s.resolveFieldsTx(ctx, tx, &in, working.fieldsBase(in, editor)); err != nil {
			return Entry{}, err
		}
		// The author is not part of the draft: the public site does not show it.
		if in.AuthorID != nil && !sameID(before.AuthorID, in.AuthorID) {
			if _, err := tx.Exec(ctx, `UPDATE entries SET author_id = $2 WHERE id = $1`, id, *in.AuthorID); err != nil {
				return Entry{}, mapErr(err)
			}
		}
		if !opts.Autosave {
			if err := s.saveRevisionTx(ctx, tx, working, in, editor); err != nil {
				return Entry{}, err
			}
		}
		if err := recordChangeTx(ctx, tx, id, editor, in.revisionNote(opts.Autosave)); err != nil {
			return Entry{}, err
		}
		var editorID *uuid.UUID
		if editor != nil {
			editorID = &editor.ID
		}
		var d draft
		d.in = in
		if in.TranslationStatus != "" {
			if _, err := tx.Exec(ctx, `UPDATE entries SET translation_status = $2,
				source_changed = CASE WHEN $2 = 'done' THEN false ELSE source_changed END
				WHERE id = $1`, id, in.TranslationStatus); err != nil {
				return Entry{}, err
			}
		}
		if in.TranslationStatus == TranslationDone {
			if err := recordSourceRevisionTx(ctx, tx, id); err != nil {
				return Entry{}, err
			}
		}
		if err := tx.QueryRow(ctx, `INSERT INTO entry_drafts (entry_id, type, slug, lang, title, body, seo, updated_by, cover_media_id, excerpt, comments_closed, fields)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $13, $12)
			ON CONFLICT (entry_id) DO UPDATE SET type = EXCLUDED.type, slug = EXCLUDED.slug, lang = EXCLUDED.lang,
				title = EXCLUDED.title, body = EXCLUDED.body, seo = EXCLUDED.seo,
				cover_media_id = EXCLUDED.cover_media_id, excerpt = EXCLUDED.excerpt, comments_closed = EXCLUDED.comments_closed, fields = EXCLUDED.fields,
				updated_at = now(), updated_by = EXCLUDED.updated_by,
				needs_review = entry_drafts.publish_at IS NOT NULL,
				needs_review_reason = CASE WHEN entry_drafts.publish_at IS NULL THEN NULL
					WHEN coalesce((SELECT require_approval FROM site_settings), false) THEN $11
					ELSE 'the draft changed after it was scheduled' END
			RETURNING updated_at, draft_id, publish_at, scheduled_version, scheduled_by, needs_review, needs_review_reason`,
			id, in.Type, in.Slug, in.Lang, in.Title, in.Body, in.SEO, editorID, in.CoverMediaID.ID, *in.Excerpt,
			ErrApprovalRequired.Error(), in.fields, *in.CommentsClosed).Scan(
			&d.updatedAt, &d.id, &d.publishAt, &d.scheduledVersion, &d.scheduledBy, &d.needsReview, &d.needsReviewReason); err != nil {
			return Entry{}, mapErr(err)
		}
		// Terms are per language: a draft that changes language drops the
		// terms of its term set in the old one, as the entry would.
		if _, err := tx.Exec(ctx, `DELETE FROM entry_draft_terms dt USING terms t
			WHERE dt.entry_id = $1 AND t.id = dt.term_id AND t.lang <> $2`, id, in.Lang); err != nil {
			return Entry{}, err
		}
		// A draft without a term set that leaves the live language gets one,
		// holding the live terms in its language (normally none), so term
		// reads and writes never start from terms in the old language.
		if _, err := tx.Exec(ctx, `WITH d AS (
				UPDATE entry_drafts d SET has_terms = true FROM entries e
				WHERE d.entry_id = $1 AND e.id = d.entry_id AND NOT d.has_terms AND d.lang <> e.lang
				RETURNING d.entry_id, d.lang)
			INSERT INTO entry_draft_terms (entry_id, term_id)
			SELECT d.entry_id, et.term_id FROM d
			JOIN entry_terms et ON et.entry_id = d.entry_id
			JOIN terms t ON t.id = et.term_id AND t.lang = d.lang`, id); err != nil {
			return Entry{}, err
		}
		e, err := bumpVersionTx(ctx, tx, id)
		if err != nil {
			return Entry{}, err
		}
		if err := publishEntryChangedTx(ctx, tx, e, editor); err != nil {
			return Entry{}, err
		}
		e = overlay(e, d)
		e.DraftID = &d.id
		return e, nil
	})
}

// bumpVersionTx leaves updated_at alone: the public site shows it.
func bumpVersionTx(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Entry, error) {
	return ScanEntry(tx.QueryRow(ctx, `UPDATE entries SET version = version + 1 WHERE id = $1 RETURNING `+EntryCols, id))
}

// PublishDraft makes a published entry's working draft live. ifVersion must
// match the entry's version. A nil user is an internal caller and skips the
// permission check. While the site requires approval, a draft without an
// approval of its current version fails with ErrApprovalRequired.
func (s *Store) PublishDraft(ctx context.Context, id uuid.UUID, ifVersion int, u *auth.User) (Entry, error) {
	return s.publishDraft(ctx, id, ifVersion, u, false)
}

// PublishDraftOverridingApproval publishes the draft as PublishDraft does, but
// without a current approval when the site requires one, recording u on the
// entry's review as who overrode it before the draft is applied. Only an
// administrator may; others get ErrForbidden. The caller checks that u is at
// the admin in a browser session.
func (s *Store) PublishDraftOverridingApproval(ctx context.Context, id uuid.UUID, ifVersion int, u *auth.User) (Entry, error) {
	if u == nil || u.Role != auth.RoleAdministrator {
		return Entry{}, ErrForbidden
	}
	return s.publishDraft(ctx, id, ifVersion, u, true)
}

func (s *Store) publishDraft(ctx context.Context, id uuid.UUID, ifVersion int, u *auth.User, override bool) (Entry, error) {
	manageRedirects := u == nil || u.Has(auth.CapRedirectsManage)
	return s.write(ctx, id, u, false, mayPublish(u), manageRedirects, func(tx pgx.Tx) (Entry, error) {
		before, err := ScanEntry(tx.QueryRow(ctx, `SELECT `+EntryCols+` FROM entries WHERE id = $1`, id))
		if err != nil {
			return Entry{}, err
		}
		if ifVersion != before.Version {
			return Entry{}, StaleVersionError{Current: before.Version}
		}
		approved, err := approvalCurrentTx(ctx, tx, id)
		if err != nil {
			return Entry{}, err
		}
		if !approved && !override {
			return Entry{}, ErrApprovalRequired
		}
		if err := applyDraftTermsTx(ctx, tx, id); err != nil {
			return Entry{}, err
		}
		d, ok, err := takeDraftTx(ctx, tx, id)
		if err != nil {
			return Entry{}, err
		}
		if !ok {
			return Entry{}, ErrNoDraft
		}
		if !approved {
			if err := recordOverrideTx(ctx, tx, id, u); err != nil {
				return Entry{}, err
			}
		}
		// A language or another entry's schedule may have reserved the address
		// since the draft was saved.
		if err := s.checkReservedPathTx(ctx, tx, before, d.in); err != nil {
			return Entry{}, err
		}
		if movesTo(before, d.in) {
			if err := checkAddressFreeTx(ctx, tx, id, before.TranslationGroup, d.in, u); err != nil {
				return Entry{}, err
			}
		}
		if err := s.resolveFieldsTx(ctx, tx, &d.in, before.draftBase(d.in, u)); err != nil {
			return Entry{}, err
		}
		if err := s.saveRevisionTx(ctx, tx, before, d.in, u); err != nil {
			return Entry{}, err
		}
		e, err := s.applyTx(ctx, tx, id, d.in)
		if err != nil {
			return Entry{}, err
		}
		if err := recordChangeTx(ctx, tx, id, u, nil); err != nil {
			return Entry{}, err
		}
		return e, recordPublisherTx(ctx, tx, id, u)
	})
}

// DiscardDraft throws a published entry's working draft away. ifVersion must
// match the entry's version. A nil user is an internal caller and skips the
// permission check.
func (s *Store) DiscardDraft(ctx context.Context, id uuid.UUID, ifVersion int, u *auth.User) (Entry, error) {
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) (Entry, error) {
		before, err := ScanEntry(tx.QueryRow(ctx, `SELECT `+EntryCols+` FROM entries WHERE id = $1 FOR UPDATE`, id))
		if err != nil {
			return Entry{}, err
		}
		if err := CheckSaveTx(ctx, tx, id, u); err != nil {
			return Entry{}, err
		}
		_, ok, err := draftTx(ctx, tx, id, "FOR UPDATE")
		if err != nil {
			return Entry{}, err
		}
		if ifVersion != before.Version {
			return Entry{}, StaleVersionError{Current: before.Version}
		}
		if !ok {
			return Entry{}, ErrNoDraft
		}
		if _, err := tx.Exec(ctx, `DELETE FROM entry_drafts WHERE entry_id = $1`, id); err != nil {
			return Entry{}, err
		}
		e, err := bumpVersionTx(ctx, tx, id)
		if err != nil {
			return Entry{}, err
		}
		return s.show(e), publishEntryChangedTx(ctx, tx, e, u)
	})
}

// foldDraftTx moves a working draft into the entry, keeping the replaced
// content as a revision, and the draft too when the entry could not take all of
// it (applyFoldedTx). It is used when the entry stops being public, after
// which edits go to the entry directly. It is ErrAddressReserved when the draft
// moves the entry to an address that scheduled work of another entry takes.
func (s *Store) foldDraftTx(ctx context.Context, tx pgx.Tx, e Entry, editor *auth.User) (Entry, error) {
	d, ok, err := draftTx(ctx, tx, e.ID, "FOR UPDATE")
	if err != nil || !ok {
		return e, err
	}
	if movesTo(e, d.in) {
		if err := checkAddressFreeTx(ctx, tx, e.ID, e.TranslationGroup, d.in, editor); err != nil {
			return Entry{}, err
		}
	}
	folded, in, err := s.applyFoldedTx(ctx, tx, e, d.in, editor)
	if err != nil {
		return Entry{}, err
	}
	if _, _, err := takeDraftTx(ctx, tx, e.ID); err != nil {
		return Entry{}, err
	}
	if err := s.saveRevisionTx(ctx, tx, e, d.in, editor); err != nil {
		return Entry{}, err
	}
	if in.RevisionNote == nil {
		return folded, nil
	}
	return folded, s.saveRevisionTx(ctx, tx, overlay(e, d), in, editor)
}

func takeDraftTx(ctx context.Context, tx pgx.Tx, id uuid.UUID) (draft, bool, error) {
	return scanDraft(tx.QueryRow(ctx, `DELETE FROM entry_drafts WHERE entry_id = $1 RETURNING `+draftCols, id))
}

// draftBase is where publishing the working draft or pin in starts for e's
// custom fields: the values in holds already.
func (e Entry) draftBase(in Input, editor *auth.User) fieldsBase {
	return fieldsBase{id: e.ID, group: e.TranslationGroup, stored: in.fields, typ: in.Type, live: e.fields, liveType: e.Type, editor: editor}
}

func (s *Store) applyTx(ctx context.Context, tx pgx.Tx, id uuid.UUID, in Input) (Entry, error) {
	text, adminText := s.fieldsText(in.Type, in.fields)
	return ScanEntry(tx.QueryRow(ctx, `UPDATE entries SET type = $2, slug = $3, lang = $4, title = $5,
		body = $6, seo = $7, cover_media_id = $8, excerpt = $9, comments_closed = $13, fields = $10, fields_text = $11, fields_admin_text = $12,
		version = version + 1, updated_at = now()
		WHERE id = $1 RETURNING `+EntryCols,
		id, in.Type, in.Slug, in.Lang, in.Title, in.Body, in.SEO, in.CoverMediaID.ID, *in.Excerpt, in.fields, text, adminText, *in.CommentsClosed))
}

// draftFlags marks the entries in list that have a working draft.
func (s *Store) draftFlags(ctx context.Context, list []Entry) ([]Entry, error) {
	if len(list) == 0 {
		return list, nil
	}
	ids := make([]uuid.UUID, len(list))
	for i, e := range list {
		ids[i] = e.ID
	}
	rows, err := s.pool.Query(ctx, `SELECT entry_id, updated_at, publish_at, needs_review, needs_review_reason FROM entry_drafts WHERE entry_id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type flags struct {
		updatedAt         time.Time
		publishAt         *time.Time
		needsReview       bool
		needsReviewReason *string
	}
	byEntry := map[uuid.UUID]flags{}
	for rows.Next() {
		var id uuid.UUID
		var f flags
		if err := rows.Scan(&id, &f.updatedAt, &f.publishAt, &f.needsReview, &f.needsReviewReason); err != nil {
			return nil, err
		}
		byEntry[id] = f
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range list {
		if f, ok := byEntry[list[i].ID]; ok {
			list[i].HasDraft = true
			list[i].DraftUpdatedAt = &f.updatedAt
			list[i].DraftPublishAt = f.publishAt
			list[i].DraftNeedsReview = f.needsReview
			if f.needsReviewReason != nil {
				list[i].DraftNeedsReviewReason = *f.needsReviewReason
			}
		}
	}
	return list, nil
}
