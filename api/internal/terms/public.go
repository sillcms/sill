package terms

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/content"
	"gocms/api/internal/db"
	"gocms/api/internal/model"
)

// ListEntriesKeyset returns one page of published entries with pages assigned
// to a term, newest first, and whether another page follows it. A nil cursor
// starts at the newest entry, and offset skips that many entries from the start.
func (s *Store) ListEntriesKeyset(ctx context.Context, termID uuid.UUID, limit, offset int, cursor *content.PublishedCursor) ([]content.Entry, bool, error) {
	limit, offset = normalizePagination(limit, offset)
	var publishedAt any
	var id any
	if cursor != nil {
		publishedAt = cursor.PublishedAt
		id = cursor.ID
	}
	// The inner query skips ids alone, as in content.Store.ListPublishedKeyset.
	out, err := db.ReadWithin(ctx, s.pool, content.ListTimeout, content.CollectPublicEntries, `SELECT `+content.PublicEntryCols+` FROM entries
		WHERE id = ANY(ARRAY(SELECT e.id FROM terms t
			JOIN entry_terms et ON et.term_id = t.id
			JOIN entries e ON e.id = et.entry_id AND e.lang = t.lang
			WHERE t.id = $1 AND e.status = 'published' AND `+model.TermCounts("t.taxonomy", "e.type", "$6")+`
			AND e.type = ANY($5::text[])
			AND ($2::timestamptz IS NULL OR (e.published_at, e.id) < ($2::timestamptz, $3::uuid))
			ORDER BY e.published_at DESC, e.id DESC
			LIMIT $4 OFFSET $7))
		ORDER BY published_at DESC, id DESC`, termID, publishedAt, id, limit+1, s.model.PageTypeKeys(), s.model.TaxonomyTypes(), offset)
	if err != nil {
		return nil, false, err
	}
	more := len(out) > limit
	if more {
		out = out[:limit]
	}
	return out, more, nil
}

// PublicCursor is the position after one term in taxonomy/name order.
type PublicCursor struct {
	Taxonomy string
	Name     string
	ID       uuid.UUID
}

// HasPublicCursor reports whether cursor is the position of a term. A read
// past content.ListTimeout is db.ErrTimeout.
func (s *Store) HasPublicCursor(ctx context.Context, cursor PublicCursor) (bool, error) {
	if _, declared := s.model.Taxonomy(cursor.Taxonomy); !declared {
		return false, nil
	}
	return db.ReadWithin(ctx, s.pool, content.ListTimeout, func(rows pgx.Rows, err error) (bool, error) {
		if err != nil {
			return false, err
		}
		return pgx.CollectExactlyOneRow(rows, pgx.RowTo[bool])
	}, `SELECT EXISTS (SELECT 1 FROM terms WHERE id = $1 AND taxonomy = $2 AND name = $3)`,
		cursor.ID, cursor.Taxonomy, cursor.Name)
}

// ListPublicKeyset returns one page of terms in one language with counts of
// published entries with pages, ordered by taxonomy, name and id, and whether
// another page follows it.
func (s *Store) ListPublicKeyset(ctx context.Context, taxonomy, lang string, limit int, cursor *PublicCursor) ([]CountedTerm, bool, error) {
	if err := s.validateTaxonomyFilter(taxonomy); err != nil {
		return nil, false, err
	}
	limit, _ = normalizePagination(limit, 0)
	var taxonomyAfter, nameAfter any
	var idAfter any
	if cursor != nil {
		taxonomyAfter = cursor.Taxonomy
		nameAfter = cursor.Name
		idAfter = cursor.ID
	}
	out, err := db.ReadWithin(ctx, s.pool, content.ListTimeout, func(rows pgx.Rows, err error) ([]CountedTerm, error) {
		if err != nil {
			return nil, err
		}
		return pgx.CollectRows(rows, func(row pgx.CollectableRow) (CountedTerm, error) {
			var term CountedTerm
			err := row.Scan(&term.ID, &term.Taxonomy, &term.Lang, &term.Slug, &term.Name, &term.Description,
				&term.SEO, &term.TranslationGroup, &term.ParentID, &term.CreatedAt, &term.UpdatedAt, &term.Count)
			if !s.nested(term.Taxonomy) {
				term.ParentID = nil
			}
			return term, err
		})
	}, `SELECT `+tcols+`, count(e.id)::bigint
		FROM terms t
		LEFT JOIN entry_terms et ON et.term_id = t.id
		LEFT JOIN entries e ON e.id = et.entry_id AND e.status = 'published' AND e.lang = t.lang
			AND e.type = ANY($7::text[]) AND `+model.TermCounts("t.taxonomy", "e.type", "$8")+`
		WHERE t.lang = $1 AND ($2 = '' OR t.taxonomy = $2) AND t.taxonomy = ANY($9)
		AND ($3::text IS NULL OR (t.taxonomy, t.name, t.id) > ($3::text, $4::text, $5::uuid))
		GROUP BY t.id
		ORDER BY t.taxonomy, t.name, t.id
		LIMIT $6`, lang, taxonomy, taxonomyAfter, nameAfter, idAfter, limit+1, s.model.PageTypeKeys(),
		s.model.TaxonomyTypes(), s.TaxonomyKeys())
	if err != nil {
		return nil, false, err
	}
	more := len(out) > limit
	if more {
		out = out[:limit]
	}
	return out, more, nil
}

