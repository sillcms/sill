package content

import (
	"context"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/db"
)

// SearchMode picks how Searcher matches a query. Only SearchKeyword exists
// today; a semantic backend would add its own mode and fall back to keyword
// matching when it is not enabled.
type SearchMode string

// SearchKeyword matches against the stored full-text index (migration 00017).
const SearchKeyword SearchMode = "keyword"

// Search limits: a request without a limit gets SearchDefaultLimit results,
// and no request gets more than SearchMaxLimit.
const (
	SearchDefaultLimit = 20
	SearchMaxLimit     = 100
)

// ParseSearchMode returns the mode named by raw. An empty raw means
// SearchKeyword; any other unknown name is a ValidationError on "mode".
func ParseSearchMode(raw string) (SearchMode, error) {
	switch SearchMode(raw) {
	case "", SearchKeyword:
		return SearchKeyword, nil
	}
	return "", ValidationError{Msg: "mode must be keyword", Field: "mode"}
}

// ClampSearchLimit applies SearchDefaultLimit to a missing or non-positive
// limit and caps the rest at SearchMaxLimit.
func ClampSearchLimit(limit int) int {
	if limit <= 0 {
		return SearchDefaultLimit
	}
	return min(limit, SearchMaxLimit)
}

// SearchQuery is one internal entry search.
type SearchQuery struct {
	Query string
	// Lang limits results to one language; empty searches every language.
	Lang string
	Mode SearchMode
	// AuthorID limits results to one author's entries, for callers without
	// entries:edit_any. Nil searches every author.
	AuthorID *uuid.UUID
	Limit    int
}

// EntryHit is one entry matching an internal search, in any status but trash.
type EntryHit struct {
	ID      uuid.UUID `json:"id"`
	Title   string    `json:"title"`
	Lang    string    `json:"lang"`
	Status  string    `json:"status"`
	Snippet string    `json:"snippet"`
	Rank    float32   `json:"rank"`
}

// Searcher finds entries for an admin or agent caller. Store is the keyword
// implementation; an optional backend can satisfy it later. An implementation
// must apply SearchQuery.AuthorID itself: EntryHit carries no author, so the
// caller cannot drop other authors' drafts afterwards.
type Searcher interface {
	SearchEntries(ctx context.Context, q SearchQuery) ([]EntryHit, error)
}

var _ Searcher = (*Store)(nil)

// SearchEntries returns entries in any status but trash that match q.Query,
// best match first. Each row is matched with its own language's text-search
// configuration, so a search across languages stems each entry correctly.
func (s *Store) SearchEntries(ctx context.Context, q SearchQuery) ([]EntryHit, error) {
	// Keyword is the only mode, so a valid one needs no branch.
	if _, err := ParseSearchMode(string(q.Mode)); err != nil {
		return nil, err
	}
	query := strings.TrimSpace(q.Query)
	if query == "" {
		return nil, ValidationError{Msg: "query is required", Field: "query"}
	}
	hits, err := s.searchEntries(ctx, q.Lang, query, q.AuthorID, ClampSearchLimit(q.Limit))
	if db.SQLState(err) == "57014" && ctx.Err() == nil {
		return nil, ErrSearchTimeout
	}
	return hits, err
}

// adminSearch is the search vector of the entries row aliased e with the text
// of its admin-only fields. That text stays out of e.search, which the public
// search reads.
const adminSearch = `(CASE WHEN e.fields_admin_text = '' THEN e.search
	ELSE e.search || setweight(to_tsvector(entry_search_config(e.lang), e.fields_admin_text), 'C') END)`

func (s *Store) searchEntries(ctx context.Context, lang, query string, authorID *uuid.UUID, limit int) ([]EntryHit, error) {
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) ([]EntryHit, error) {
		if _, err := tx.Exec(ctx, `SELECT set_config('statement_timeout', $1, true)`, searchStatementTimeout); err != nil {
			return nil, err
		}
		// The headline re-parses the body, so it runs only on the limited rows.
		rows, err := tx.Query(ctx, `WITH hits AS (
				SELECT e.id, e.title, e.lang, e.status, e.body, e.fields_text, e.fields_admin_text, e.updated_at,
					websearch_to_tsquery(entry_search_config(e.lang), $2) AS query,
					ts_rank(`+adminSearch+`, websearch_to_tsquery(entry_search_config(e.lang), $2)) AS rank
				FROM entries e
				WHERE e.status <> 'trash'
				  AND ($1 = '' OR e.lang = $1)
				  AND ($3::uuid IS NULL OR e.author_id = $3)
				  AND `+adminSearch+` @@ websearch_to_tsquery(entry_search_config(e.lang), $2)
				ORDER BY rank DESC, e.updated_at DESC, e.id
				LIMIT $4
			)
			SELECT h.id, h.title, h.lang, h.status,
				ts_headline(entry_search_config(h.lang), entry_plain_text(h.body)
					|| CASE WHEN h.fields_text <> '' THEN ' ' || h.fields_text ELSE '' END
					|| CASE WHEN h.fields_admin_text <> '' THEN ' ' || h.fields_admin_text ELSE '' END, h.query,
					'StartSel="",StopSel="",MaxWords=25,MinWords=10,MaxFragments=1'),
				h.rank
			FROM hits h
			ORDER BY h.rank DESC, h.updated_at DESC, h.id`, lang, query, authorID, limit)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		out := []EntryHit{}
		for rows.Next() {
			var h EntryHit
			if err := rows.Scan(&h.ID, &h.Title, &h.Lang, &h.Status, &h.Snippet, &h.Rank); err != nil {
				return nil, err
			}
			out = append(out, h)
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return out, nil
	})
}
