package terms

import (
	"context"

	"github.com/jackc/pgx/v5"

	"gocms/api/internal/content"
	"gocms/api/internal/db"
	"gocms/api/internal/model"
)

// PublishedCount returns the number of published entries with pages in the
// term's archive, counted as ListPublic and Translations count them. A
// read past content.ListTimeout is db.ErrTimeout, as in every public list here.
func (s *Store) PublishedCount(ctx context.Context, term Term) (int64, error) {
	return db.ReadWithin(ctx, s.pool, content.ListTimeout, func(rows pgx.Rows, err error) (int64, error) {
		if err != nil {
			return 0, err
		}
		return pgx.CollectExactlyOneRow(rows, pgx.RowTo[int64])
	}, `SELECT count(e.id)::bigint
		FROM entry_terms et
		JOIN entries e ON e.id = et.entry_id AND e.status = 'published' AND e.lang = $2
			AND e.type = ANY($3::text[]) AND `+model.TermCounts("$4::text", "e.type", "$5")+`
		WHERE et.term_id = $1`, term.ID, term.Lang, s.model.PageTypeKeys(), term.Taxonomy, s.model.TaxonomyTypes())
}
