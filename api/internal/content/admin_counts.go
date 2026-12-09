package content

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// TypeCounts counts one language's pages and posts, trash left out.
type TypeCounts struct {
	Lang  string `json:"lang"`
	Pages int64  `json:"pages"`
	Posts int64  `json:"posts"`
}

// AdminLanguage returns lang when it names a known language, or the default
// language when lang is empty.
func (s *Store) AdminLanguage(ctx context.Context, lang string) (string, error) {
	var code string
	err := s.pool.QueryRow(ctx, `SELECT code FROM languages
		WHERE ($1 = '' AND is_default) OR code = $1`, lang).Scan(&code)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ValidationError{Msg: "unknown lang", Field: "lang"}
	}
	return code, err
}

// CountByType counts pages and posts in lang, or in the default language when
// lang is empty. A non-nil authorID counts only that author's entries.
func (s *Store) CountByType(ctx context.Context, lang string, authorID *uuid.UUID) (TypeCounts, error) {
	code, err := s.AdminLanguage(ctx, lang)
	if err != nil {
		return TypeCounts{}, err
	}
	out := TypeCounts{Lang: code}
	err = s.pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE type = 'page'), count(*) FILTER (WHERE type = 'post')
		FROM entries WHERE lang = $1 AND status <> 'trash' AND ($2::uuid IS NULL OR author_id = $2)`,
		code, authorID).Scan(&out.Pages, &out.Posts)
	return out, err
}
