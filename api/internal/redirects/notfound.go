package redirects

import (
	"context"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const notFoundRecentDays = 30

// NotFoundFilter narrows the not-found log. Rows editors ignored and rows only
// crawlers requested are left out unless Ignored or Bots is set.
type NotFoundFilter struct {
	Q       string
	MinHits int64
	// From and To bound last_seen; a zero value leaves that side open.
	From, To time.Time
	// New keeps only rows no editor has marked seen.
	New     bool
	Ignored bool
	Bots    bool
	// Limit 0 returns every matching row.
	Limit  int
	Offset int
}

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// ListNotFound returns not-found rows matching f, most hits first.
func (s *Store) ListNotFound(ctx context.Context, f NotFoundFilter) ([]NotFound, error) {
	pattern := ""
	if f.Q != "" {
		pattern = "%" + likeEscaper.Replace(f.Q) + "%"
	}
	var from, to *time.Time
	if !f.From.IsZero() {
		from = &f.From
	}
	if !f.To.IsZero() {
		to = &f.To
	}
	rows, err := s.pool.Query(ctx, `SELECT l.path, l.hits,
			coalesce((SELECT sum(e.hits) FROM not_found_events e
				WHERE e.path = l.path AND e.day > (now() AT TIME ZONE 'UTC')::date - $9::int), 0)::bigint,
			l.first_seen, l.last_seen, coalesce(l.referrer, ''), l.bot, l.ignored_at, l.seen_at
		FROM not_found_log l
		WHERE ($1 = '' OR l.path ILIKE $1)
		  AND l.hits >= $2
		  AND ($3::timestamptz IS NULL OR l.last_seen >= $3)
		  AND ($4::timestamptz IS NULL OR l.last_seen < $4)
		  AND (NOT $5 OR l.seen_at IS NULL)
		  AND (l.ignored_at IS NOT NULL) = $6
		  AND ($7 OR NOT l.bot)
		ORDER BY l.hits DESC, l.last_seen DESC, l.path
		LIMIT nullif($8::int, 0) OFFSET $10`,
		pattern, f.MinHits, from, to, f.New, f.Ignored, f.Bots, f.Limit, notFoundRecentDays, f.Offset)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (NotFound, error) {
		var nf NotFound
		err := row.Scan(&nf.Path, &nf.Hits, &nf.Hits30d, &nf.FirstSeen, &nf.LastSeen, &nf.Referrer, &nf.Bot, &nf.IgnoredAt, &nf.SeenAt)
		return nf, err
	})
}

// ExportNotFound returns every row matching f, ignoring its Limit and Offset.
func (s *Store) ExportNotFound(ctx context.Context, f NotFoundFilter) ([]NotFound, error) {
	f.Limit, f.Offset = 0, 0
	return s.ListNotFound(ctx, f)
}

// IgnoreNotFound hides one logged path from the default list and the new
// count. It returns ErrNotFound when the path is not in the log.
func (s *Store) IgnoreNotFound(ctx context.Context, path string) error {
	tag, err := s.pool.Exec(ctx, `UPDATE not_found_log SET ignored_at = coalesce(ignored_at, now())
		WHERE path = $1`, path)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

const maxBulkIgnore = 100

// IgnoreNotFoundPaths ignores up to 100 logged paths and returns how many
// were in the log. Paths not in the log are skipped.
func (s *Store) IgnoreNotFoundPaths(ctx context.Context, paths []string) (int64, error) {
	if len(paths) == 0 || len(paths) > maxBulkIgnore {
		return 0, ValidationError{Msg: "paths must list 1 to 100 paths", Field: "paths"}
	}
	tag, err := s.pool.Exec(ctx, `UPDATE not_found_log SET ignored_at = coalesce(ignored_at, now())
		WHERE path = ANY($1::text[])`, paths)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// MarkNotFoundSeen marks every logged path seen, so the new count drops to zero
// until another path is missed.
func (s *Store) MarkNotFoundSeen(ctx context.Context) error {
	_, err := s.pool.Exec(ctx, `UPDATE not_found_log SET seen_at = now() WHERE seen_at IS NULL`)
	return err
}

// TabCounts are the totals the admin redirects screen shows on its tabs.
type TabCounts struct {
	Redirects   int64 `json:"redirects"`
	NotFoundNew int64 `json:"not_found_new"`
}

// Counts returns the number of redirects and of unseen not-found paths that
// are neither ignored nor requested only by crawlers.
func (s *Store) Counts(ctx context.Context) (TabCounts, error) {
	var c TabCounts
	err := s.pool.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM redirects),
		(SELECT count(*) FROM not_found_log WHERE seen_at IS NULL AND ignored_at IS NULL AND NOT bot)`).
		Scan(&c.Redirects, &c.NotFoundNew)
	return c, err
}

var botUserAgentMarkers = []string{
	"bot", "crawl", "spider", "slurp", "facebookexternalhit", "headless",
	"curl/", "wget/", "python-", "go-http-client", "java/", "libwww", "scrapy", "httpclient",
}

// LooksLikeBot reports whether a User-Agent belongs to a crawler or script.
// An empty User-Agent counts as a bot because browsers always send one.
func LooksLikeBot(userAgent string) bool {
	ua := strings.ToLower(strings.TrimSpace(userAgent))
	if ua == "" {
		return true
	}
	for _, marker := range botUserAgentMarkers {
		if strings.Contains(ua, marker) {
			return true
		}
	}
	return false
}

// cleanReferrer keeps the scheme, host and path of an http(s) referrer and
// drops its query and fragment, which can carry visitors' personal data. It
// returns nil for anything else so the stored referrer is left unchanged.
func cleanReferrer(raw string) *string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil
	}
	clean := (&url.URL{Scheme: u.Scheme, Host: u.Host, Path: u.Path}).String()
	if len(clean) > 500 || hasSpaceOrControl(clean) {
		return nil
	}
	return &clean
}
