package content

import "context"

// ListPublishedPage returns one offset page of published entries, newest
// first. The id tie-break keeps pages stable when entries share a publish time.
func (s *Store) ListPublishedPage(ctx context.Context, lang, typ string, limit, offset int) ([]Entry, error) {
	return CollectEntries(s.pool.Query(ctx, `SELECT `+EntryCols+` FROM entries
		WHERE status = 'published' AND ($1 = '' OR lang = $1) AND ($2 = '' OR type = $2)
		ORDER BY published_at DESC, id DESC
		LIMIT $3 OFFSET $4`, lang, typ, limit, offset))
}

// PublishedCounts returns how many entries of a type are published in each
// language. It spans languages on purpose: list pages use it to tell which
// languages have the same page number.
func (s *Store) PublishedCounts(ctx context.Context, typ string) (map[string]int64, error) {
	rows, err := s.pool.Query(ctx, `SELECT lang, count(*) FROM entries
		WHERE status = 'published' AND ($1 = '' OR type = $1)
		GROUP BY lang`, typ)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var lang string
		var n int64
		if err := rows.Scan(&lang, &n); err != nil {
			return nil, err
		}
		out[lang] = n
	}
	return out, rows.Err()
}
