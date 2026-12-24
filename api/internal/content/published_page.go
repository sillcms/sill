package content

import "context"

// PublishedCounts returns how many entries of a type are published in each
// language. It spans languages on purpose: list pages use it to tell which
// languages have the same page number. With fb, each language also counts the
// default language's entries it lacks, as ListPublishedKeyset lists them.
func (s *Store) PublishedCounts(ctx context.Context, typ string, fb Fallback) (map[string]int64, error) {
	if typ != "" {
		if _, ok := s.model.Type(typ); !ok {
			return map[string]int64{}, nil
		}
	}
	query, args := `SELECT lang, count(*) FROM entries
		WHERE status = 'published' AND (type = $1 OR ($1 = '' AND type = ANY($2::text[])))
		GROUP BY lang`, []any{typ, s.model.TypeKeys()}
	if fb.Lang != "" && len(fb.Types) > 0 {
		// Own entries, plus every entry the default language lends, minus the lent
		// ones a language has itself. Looking for the missing translations language
		// by language takes many times longer.
		query = `WITH own AS (
				SELECT lang, count(*) AS n, count(*) FILTER (WHERE lang = $3 AND type = ANY($4::text[])) AS lent
				FROM entries
				WHERE status = 'published' AND (type = $1 OR ($1 = '' AND type = ANY($2::text[])))
				GROUP BY lang
			), translated AS (
				SELECT t.lang, count(*) AS n FROM entries e
				JOIN entries t ON t.translation_group = e.translation_group AND t.lang <> $3 AND t.status = 'published'
				WHERE e.status = 'published' AND e.lang = $3 AND e.type = ANY($4::text[])
				AND (e.type = $1 OR ($1 = '' AND e.type = ANY($2::text[])))
				GROUP BY t.lang
			), shown AS (
				SELECT l.code, coalesce(own.n, 0) + CASE WHEN l.code = $3 THEN 0
					ELSE coalesce((SELECT max(lent) FROM own), 0) - coalesce(translated.n, 0) END AS n
				FROM languages l LEFT JOIN own ON own.lang = l.code LEFT JOIN translated ON translated.lang = l.code
			)
			SELECT code, n FROM shown WHERE n > 0`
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
