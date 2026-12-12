package terms

import "context"

// SitemapArchivePages counts the term archives the sitemaps list: terms with
// at least one published entry in their own language. Archives marked noindex
// are still counted, which the site's sitemaps leave out.
func (s *Store) SitemapArchivePages(ctx context.Context) (int64, error) {
	var n int64
	err := s.pool.QueryRow(ctx, `SELECT count(*) FROM terms t
		WHERE EXISTS (SELECT 1 FROM entry_terms et
			JOIN entries e ON e.id = et.entry_id AND e.status = 'published' AND e.lang = t.lang
			WHERE et.term_id = t.id)`).Scan(&n)
	return n, err
}
