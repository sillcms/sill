package content

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/auth"
	"gocms/api/internal/db"
	"gocms/api/internal/model"
	"gocms/api/internal/redirects"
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
// and the entry fields are then empty. Title, UpdatedAt and Translator include
// a published entry's unpublished working draft. AuthorID is not serialized;
// callers use it to apply entry authorization.
type TranslationProgress struct {
	Lang     string     `json:"lang"`
	Name     string     `json:"name"`
	EntryID  *uuid.UUID `json:"entry_id,omitempty"`
	AuthorID *uuid.UUID `json:"-"`
	// Type is the entry's stored type; a working draft can hold another one.
	Type              string     `json:"type,omitempty"`
	Title             string     `json:"title,omitempty"`
	Status            string     `json:"status,omitempty"`
	TranslationStatus string     `json:"translation_status"`
	SourceChanged     bool       `json:"source_changed"`
	UpdatedAt         *time.Time `json:"updated_at,omitempty"`
	// Translator is the user who last edited the working draft, else the user
	// who made the entry's latest recorded content change, else its author.
	Translator *Author `json:"translator,omitempty"`
	// SourceChangedAt and SourceChangedBy record the latest source change that
	// flagged this entry, and are set only when SourceChanged. SourceChangedBy
	// is nil when that change had no user.
	SourceChangedAt *time.Time `json:"source_changed_at,omitempty"`
	SourceChangedBy *Author    `json:"source_changed_by,omitempty"`
	// UntranslatedFields lists the translatable custom fields that are empty
	// here while the default-language entry has a value.
	UntranslatedFields []string `json:"untranslated_fields,omitempty"`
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
	rows, err := s.pool.Query(ctx, `SELECT g.grp, l.code, l.name, e.id, e.author_id, COALESCE(d.title, e.title), e.status,
			e.translation_status, COALESCE(e.source_changed, false), GREATEST(e.updated_at, d.updated_at),
			tu.id, CASE WHEN tu.display_name <> '' THEN tu.display_name ELSE tu.name END,
			CASE WHEN e.source_changed THEN e.source_changed_at END,
			su.id, CASE WHEN su.display_name <> '' THEN su.display_name ELSE su.name END,
			l.is_default, COALESCE(e.type, ''), COALESCE(d.type, e.type, ''), COALESCE(d.fields, e.fields)
		FROM unnest($1::uuid[]) AS g(grp)
		CROSS JOIN languages l
		LEFT JOIN entries e ON e.translation_group = g.grp AND e.lang = l.code
		LEFT JOIN entry_drafts d ON d.entry_id = e.id
		LEFT JOIN LATERAL (SELECT r.author_id FROM entry_revisions r WHERE r.entry_id = e.id
			ORDER BY r.created_at DESC, r.id DESC LIMIT 1) lr ON true
		LEFT JOIN users tu ON tu.id = COALESCE(d.updated_by, lr.author_id, e.author_id)
		LEFT JOIN users su ON su.id = e.source_changed_by AND e.source_changed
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
	sources := map[uuid.UUID]model.Values{}
	for rows.Next() {
		var group uuid.UUID
		var isDefault bool
		var typ string
		var fields json.RawMessage
		var item TranslationProgress
		var title, status, translationStatus, translatorName, changerName *string
		var translatorID, changerID *uuid.UUID
		if err := rows.Scan(&group, &item.Lang, &item.Name, &item.EntryID, &item.AuthorID, &title, &status,
			&translationStatus, &item.SourceChanged, &item.UpdatedAt, &translatorID, &translatorName,
			&item.SourceChangedAt, &changerID, &changerName, &isDefault, &item.Type, &typ, &fields); err != nil {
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
		if item.EntryID != nil {
			values, err := model.ParseValues(fields)
			if err != nil {
				return nil, err
			}
			t, _ := s.model.Type(typ)
			// The default language comes first in each group.
			if isDefault {
				sources[group] = t.Visible(values)
			} else {
				item.UntranslatedFields = untranslatedFields(t, sources[group], t.Visible(values))
			}
		}
		out[group] = append(out[group], item)
	}
	return out, rows.Err()
}

func untranslatedFields(t model.TypeDef, source, translation model.Values) []string {
	var keys []string
	for _, f := range t.Fields {
		if f.Translatable && source.Has(f.Key) && !translation.Has(f.Key) {
			keys = append(keys, f.Key)
		}
	}
	return keys
}

// errChangesContent sends a save that changes more than the translation status
// to the ordinary path.
var errChangesContent = errors.New("the save changes more than the translation status")

// saveTranslationStatusTx stores in's translation status on the locked entry
// before, or returns errChangesContent when in would change any other field. The
// status is work tracking that never reaches the public site, so the entry's
// schedule and approval stand and editor may still decide its review.
func (s *Store) saveTranslationStatusTx(ctx context.Context, tx pgx.Tx, before Entry, in Input, editor *auth.User, opts SaveOptions) (Entry, error) {
	d, hasDraft, err := draftTx(ctx, tx, before.ID, "FOR UPDATE")
	if err != nil {
		return Entry{}, err
	}
	working := before
	if hasDraft {
		working = overlay(before, d)
	}
	in.fill(working)
	if (in.AuthorID != nil && !sameID(in.AuthorID, before.AuthorID)) ||
		(in.PublishAt != nil && (before.PublishAt == nil || !in.PublishAt.Equal(*before.PublishAt))) ||
		(in.TranslationGroup != nil && *in.TranslationGroup != before.TranslationGroup) ||
		!jsonEqual(in.Body, working.Body) || !jsonEqual(in.SEO, working.SEO) || s.changesFields(in, working) {
		return Entry{}, errChangesContent
	}
	in.Body, in.SEO, in.fields = working.Body, working.SEO, working.fields
	if !sameContent(in, entryInput(working)) {
		return Entry{}, errChangesContent
	}
	if editor != nil && !auth.CanEditEntry(editor, before.AuthorID, before.Status) {
		return Entry{}, ErrForbidden
	}
	if opts.IfVersion != 0 && opts.IfVersion != before.Version {
		return Entry{}, StaleVersionError{Current: before.Version}
	}
	if in.TranslationStatus == TranslationDone {
		if err := recordSourceRevisionTx(ctx, tx, before.ID); err != nil {
			return Entry{}, err
		}
	}
	if err := recordUpdaterTx(ctx, tx, before.ID, editor, in.revisionNote(opts.Autosave)); err != nil {
		return Entry{}, err
	}
	e, err := ScanEntry(tx.QueryRow(ctx, `UPDATE entries SET translation_status = $2,
			source_changed = CASE WHEN $2 = 'done' THEN false ELSE source_changed END, version = version + 1
		WHERE id = $1 RETURNING `+EntryCols, before.ID, in.TranslationStatus))
	if err != nil {
		return Entry{}, err
	}
	if err := keepScheduleTx(ctx, tx, before.ID); err != nil {
		return Entry{}, err
	}
	if err := publishEntryChangedTx(ctx, tx, e, editor); err != nil {
		return Entry{}, err
	}
	if hasDraft {
		return overlay(e, d), nil
	}
	return e, nil
}

// MarkTranslationUpToDate clears a translation's source_changed flag without
// changing its translation_status, and records the source as it is now. An
// entry whose flag is already clear is returned unchanged. It returns ErrNotFound when the entry does not exist,
// ErrForbidden when u may not edit it, and a ValidationError when the entry is
// in the default language, since that makes it the group's source.
func (s *Store) MarkTranslationUpToDate(ctx context.Context, id uuid.UUID, u *auth.User) (Entry, error) {
	e, err := db.InTx(ctx, s.pool, func(tx pgx.Tx) (Entry, error) {
		// Language changes take this lock too, so the default language cannot
		// move between the check below and the update.
		if err := redirects.LockAddressesTx(ctx, tx); err != nil {
			return Entry{}, err
		}
		// The handler authorises on an earlier read that a concurrent publish
		// or reassignment can make stale, so the locked row decides.
		e, err := ScanEntry(tx.QueryRow(ctx, `SELECT `+EntryCols+` FROM entries WHERE id = $1 FOR UPDATE`, id))
		if err != nil {
			return Entry{}, err
		}
		if !auth.CanEditEntry(u, e.AuthorID, e.Status) {
			return Entry{}, ErrForbidden
		}
		var source bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM languages WHERE code = $1 AND is_default)`, e.Lang).Scan(&source); err != nil {
			return Entry{}, err
		}
		if source {
			return Entry{}, ValidationError{Msg: "the entry is in the default language, so it is a source, not a translation", Field: "lang"}
		}
		if err := recordSourceRevisionTx(ctx, tx, id); err != nil {
			return Entry{}, err
		}
		if !e.SourceChanged {
			return e, nil
		}
		// source_changed is never rendered on the public site, so no deploy is queued.
		e, err = ScanEntry(tx.QueryRow(ctx, `UPDATE entries SET source_changed = false,
				source_changed_at = NULL, source_changed_by = NULL, version = version + 1
			WHERE id = $1 RETURNING `+EntryCols, id))
		if err != nil {
			return Entry{}, err
		}
		return e, keepScheduleTx(ctx, tx, id)
	})
	return s.show(e), err
}

