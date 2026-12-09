package content

import (
	"context"
	"errors"
	"time"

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
// entry's translation group. EntryID is nil when the language has no entry,
// and the entry fields are then empty. AuthorID is not serialized; callers use
// it to apply entry authorization.
type TranslationProgress struct {
	Lang              string     `json:"lang"`
	Name              string     `json:"name"`
	EntryID           *uuid.UUID `json:"entry_id,omitempty"`
	AuthorID          *uuid.UUID `json:"-"`
	Title             string     `json:"title,omitempty"`
	Status            string     `json:"status,omitempty"`
	TranslationStatus string     `json:"translation_status"`
	SourceChanged     bool       `json:"source_changed"`
	UpdatedAt         *time.Time `json:"updated_at,omitempty"`
	// Translator is the user who made the entry's latest recorded content
	// change, or its author when no change was recorded.
	Translator *Author `json:"translator,omitempty"`
	// SourceChangedAt and SourceChangedBy describe the latest recorded change
	// to the group's default-language entry, and are set only when
	// SourceChanged. SourceChangedBy is nil for a change the scheduler made.
	SourceChangedAt *time.Time `json:"source_changed_at,omitempty"`
	SourceChangedBy *Author    `json:"source_changed_by,omitempty"`
}

// TranslationStatuses returns every active site language's state in one
// translation group. It deliberately spans languages within that group.
func (s *Store) TranslationStatuses(ctx context.Context, group uuid.UUID) ([]TranslationProgress, error) {
	byGroup, err := s.translationStates(ctx, []uuid.UUID{group})
	if err != nil {
		return nil, err
	}
	return byGroup[group], nil
}

// translationStates returns every active language's state for each group,
// default language first, in one query.
func (s *Store) translationStates(ctx context.Context, groups []uuid.UUID) (map[uuid.UUID][]TranslationProgress, error) {
	rows, err := s.pool.Query(ctx, `SELECT g.grp, l.code, l.name, e.id, e.author_id, e.title, e.status,
			e.translation_status, COALESCE(e.source_changed, false), e.updated_at,
			tu.id, CASE WHEN tu.display_name <> '' THEN tu.display_name ELSE tu.name END,
			sc.created_at, su.id, CASE WHEN su.display_name <> '' THEN su.display_name ELSE su.name END
		FROM unnest($1::uuid[]) AS g(grp)
		CROSS JOIN languages l
		LEFT JOIN entries e ON e.translation_group = g.grp AND e.lang = l.code
		LEFT JOIN LATERAL (SELECT r.author_id FROM entry_revisions r WHERE r.entry_id = e.id
			ORDER BY r.created_at DESC, r.id DESC LIMIT 1) lr ON true
		LEFT JOIN users tu ON tu.id = COALESCE(lr.author_id, e.author_id)
		LEFT JOIN LATERAL (SELECT r.author_id, r.created_at
			FROM entries se
			JOIN languages sl ON sl.code = se.lang AND sl.is_default
			JOIN entry_revisions r ON r.entry_id = se.id
			WHERE se.translation_group = g.grp AND e.source_changed
			ORDER BY r.created_at DESC, r.id DESC LIMIT 1) sc ON true
		LEFT JOIN users su ON su.id = sc.author_id
		WHERE l.active
		ORDER BY g.grp, l.is_default DESC, l.code`, groups)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[uuid.UUID][]TranslationProgress, len(groups))
	for _, g := range groups {
		out[g] = []TranslationProgress{}
	}
	for rows.Next() {
		var group uuid.UUID
		var item TranslationProgress
		var title, status, translationStatus, translatorName, changerName *string
		var translatorID, changerID *uuid.UUID
		if err := rows.Scan(&group, &item.Lang, &item.Name, &item.EntryID, &item.AuthorID, &title, &status,
			&translationStatus, &item.SourceChanged, &item.UpdatedAt, &translatorID, &translatorName,
			&item.SourceChangedAt, &changerID, &changerName); err != nil {
			return nil, err
		}
		if translationStatus == nil {
			item.TranslationStatus = TranslationNotStarted
		} else {
			item.TranslationStatus, item.Title, item.Status = *translationStatus, *title, *status
		}
		if translatorID != nil {
			item.Translator = &Author{ID: *translatorID, Name: *translatorName}
		}
		if changerID != nil {
			item.SourceChangedBy = &Author{ID: *changerID, Name: *changerName}
		}
		out[group] = append(out[group], item)
	}
	return out, rows.Err()
}

// MarkTranslationUpToDate clears an entry's source_changed flag without
// changing its translation_status. An entry whose flag is already clear is
// returned unchanged. It returns ErrNotFound when the entry does not exist.
func (s *Store) MarkTranslationUpToDate(ctx context.Context, id uuid.UUID) (Entry, error) {
	// source_changed is never rendered on the public site, so no deploy is queued.
	e, err := ScanEntry(s.pool.QueryRow(ctx, `UPDATE entries SET source_changed = false, version = version + 1
		WHERE id = $1 AND source_changed RETURNING `+EntryCols, id))
	if errors.Is(err, ErrNotFound) {
		return s.Get(ctx, id)
	}
	return e, err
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
		WHERE translation_group = $1 AND id <> $2`, before.TranslationGroup, before.ID)
	return err
}
