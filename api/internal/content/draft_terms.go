package content

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// TermsInDraftTx reports whether a change to the entry's terms goes to its
// working draft instead of entry_terms: the entry is published, and the site
// requires approval or the draft already holds a term set. A draft's term set
// keeps receiving changes after approval is turned off, so the admin never
// edits one set while showing another. Callers hold the entry row locked.
func TermsInDraftTx(ctx context.Context, tx pgx.Tx, entryID uuid.UUID, status string) (bool, error) {
	if status != "published" {
		return false, nil
	}
	var inDraft bool
	err := tx.QueryRow(ctx, `SELECT coalesce((SELECT require_approval FROM site_settings), false)
		OR coalesce((SELECT has_terms FROM entry_drafts WHERE entry_id = $1), false)`, entryID).Scan(&inDraft)
	return inDraft, err
}

// EditedTermIDsTx returns the term set the admin edits: the working draft's
// when inDraft and the draft holds one, otherwise the entry's live terms.
func EditedTermIDsTx(ctx context.Context, tx pgx.Tx, entryID uuid.UUID, inDraft bool) ([]uuid.UUID, error) {
	rows, err := tx.Query(ctx, `SELECT term_id FROM entry_draft_terms
		WHERE entry_id = $1 AND $2 AND EXISTS (SELECT 1 FROM entry_drafts WHERE entry_id = $1 AND has_terms)
		UNION ALL
		SELECT term_id FROM entry_terms
		WHERE entry_id = $1 AND NOT ($2 AND EXISTS (SELECT 1 FROM entry_drafts WHERE entry_id = $1 AND has_terms))`,
		entryID, inDraft)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

// EditedLangTx returns the language the terms of a change that goes to the
// working draft must use: the draft's when there is one, else liveLang. The
// draft's language is the one the entry takes when the draft is published.
func EditedLangTx(ctx context.Context, tx pgx.Tx, entryID uuid.UUID, liveLang string) (string, error) {
	var lang string
	err := tx.QueryRow(ctx, `SELECT coalesce((SELECT lang FROM entry_drafts WHERE entry_id = $1), $2)`, entryID, liveLang).Scan(&lang)
	return lang, err
}

// EditedTypeTx returns the content type that decides which terms of the entry
// the admin shows and takes: the working draft's when there is one, else the
// entry's.
func EditedTypeTx(ctx context.Context, tx pgx.Tx, entryID uuid.UUID) (string, error) {
	var typ string
	err := tx.QueryRow(ctx, `SELECT coalesce((SELECT type FROM entry_drafts WHERE entry_id = $1), type)
		FROM entries WHERE id = $1`, entryID).Scan(&typ)
	return typ, err
}

// SaveDraftTermsTx replaces the term set of the entry's working draft with
// termIDs, creating the draft from the live entry when there is none. It
// leaves entries.version alone, so open editors stay current; callers raise
// terms_version. A scheduled draft needs review again, as after a content
// save, so the scheduler does not publish terms its scheduler never saw.
// Callers hold the entry row locked and have validated termIDs.
func SaveDraftTermsTx(ctx context.Context, tx pgx.Tx, entryID uuid.UUID, termIDs []uuid.UUID, editorID *uuid.UUID) error {
	if _, err := tx.Exec(ctx, `INSERT INTO entry_drafts (entry_id, type, slug, lang, title, body, seo, cover_media_id, excerpt, comments_closed, fields, updated_by, has_terms)
		SELECT id, type, slug, lang, title, body, seo, cover_media_id, excerpt, comments_closed, fields, $2, true FROM entries WHERE id = $1
		ON CONFLICT (entry_id) DO UPDATE SET has_terms = true, updated_at = now(), updated_by = EXCLUDED.updated_by,
			needs_review = entry_drafts.publish_at IS NOT NULL,
			needs_review_reason = CASE WHEN entry_drafts.publish_at IS NULL THEN NULL
				WHEN coalesce((SELECT require_approval FROM site_settings), false) THEN $3
				ELSE 'the draft changed after it was scheduled' END`,
		entryID, editorID, ErrApprovalRequired.Error()); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM entry_draft_terms WHERE entry_id = $1`, entryID); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO entry_draft_terms (entry_id, term_id) SELECT $1, unnest($2::uuid[])`, entryID, termIDs)
	return err
}

// applyDraftTermsTx makes the working draft's term set, when it holds one, the
// entry's terms. It runs before the draft row is deleted, which cascades to
// entry_draft_terms, and leaves terms_version alone: the draft's term change
// raised it already, so an approval of the draft still counts.
func applyDraftTermsTx(ctx context.Context, tx pgx.Tx, entryID uuid.UUID) error {
	if _, err := tx.Exec(ctx, `DELETE FROM entry_terms et WHERE et.entry_id = $1
		AND EXISTS (SELECT 1 FROM entry_drafts WHERE entry_id = $1 AND has_terms)
		AND NOT EXISTS (SELECT 1 FROM entry_draft_terms dt WHERE dt.entry_id = $1 AND dt.term_id = et.term_id)`, entryID); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO entry_terms (entry_id, term_id)
		SELECT entry_id, term_id FROM entry_draft_terms WHERE entry_id = $1 ON CONFLICT DO NOTHING`, entryID)
	return err
}
