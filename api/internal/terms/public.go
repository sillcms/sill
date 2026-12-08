package terms

import (
	"context"

	"github.com/google/uuid"

	"gocms/api/internal/content"
)

// ListEntriesKeyset returns one page of published entries assigned to a term,
// newest first, and whether another page follows it.
func (s *Store) ListEntriesKeyset(ctx context.Context, termID uuid.UUID, limit int, cursor *content.PublishedCursor) ([]content.Entry, bool, error) {
	limit, _ = normalizePagination(limit, 0)
	var publishedAt any
	var id any
	if cursor != nil {
		publishedAt = cursor.PublishedAt
		id = cursor.ID
	}
	rows, err := s.pool.Query(ctx, `SELECT e.id, e.type, e.slug, e.lang, e.translation_group, e.author_id,
		e.status, e.title, e.body, e.seo, e.published_at, e.publish_at, e.created_at, e.updated_at, e.version
		FROM entries e
		JOIN entry_terms et ON et.entry_id = e.id
		JOIN terms t ON t.id = et.term_id AND t.lang = e.lang
		WHERE et.term_id = $1 AND e.status = 'published'
		AND ($2::timestamptz IS NULL OR (e.published_at, e.id) < ($2::timestamptz, $3::uuid))
		ORDER BY e.published_at DESC, e.id DESC
		LIMIT $4`, termID, publishedAt, id, limit+1)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	out := []content.Entry{}
	for rows.Next() {
		var e content.Entry
		if err := rows.Scan(&e.ID, &e.Type, &e.Slug, &e.Lang, &e.TranslationGroup, &e.AuthorID, &e.Status,
			&e.Title, &e.Body, &e.SEO, &e.PublishedAt, &e.PublishAt, &e.CreatedAt, &e.UpdatedAt, &e.Version); err != nil {
			return nil, false, err
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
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
		WHERE et.entry_id = ANY($1::uuid[])
		ORDER BY t.taxonomy, t.name`, entryIDs)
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
	// Count is the number of published entries in the archive, as in ListPublic.
	Count int64 `json:"count"`
}

// Translations returns the other terms of the same taxonomy in the term's
// translation group. It deliberately spans languages.
func (s *Store) Translations(ctx context.Context, term Term) ([]Translation, error) {
	rows, err := s.pool.Query(ctx, `SELECT t.id, t.lang, t.slug, count(e.id)::bigint
		FROM terms t
		LEFT JOIN entry_terms et ON et.term_id = t.id
		LEFT JOIN entries e ON e.id = et.entry_id AND e.status = 'published' AND e.lang = t.lang
		WHERE t.translation_group = $1 AND t.taxonomy = $2 AND t.id <> $3
		GROUP BY t.id
		ORDER BY t.lang`, term.TranslationGroup, term.Taxonomy, term.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Translation{}
	for rows.Next() {
		var t Translation
		if err := rows.Scan(&t.ID, &t.Lang, &t.Slug, &t.Count); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}
