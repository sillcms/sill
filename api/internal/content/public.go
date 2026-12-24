package content

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/db"
)

// ErrSearchTimeout means a search ran past searchTimeout.
var ErrSearchTimeout = errors.New("search timed out")

// searchTimeout bounds one search, which on the public site anyone can trigger
// with a query shaped to be expensive. It limits the time spent in the database:
// once the last query has answered, a late result is worth more than an error.
const searchTimeout = 500 * time.Millisecond

// ListTimeout bounds each query of a public list, counts and the check of its
// cursor included. Such a query takes well under half a second with 100,000
// entries, and a term page, which runs three of them one after another besides
// the check by id, still gets its answer before the front door gives up on it.
const ListTimeout = 3 * time.Second

// PublishedCursor is the position after one published entry in newest-first order.
type PublishedCursor struct {
	PublishedAt time.Time
	ID          uuid.UUID
}

// Fallback lets a language show the default language's published version of
// an entry that has no published translation in that language. It covers the
// content types in Types; the zero value covers none.
type Fallback struct {
	Lang  string
	Types []string
}

func (f Fallback) appliesTo(lang string) bool {
	return f.Lang != "" && f.Lang != lang && len(f.Types) > 0
}

// untranslatedIn matches an entries row whose translation group has no
// published version in the language given as $1.
const untranslatedIn = `NOT EXISTS (SELECT 1 FROM entries t
	WHERE t.translation_group = entries.translation_group AND t.lang = $1 AND t.status = 'published')`

// shareImageVersion selects the Entry.ShareImageVersion of the entries row in
// scope, whose seo column is the only one of that name.
const shareImageVersion = `COALESCE((SELECT left(m.sha256, 8) FROM media m
	WHERE m.status = 'live' AND m.storage_key = ANY (media_reference_keys(seo->>'og_image')) LIMIT 1), '')`

// PublicEntryCols are the columns CollectPublicEntries reads. The share
// image's version is one of them so that a public list needs no query for it.
const PublicEntryCols = EntryCols + `, ` + shareImageVersion

// CollectPublicEntries reads every row of a query selecting PublicEntryCols.
func CollectPublicEntries(rows pgx.Rows, err error) ([]Entry, error) {
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Entry, error) {
		var version string
		e, err := scanEntry(row, &version)
		e.ShareImageVersion = version
		return e, err
	})
}

// ListPublishedKeyset returns one page of published entries in one language,
// newest first, and whether another page follows it. Empty typ includes every
// declared type; a nil cursor starts at the newest entry, and offset skips that
// many entries from the start. With fb, the page also holds the default
// language's entries that lang lacks. A read past ListTimeout is db.ErrTimeout.
func (s *Store) ListPublishedKeyset(ctx context.Context, lang, typ string, limit, offset int, cursor *PublishedCursor, fb Fallback) ([]Entry, bool, error) {
	if typ != "" {
		if _, ok := s.model.Type(typ); !ok {
			return []Entry{}, false, nil
		}
	}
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
	langFilter, args := `lang = $1`, []any{lang, typ, publishedAt, id, limit + 1, s.model.TypeKeys(), offset}
	if fb.appliesTo(lang) {
		langFilter = `(lang = $1 OR (lang = $8 AND type = ANY($9::text[]) AND ` + untranslatedIn + `))`
		args = append(args, fb.Lang, fb.Types)
	}
	// PostgreSQL computes the selected columns of rows it skips too, share image
	// lookup included, so the skipping is done on ids alone.
	entries, err := db.ReadWithin(ctx, s.pool, ListTimeout, CollectPublicEntries, `SELECT `+PublicEntryCols+` FROM entries
		WHERE id = ANY(ARRAY(SELECT id FROM entries
			WHERE status = 'published' AND `+langFilter+` AND (type = $2 OR ($2 = '' AND type = ANY($6::text[])))
			AND ($3::timestamptz IS NULL OR (published_at, id) < ($3::timestamptz, $4::uuid))
			ORDER BY published_at DESC, id DESC
			LIMIT $5 OFFSET $7))
		ORDER BY published_at DESC, id DESC`, args...)
	if err != nil {
		return nil, false, err
	}
	more := len(entries) > limit
	if more {
		entries = entries[:limit]
	}
	return entries, more, nil
}

// HasPublishedCursor reports whether cursor is the position of a published
// entry. A read past ListTimeout is db.ErrTimeout.
func (s *Store) HasPublishedCursor(ctx context.Context, cursor PublishedCursor) (bool, error) {
	// PostgreSQL keeps microseconds, so a finer time would compare equal to one
	// it was never issued for.
	if cursor.PublishedAt.Nanosecond()%1000 != 0 {
		return false, nil
	}
	return db.ReadWithin(ctx, s.pool, ListTimeout, func(rows pgx.Rows, err error) (bool, error) {
		if err != nil {
			return false, err
		}
		return pgx.CollectExactlyOneRow(rows, pgx.RowTo[bool])
	}, `SELECT EXISTS (SELECT 1 FROM entries WHERE id = $1 AND published_at = $2 AND status = 'published')`,
		cursor.ID, cursor.PublishedAt)
}

// SearchHit is one published entry matching a search query.
type SearchHit struct {
	Type        string     `json:"type"`
	Slug        string     `json:"slug"`
	Title       string     `json:"title"`
	Excerpt     string     `json:"excerpt"`
	Rank        float32    `json:"rank"`
	PublishedAt *time.Time `json:"published_at,omitempty"`
}

