package content

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const (
	TranslationNotStarted  = "not_started"
	TranslationInProgress  = "in_progress"
	TranslationNeedsReview = "needs_review"
	TranslationDone        = "done"
)

var translationStatuses = map[string]bool{
	TranslationInProgress:  true,
	TranslationNeedsReview: true,
	TranslationDone:        true,
}

// ValidTranslationStatus reports whether status can be stored on an entry.
func ValidTranslationStatus(status string) bool {
	return translationStatuses[status]
}

func translationStatusOrDefault(status string) string {
	if status == "" {
		return TranslationInProgress
	}
	return status
}

// TranslationProgress is one site language's translation state within an
// entry's translation group. EntryID is nil when the language has no entry.
// AuthorID is not serialized; callers use it to apply entry authorization.
type TranslationProgress struct {
	Lang              string     `json:"lang"`
	EntryID           *uuid.UUID `json:"entry_id,omitempty"`
	AuthorID          *uuid.UUID `json:"-"`
	TranslationStatus string     `json:"translation_status"`
	SourceChanged     bool       `json:"source_changed"`
}

// TranslationStatuses returns every active site language's state in one
// translation group. It deliberately spans languages within that group.
func (s *Store) TranslationStatuses(ctx context.Context, group uuid.UUID) ([]TranslationProgress, error) {
	rows, err := s.pool.Query(ctx, `SELECT l.code, e.id, e.author_id, e.translation_status, COALESCE(e.source_changed, false)
		FROM languages l
		LEFT JOIN entries e ON e.translation_group = $1 AND e.lang = l.code
		WHERE l.active
		ORDER BY l.is_default DESC, l.code`, group)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TranslationProgress{}
	for rows.Next() {
		var item TranslationProgress
		var status *string
		if err := rows.Scan(&item.Lang, &item.EntryID, &item.AuthorID, &status, &item.SourceChanged); err != nil {
			return nil, err
		}
		if status == nil {
			item.TranslationStatus = TranslationNotStarted
			item.SourceChanged = false
		} else {
			item.TranslationStatus = *status
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func markTranslationsOutdatedTx(ctx context.Context, tx pgx.Tx, before Entry) error {
	var source bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM languages WHERE code = $1 AND is_default)`, before.Lang).Scan(&source); err != nil {
		return err
	}
	if !source {
		return nil
	}
	_, err := tx.Exec(ctx, `UPDATE entries SET source_changed = true, version = version + 1
		WHERE translation_group = $1 AND id <> $2 AND NOT source_changed`, before.TranslationGroup, before.ID)
	return err
}
