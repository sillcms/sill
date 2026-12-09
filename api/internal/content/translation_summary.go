package content

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// LanguageProgress counts one language's entries by translation status.
// Total is the number of translation groups with an entry that is not in the
// trash, so NotStarted is the groups this language has no entry in.
type LanguageProgress struct {
	Lang          string `json:"lang"`
	Total         int    `json:"total"`
	NotStarted    int    `json:"not_started"`
	InProgress    int    `json:"in_progress"`
	NeedsReview   int    `json:"needs_review"`
	Done          int    `json:"done"`
	SourceChanged int    `json:"source_changed"`
}

// TranslationSummary returns every language's progress, inactive languages
// included, default first. Trashed entries are not counted. It deliberately
// spans languages, since progress is measured against all translation groups.
func (s *Store) TranslationSummary(ctx context.Context) ([]LanguageProgress, error) {
	rows, err := s.pool.Query(ctx, `SELECT l.code,
			(SELECT count(DISTINCT translation_group) FROM entries WHERE status <> 'trash'),
			count(e.id),
			count(*) FILTER (WHERE e.translation_status = 'in_progress'),
			count(*) FILTER (WHERE e.translation_status = 'needs_review'),
			count(*) FILTER (WHERE e.translation_status = 'done'),
			count(*) FILTER (WHERE e.source_changed)
		FROM languages l
		LEFT JOIN entries e ON e.lang = l.code AND e.status <> 'trash'
		GROUP BY l.code, l.is_default
		ORDER BY l.is_default DESC, l.code`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (LanguageProgress, error) {
		var p LanguageProgress
		var entries int
		err := row.Scan(&p.Lang, &p.Total, &entries, &p.InProgress, &p.NeedsReview, &p.Done, &p.SourceChanged)
		p.NotStarted = p.Total - entries
		return p, err
	})
}