// lockTranslationsTx locks the entries in ids and every translation of them by
// id. A change to a source flags its translations, so a write that may make one
// takes them all first.
func lockTranslationsTx(ctx context.Context, tx pgx.Tx, ids ...uuid.UUID) error {
	_, err := tx.Exec(ctx, `SELECT 1 FROM entries WHERE translation_group IN (SELECT translation_group FROM entries WHERE id = ANY($1))
		ORDER BY id FOR NO KEY UPDATE`, ids)
	return err
}

// lockGroupsTx is lockTranslationsTx for the groups new entries join.
func lockGroupsTx(ctx context.Context, tx pgx.Tx, groups ...uuid.UUID) error {
	_, err := tx.Exec(ctx, `SELECT 1 FROM entries WHERE translation_group = ANY($1) ORDER BY id FOR NO KEY UPDATE`, groups)
	return err
}

// lockWithTranslationsTx is lockTranslationsTx for one entry, which it returns
// as it is once locked.
func lockWithTranslationsTx(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Entry, error) {
	if err := lockTranslationsTx(ctx, tx, id); err != nil {
		return Entry{}, err
	}
	return ScanEntry(tx.QueryRow(ctx, `SELECT `+EntryCols+` FROM entries WHERE id = $1 FOR UPDATE`, id))
}

// markTranslationsOutdatedTx flags the translations of before, which the caller
// locked with it. One added since has the highest id, so its lock is in order too.
func markTranslationsOutdatedTx(ctx context.Context, tx pgx.Tx, before Entry, editor *auth.User) error {
	var source bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM languages WHERE code = $1 AND is_default)`, before.Lang).Scan(&source); err != nil {
		return err
	}
	if !source {
		return nil
	}
	var editorID *uuid.UUID
	if editor != nil {
		editorID = &editor.ID
	}
	rows, err := tx.Query(ctx, `UPDATE entries SET source_changed = true, source_changed_at = now(), source_changed_by = $3,
			version = version + 1
		WHERE translation_group = $1 AND id <> $2 RETURNING id`, before.TranslationGroup, before.ID, editorID)
	if err != nil {
		return err
	}
	flagged, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil || len(flagged) == 0 {
		return err
	}
	return keepScheduleTx(ctx, tx, flagged...)
}
