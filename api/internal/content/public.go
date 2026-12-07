package content

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// PublishedCursor is the position after one published entry in newest-first order.
type PublishedCursor struct {
	PublishedAt time.Time
	ID          uuid.UUID
}

// ListPublishedKeyset returns one page of published entries in one language,
// newest first, and whether another page follows it. Empty typ includes posts
// and pages; a nil cursor starts at the newest entry.
func (s *Store) ListPublishedKeyset(ctx context.Context, lang, typ string, limit int, cursor *PublishedCursor) ([]Entry, bool, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 100 {
		limit = 100
	}
	var publishedAt any
	var id any
	if cursor != nil {
		publishedAt = cursor.PublishedAt
		id = cursor.ID
	}
	entries, err := collect(s.pool.Query(ctx, `SELECT `+cols+` FROM entries
		WHERE status = 'published' AND lang = $1 AND ($2 = '' OR type = $2)
		AND ($3::timestamptz IS NULL OR (published_at, id) < ($3::timestamptz, $4::uuid))
		ORDER BY published_at DESC, id DESC
		LIMIT $5`, lang, typ, publishedAt, id, limit+1))
	if err != nil {
		return nil, false, err
	}
	more := len(entries) > limit
	if more {
		entries = entries[:limit]
	}
	return entries, more, nil
}

// PublishedTranslations returns the other published language versions of each
// entry, keyed by the input entry's ID.
func (s *Store) PublishedTranslations(ctx context.Context, entries []Entry) (map[uuid.UUID][]Translation, error) {
	out := make(map[uuid.UUID][]Translation, len(entries))
	if len(entries) == 0 {
		return out, nil
	}
	groups := make([]uuid.UUID, 0, len(entries))
	seen := make(map[uuid.UUID]bool, len(entries))
	for _, entry := range entries {
		if !seen[entry.TranslationGroup] {
			seen[entry.TranslationGroup] = true
			groups = append(groups, entry.TranslationGroup)
		}
	}
	rows, err := s.pool.Query(ctx, `SELECT id, translation_group, lang, slug FROM entries
		WHERE status = 'published' AND translation_group = ANY($1::uuid[])
		  AND lang IN (SELECT code FROM languages WHERE active)
		ORDER BY lang`, groups)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type version struct {
		id    uuid.UUID
		group uuid.UUID
		Translation
	}
	byGroup := map[uuid.UUID][]version{}
	for rows.Next() {
		var v version
		if err := rows.Scan(&v.id, &v.group, &v.Lang, &v.Slug); err != nil {
			return nil, err
		}
		byGroup[v.group] = append(byGroup[v.group], v)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, entry := range entries {
		translations := []Translation{}
		for _, v := range byGroup[entry.TranslationGroup] {
			if v.id != entry.ID {
				translations = append(translations, v.Translation)
			}
		}
		out[entry.ID] = translations
	}
	return out, nil
}
