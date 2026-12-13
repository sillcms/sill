package content

import (
	"context"

	"github.com/google/uuid"
)

// OverviewFilter narrows the translation overview. Missing is a language code:
// only groups with no entry outside the trash in that language. SourceChanged
// keeps only groups with, or without, a translation whose source changed.
type OverviewFilter struct {
	Type          string
	Missing       string
	SourceChanged *bool
	Limit         int
	Offset        int
}

// TranslationGroupOverview is one translation group with every active
// language's state, default language first. Type is the default-language
// entry's type, or the oldest entry's when there is none.
type TranslationGroupOverview struct {
	TranslationGroup uuid.UUID             `json:"translation_group"`
	Type             string                `json:"type"`
	Languages        []TranslationProgress `json:"languages"`
}

// TranslationOverview returns translation groups with an entry outside the
// trash, most recently edited first (working drafts included), each with its languages' states. Limit
// defaults to 50 and is clamped to 100. It deliberately spans languages, and
// returns a ValidationError for an unknown type or a missing language that is
// not active.
func (s *Store) TranslationOverview(ctx context.Context, f OverviewFilter) ([]TranslationGroupOverview, error) {
	if f.Type != "" && f.Type != "post" && f.Type != "page" {
		return nil, ValidationError{Msg: "type must be post or page", Field: "type"}
	}
	if f.Missing != "" {
		var active bool
		if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM languages WHERE code = $1 AND active)`, f.Missing).Scan(&active); err != nil {
			return nil, err
		}
		if !active {
			return nil, ValidationError{Msg: "missing must be an active language", Field: "missing"}
		}
	}
	if f.Limit <= 0 {
		f.Limit = 50
	}
	f.Limit = min(f.Limit, 100)
	f.Offset = max(f.Offset, 0)
	rows, err := s.pool.Query(ctx, `SELECT e.translation_group,
			(array_agg(e.type ORDER BY l.is_default IS TRUE DESC, e.created_at, e.id))[1]
		FROM entries e
		LEFT JOIN languages l ON l.code = e.lang
		LEFT JOIN entry_drafts d ON d.entry_id = e.id
		WHERE e.status <> 'trash'
		GROUP BY e.translation_group
		HAVING ($1 = '' OR bool_or(e.type = $1))
		   AND ($2 = '' OR NOT bool_or(e.lang = $2))
		   AND ($3::boolean IS NULL OR bool_or(e.source_changed) = $3)
		ORDER BY max(GREATEST(e.updated_at, d.updated_at)) DESC, e.translation_group
		LIMIT $4 OFFSET $5`, f.Type, f.Missing, f.SourceChanged, f.Limit, f.Offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TranslationGroupOverview{}
	var groups []uuid.UUID
	for rows.Next() {
		var g TranslationGroupOverview
		if err := rows.Scan(&g.TranslationGroup, &g.Type); err != nil {
			return nil, err
		}
		out = append(out, g)
		groups = append(groups, g.TranslationGroup)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(groups) == 0 {
		return out, nil
	}
	states, err := s.translationStates(ctx, groups)
	if err != nil {
		return nil, err
	}
	for i := range out {
		out[i].Languages = states[out[i].TranslationGroup]
	}
	return out, nil
}