// SummariesForEntries returns compact assigned terms keyed by entry ID.
func (s *Store) SummariesForEntries(ctx context.Context, entryIDs []uuid.UUID) (map[uuid.UUID][]Summary, error) {
	out := make(map[uuid.UUID][]Summary, len(entryIDs))
	if len(entryIDs) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT et.entry_id, t.id, t.taxonomy, t.slug, t.name
		FROM terms t
		JOIN entry_terms et ON et.term_id = t.id
		JOIN entries e ON e.id = et.entry_id AND e.lang = t.lang
		WHERE et.entry_id = ANY($1::uuid[]) AND `+model.TermCounts("t.taxonomy", "e.type", "$2")+`
		ORDER BY t.taxonomy, t.name`, entryIDs, s.model.TaxonomyTypes())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var entryID uuid.UUID
		var summary Summary
		if err := rows.Scan(&entryID, &summary.ID, &summary.Taxonomy, &summary.Slug, &summary.Name); err != nil {
			return nil, err
		}
		out[entryID] = append(out[entryID], summary)
	}
	return out, rows.Err()
}

// Translation is the same term in another language.
type Translation struct {
	ID   uuid.UUID `json:"id"`
	Lang string    `json:"lang"`
	Slug string    `json:"slug"`
	// Count is the number of published entries with pages in the archive, as in ListPublic.
	Count int64 `json:"count"`
	// Robots is the translation's own seo.robots. With the taxonomy's noindex
	// default it decides whether archives offer it as an hreflang alternate.
	Robots string `json:"robots"`
}

// Translations returns the other terms of the same taxonomy in the term's
// translation group. It deliberately spans the active languages.
func (s *Store) Translations(ctx context.Context, term Term) ([]Translation, error) {
	return db.ReadWithin(ctx, s.pool, content.ListTimeout, func(rows pgx.Rows, err error) ([]Translation, error) {
		if err != nil {
			return nil, err
		}
		return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Translation, error) {
			var t Translation
			err := row.Scan(&t.ID, &t.Lang, &t.Slug, &t.Count, &t.Robots)
			return t, err
		})
	}, `SELECT t.id, t.lang, t.slug, count(e.id)::bigint,
			CASE WHEN jsonb_typeof(t.seo->'robots') = 'string' THEN t.seo->>'robots' ELSE '' END
		FROM terms t
		LEFT JOIN entry_terms et ON et.term_id = t.id
		LEFT JOIN entries e ON e.id = et.entry_id AND e.status = 'published' AND e.lang = t.lang
			AND e.type = ANY($4::text[]) AND `+model.TermCounts("t.taxonomy", "e.type", "$5")+`
		WHERE t.translation_group = $1 AND t.taxonomy = $2 AND t.id <> $3
			AND t.lang IN (SELECT code FROM languages WHERE active)
		GROUP BY t.id
		ORDER BY t.lang`, term.TranslationGroup, term.Taxonomy, term.ID, s.model.PageTypeKeys(), s.model.TaxonomyTypes())
}
