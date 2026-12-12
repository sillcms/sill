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
// before, in total and for every language.
type PublishedSummary struct {
	Days      int                   `json:"days"`
	Total     PeriodCount           `json:"total"`
	Languages []LanguagePeriodCount `json:"languages"`
}

// MaxSummaryDays is the longest period PublishedPosts compares.
const MaxSummaryDays = 90

// PublishedPosts counts published posts by published_at over the last days
// days and the same span before it. Every language is listed, zeros included.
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
// web/src/lib/sitemap.ts picks them: one blog index per active language, plus
// every published entry in an active language that is not noindex. An entry's
// own robots string decides when it is set; otherwise its type's default
// (postNoindex or pageNoindex) does. It scans every published entry, so
// callers cache the result.
func (s *Store) SitemapEntryPages(ctx context.Context, postNoindex, pageNoindex bool) (int64, error) {
	var n int64
	err := s.pool.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM entries e JOIN languages l ON l.code = e.lang AND l.active
			WHERE e.status = 'published' AND NOT CASE
				WHEN jsonb_typeof(e.seo->'robots') = 'string' AND btrim(e.seo->>'robots', E' \t\n\r\f\v') <> ''
					THEN position('noindex' IN lower(e.seo->>'robots')) > 0
				WHEN e.type = 'post' THEN $1
				ELSE $2
			END)
		+ (SELECT count(*) FROM languages WHERE active)`, postNoindex, pageNoindex).Scan(&n)
	return n, err
}
