package terms

import "context"

// SitemapArchivePages counts the term archives the sitemaps list, as
// web/src/lib/sitemap.ts picks them: terms in an active language with at least
// one published entry in that language, less noindex archives. A term's own
// robots string decides when it is set; otherwise its taxonomy's default
// (categoryNoindex or tagNoindex) does. It scans every term, so callers cache
// the result.
func (s *Store) SitemapArchivePages(ctx context.Context, categoryNoindex, tagNoindex bool) (int64, error) {
	var n int64
	err := s.pool.QueryRow(ctx, `SELECT count(*) FROM terms t
		JOIN languages l ON l.code = t.lang AND l.active
		WHERE EXISTS (SELECT 1 FROM entry_terms et
				JOIN entries e ON e.id = et.entry_id AND e.status = 'published' AND e.lang = t.lang
				WHERE et.term_id = t.id)
			AND NOT CASE
				WHEN jsonb_typeof(t.seo->'robots') = 'string' AND btrim(t.seo->>'robots', E' \t\n\r\f\v') <> ''
					THEN position('noindex' IN lower(t.seo->>'robots')) > 0
				WHEN t.taxonomy = 'category' THEN $1
				ELSE $2
			END`, categoryNoindex, tagNoindex).Scan(&n)
	return n, err
}
