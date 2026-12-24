package terms

import "context"

// PublishedCount returns the number of published entries with pages in the
// term's archive, counted as ListPublic and Translations count them.
func (s *Store) PublishedCount(ctx context.Context, term Term) (int64, error) {
	var n int64
	err := s.pool.QueryRow(ctx, `SELECT count(e.id)::bigint
		FROM entry_terms et
		JOIN entries e ON e.id = et.entry_id AND e.status = 'published' AND e.lang = $2
			AND e.type = ANY($3::text[])
		WHERE et.term_id = $1`, term.ID, term.Lang, s.model.PageTypeKeys()).Scan(&n)
	return n, err
}
