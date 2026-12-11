package media

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"gocms/api/internal/content"
)

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

func checkQuery(q string) error {
	switch {
	case utf8.RuneCountInString(q) > content.MaxListQuery:
		return ValidationError{Msg: fmt.Sprintf("q must be at most %d characters", content.MaxListQuery), Field: "q"}
	case !utf8.ValidString(q) || strings.ContainsRune(q, 0):
		return ValidationError{Msg: "q must be valid text", Field: "q"}
	}
	return nil
}

// Search returns live media whose filename, or alt text or caption in lang,
// contains q case-insensitively, with % and _ taken literally. Empty lang
// means the default language. A q longer than content.MaxListQuery characters,
// or one that is not valid UTF-8 or holds NUL, is a ValidationError.
func (s *Store) Search(ctx context.Context, q, lang string, limit, offset int) ([]Item, error) {
	if err := checkQuery(q); err != nil {
		return nil, err
	}
	lang, isDefault, err := s.language(ctx, lang)
	if err != nil {
		return nil, err
	}
	pattern := "%" + likeEscaper.Replace(q) + "%"
	rows, err := s.pool.Query(ctx, `SELECT m.id,m.storage_key,m.filename,m.mime,m.size,m.width,m.height,
		COALESCE(mt.alt,m.alt),COALESCE(mt.caption,m.caption),m.sha256,m.uploaded_by,m.created_at,m.folder_id,m.focal_x,m.focal_y
		FROM media m LEFT JOIN media_translations mt ON mt.media_id=m.id AND mt.lang=$3 AND NOT $4
		WHERE m.status='live' AND (m.filename ILIKE $5 OR COALESCE(mt.alt,m.alt) ILIKE $5 OR COALESCE(mt.caption,m.caption) ILIKE $5)
		ORDER BY m.created_at DESC,m.id DESC LIMIT $1 OFFSET $2`, limit, offset, lang, isDefault, pattern)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanRows(rows)
}