// SearchPublished returns the published, indexable entries in one language
// that match query, best match first. query is parsed by websearch_to_tsquery,
// so any input is safe and malformed syntax degrades to plain words.
func (s *Store) SearchPublished(ctx context.Context, lang, query string, limit int) ([]SearchHit, error) {
	hits, err := s.searchPublished(ctx, lang, query, limit)
	if db.SQLState(err) == "57014" && ctx.Err() == nil {
		return nil, ErrSearchTimeout
	}
	return hits, err
}

func (s *Store) searchPublished(ctx context.Context, lang, query string, limit int) ([]SearchHit, error) {
	searchTypes := s.model.SearchTypeKeys()
	if len(searchTypes) == 0 {
		return nil, nil
	}
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) ([]SearchHit, error) {
		out := []SearchHit{}
		seen := []uuid.UUID{}
		deadline := time.Now().Add(searchTimeout)
		// Only outdated hits, dropped below, make a second page necessary. Pages
		// double, so a site full of them is ranked a few times, not once per hit.
		for page := limit; len(out) < limit; page *= 2 {
			// statement_timeout counts each statement on its own, and 0 turns it off.
			left := time.Until(deadline).Round(time.Millisecond)
			if left <= 0 {
				return nil, ErrSearchTimeout
			}
			if _, err := tx.Exec(ctx, `SELECT set_config('statement_timeout', $1, true)`, left.String()); err != nil {
				return nil, err
			}
			// The headline re-parses the body, so it runs only on the limited rows.
			// A hit with field text comes with its fields, for the check below.
			rows, err := tx.Query(ctx, `WITH q AS (
				SELECT entry_search_config($1) AS cfg, websearch_to_tsquery(entry_search_config($1), $2) AS query
			), hits AS (
				SELECT e.type, e.slug, e.title, e.body, e.fields, e.fields_text, e.published_at, e.id, ts_rank(e.search, q.query) AS rank
				FROM entries e, q
				WHERE e.status = 'published' AND e.lang = $1 AND e.search @@ q.query
				  AND e.type = ANY($5::text[])
				  AND strpos(lower(coalesce(e.seo->>'robots', '')), 'noindex') = 0
				  AND e.id <> ALL($4::uuid[])
				ORDER BY rank DESC, e.published_at DESC, e.id
				LIMIT $3
			)
			SELECT h.id, h.type, h.slug, h.title,
				ts_headline(q.cfg, entry_plain_text(h.body)
					|| CASE WHEN h.fields_text <> '' THEN ' ' || h.fields_text ELSE '' END, q.query,
					'StartSel="",StopSel="",MaxWords=35,MinWords=15,MaxFragments=1'),
				h.rank, h.published_at, h.fields_text, CASE WHEN h.fields_text <> '' THEN h.fields END
			FROM hits h, q
			ORDER BY h.rank DESC, h.published_at DESC, h.id`, lang, query, page, seen, searchTypes)
			if err != nil {
				return nil, err
			}
			var id uuid.UUID
			var h SearchHit
			var text string
			var fields json.RawMessage
			tag, err := pgx.ForEachRow(rows, []any{&id, &h.Type, &h.Slug, &h.Title, &h.Excerpt, &h.Rank, &h.PublishedAt, &text, &fields}, func() error {
				seen = append(seen, id)
				// Text saved under another content model may hold a field that is
				// admin-only or gone. RefreshSearchText brings the entry back.
				if public, _ := s.fieldsText(h.Type, fields); public != text && text != "" {
					return nil
				}
				if len(out) < limit {
					out = append(out, h)
				}
				return nil
			})
			if err != nil {
				return nil, err
			}
			if tag.RowsAffected() < int64(page) {
				break
			}
		}
		return out, nil
	})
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

// publicCover selects a live cover image as JSON, or NULL, with its alt text
// in the entry's language. Both arguments are column references written in
// this package, never input.
func publicCover(mediaCol, langCol string) string {
	return `(SELECT json_build_object('id', m.id, 'url', '/media/' || m.storage_key, 'mime', m.mime,
			'width', m.width, 'height', m.height, 'alt', COALESCE(mt.alt, m.alt),
			'blurhash', m.blurhash, 'dominant_color', m.dominant_color,
			'focal_x', m.focal_x, 'focal_y', m.focal_y, 'version', left(m.sha256, 8))
		FROM media m LEFT JOIN media_translations mt ON mt.media_id = m.id AND mt.lang = ` + langCol + `
			AND NOT EXISTS (SELECT 1 FROM languages l WHERE l.code = ` + langCol + ` AND l.is_default)
		WHERE m.id = ` + mediaCol + ` AND m.status = 'live')`
}

// PublicCovers returns the live cover of each entry that has one, keyed by
// entry ID, from one query. It reads the cover ID each Entry carries rather
// than the stored row, so a preview of a draft shows the draft's cover.
func (s *Store) PublicCovers(ctx context.Context, entries []Entry) (map[uuid.UUID]*Cover, error) {
	out := map[uuid.UUID]*Cover{}
	var ids, covers []uuid.UUID
	var langs []string
	for _, e := range entries {
		if e.CoverMediaID != nil {
			ids = append(ids, e.ID)
			covers = append(covers, *e.CoverMediaID)
			langs = append(langs, e.Lang)
		}
	}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT src.id, `+publicCover("src.cover", "src.lang")+`
		FROM unnest($1::uuid[], $2::uuid[], $3::text[]) AS src(id, cover, lang)`, ids, covers, langs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id uuid.UUID
		var c *Cover
		if err := rows.Scan(&id, &c); err != nil {
			return nil, err
		}
		if c != nil {
			out[id] = c
		}
	}
	return out, rows.Err()
}
