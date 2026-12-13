package content

import "context"

// PublishedCounts returns how many entries of a type are published in each
// language. It spans languages on purpose: list pages use it to tell which
// languages have the same page number. With fb, each language also counts the
// default language's entries it lacks, as ListPublishedKeyset lists them.
func (s *Store) PublishedCounts(ctx context.Context, typ string, fb Fallback) (map[string]int64, error) {
	query, args := `SELECT lang, count(*) FROM entries
		WHERE status = 'published' AND ($1 = '' OR type = $1)
		GROUP BY lang`, []any{typ}
	if fb.Lang != "" && len(fb.Types) > 0 {
		query = `SELECT l.code, count(*) FROM languages l
			JOIN entries e ON e.status = 'published' AND ($1 = '' OR e.type = $1)
			AND (e.lang = l.code OR (l.code <> $2 AND e.lang = $2 AND e.type = ANY($3::text[]) AND NOT EXISTS (
				SELECT 1 FROM entries t
				WHERE t.translation_group = e.translation_group AND t.lang = l.code AND t.status = 'published')))
			GROUP BY l.code`
		args = append(args, fb.Lang, fb.Types)
	}
	rows, err := s.pool.Query(ctx, query, args...)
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
