package content

import "context"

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
