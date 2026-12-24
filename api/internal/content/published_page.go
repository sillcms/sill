package content

import (
	"context"

	"github.com/jackc/pgx/v5"

	"gocms/api/internal/db"
)

// PublishedCounts returns how many entries of a type are published in each
// active language. It spans languages on purpose: list pages use it to tell
// which languages have the same page number. With fb, each language also counts
// the default language's entries it lacks, as ListPublishedKeyset lists them. A
// read past ListTimeout is db.ErrTimeout.
func (s *Store) PublishedCounts(ctx context.Context, typ string, fb Fallback) (map[string]int64, error) {
	if typ != "" {
		if _, ok := s.model.Type(typ); !ok {
			return map[string]int64{}, nil
		}
	}
	query, args := `SELECT lang, count(*) FROM entries
		WHERE status = 'published' AND (type = $1 OR ($1 = '' AND type = ANY($2::text[])))
			AND lang IN (SELECT code FROM languages WHERE active)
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
				WHERE l.active
			)
			SELECT code, n FROM shown WHERE n > 0`
		args = append(args, fb.Lang, fb.Types)
	}
	return db.ReadWithin(ctx, s.pool, ListTimeout, func(rows pgx.Rows, err error) (map[string]int64, error) {
		if err != nil {
			return nil, err
		}
		out := map[string]int64{}
		var lang string
		var n int64
		_, err = pgx.ForEachRow(rows, []any{&lang, &n}, func() error {
			out[lang] = n
			return nil
		})
		return out, err
	}, query, args...)
}
