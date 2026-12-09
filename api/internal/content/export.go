package content

import (
	"context"

	"github.com/google/uuid"
)

// ExportPage returns up to limit entries (clamped to 1..100, default 50) in
// one language, or all languages when lang is "", ordered by id and starting
// after the id given; pass uuid.Nil for the first page. Paging by the
// immutable id keeps an export from skipping or repeating entries that are
// edited while it runs.
func (s *Store) ExportPage(ctx context.Context, lang string, after uuid.UUID, limit int) ([]Entry, error) {
	if err := s.checkListFilter(ctx, ListFilter{Lang: lang}); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 50
	}
	limit = min(limit, 100)
	list, err := CollectEntries(s.pool.Query(ctx, `SELECT `+EntryCols+` FROM entries
		WHERE ($1 = '' OR lang = $1) AND id > $2
		ORDER BY id LIMIT $3`, lang, after, limit))
	if err != nil {
		return nil, err
	}
	return s.draftFlags(ctx, list)
}
