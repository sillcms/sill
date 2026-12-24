package content

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// PeriodCount compares posts published in the last N days with the N days
// before them.
type PeriodCount struct {
	Current  int64 `json:"current"`
	Previous int64 `json:"previous"`
}

// LanguagePeriodCount is one language's PeriodCount.
type LanguagePeriodCount struct {
	Lang string `json:"lang"`
	PeriodCount
}

// PublishedSummary counts posts published in the last days days and the days
// before, in total and for every active language.
type PublishedSummary struct {
	Days      int                   `json:"days"`
	Total     PeriodCount           `json:"total"`
	Languages []LanguagePeriodCount `json:"languages"`
}

// MaxSummaryDays is the longest period PublishedPosts compares.
const MaxSummaryDays = 90

// PublishedPosts counts published posts by published_at over the last days
// days and the same span before it. Every active language is listed, zeros
// included; inactive languages and their posts are left out.
func (s *Store) PublishedPosts(ctx context.Context, days int) (PublishedSummary, error) {
	if days < 1 || days > MaxSummaryDays {
		return PublishedSummary{}, ValidationError{Msg: "days must be 1 to 90", Field: "days"}
	}
	rows, err := s.pool.Query(ctx, `SELECT l.code,
			count(e.id) FILTER (WHERE e.published_at > now() - make_interval(days => $1)),
			count(e.id) FILTER (WHERE e.published_at <= now() - make_interval(days => $1))
		FROM languages l
		LEFT JOIN entries e ON e.lang = l.code AND e.type = 'post' AND e.status = 'published'
			AND e.published_at > now() - make_interval(days => $1 * 2) AND e.published_at <= now()
		WHERE l.active
		GROUP BY l.code, l.is_default
		ORDER BY l.is_default DESC, l.code`, days)
	if err != nil {
		return PublishedSummary{}, err
	}
	langs, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (LanguagePeriodCount, error) {
		var l LanguagePeriodCount
		err := row.Scan(&l.Lang, &l.Current, &l.Previous)
		return l, err
	})
	if err != nil {
		return PublishedSummary{}, err
	}
	out := PublishedSummary{Days: days, Languages: langs}
	for _, l := range langs {
		out.Total.Current += l.Current
		out.Total.Previous += l.Previous
	}
	return out, nil
}

// SitemapEntryPages counts the entry pages the sitemaps list, as
// web/src/lib/sitemap.ts picks them: one list page per active language for each
// type that has one, plus every published entry in an active language that has a
// page and is not noindex. An entry's own robots string decides when it is set;
// otherwise its type's default (postNoindex or pageNoindex, none for other
// types) does. A home page that another entry replaced as homepage has no address. A robots string that is only whitespace,
// as JavaScript's String.prototype.trim counts it, is unset. It scans every published entry, so
// callers cache the result.
func (s *Store) SitemapEntryPages(ctx context.Context, postNoindex, pageNoindex bool) (int64, error) {
	lists := 0
	for _, t := range s.model.Manifest().Types {
		if t.ListPath() != "" {
			lists++
		}
	}
	var n int64
	err := s.pool.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM entries e JOIN languages l ON l.code = e.lang AND l.active
			WHERE e.status = 'published' AND e.type = ANY($3::text[])
				AND NOT (e.type = 'page' AND e.slug = 'home' AND EXISTS (
					SELECT 1 FROM site_language_settings s JOIN entries h ON h.id = s.home_entry_id AND h.lang = s.lang
					WHERE s.lang = e.lang AND h.id <> e.id AND h.status = 'published' AND h.type = ANY($3::text[])))
				AND NOT CASE
				WHEN jsonb_typeof(e.seo->'robots') = 'string' AND btrim(e.seo->>'robots', E' \t\n\r\f\013\u00a0\u1680\u2000\u2001\u2002\u2003\u2004\u2005\u2006\u2007\u2008\u2009\u200a\u2028\u2029\u202f\u205f\u3000\ufeff') <> ''
					THEN position('noindex' IN lower(e.seo->>'robots')) > 0
				ELSE (e.type = 'post' AND $1) OR (e.type = 'page' AND $2)
			END)
		+ $4::bigint * (SELECT count(*) FROM languages WHERE active)`, postNoindex, pageNoindex, s.model.PageTypeKeys(), lists).Scan(&n)
	return n, err
}
