package analytics

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/db"
	"gocms/api/internal/integrations"
	"gocms/api/internal/settings"
)

// ErrNotConnected means no analytics site is connected or no API key is set.
var ErrNotConnected = db.Conflict("analytics is not connected")

// AttentionSummary is the fixed sentence shown when the provider fails.
const AttentionSummary = "Analytics provider could not be reached. Check the site name and the API key."

// windowDays is the length of the compared periods, in days.
const windowDays = 7

// Period is the totals of a run of days, from and to included.
type Period struct {
	From      string `json:"from"`
	To        string `json:"to"`
	Visitors  int    `json:"visitors"`
	Pageviews int    `json:"pageviews"`
}

// Change compares the last 7 days with the 7 before. The percentages are nil
// when the earlier period had none.
type Change struct {
	Visitors         int      `json:"visitors"`
	Pageviews        int      `json:"pageviews"`
	VisitorsPercent  *float64 `json:"visitors_percent"`
	PageviewsPercent *float64 `json:"pageviews_percent"`
}

// Summary is the visits report: the last 7 days against the 7 before.
type Summary struct {
	Current  Period     `json:"current"`
	Previous Period     `json:"previous"`
	Change   Change     `json:"change"`
	SyncedAt *time.Time `json:"synced_at"`
}

// TopPage is a path and its views this week.
type TopPage struct {
	Path  string `json:"path"`
	Views int    `json:"views"`
}

// Store reads and writes the stored reports.
type Store struct {
	pool *pgxpool.Pool
	now  func() time.Time
}

func NewStore(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool, now: time.Now}
}

// WithClock replaces the clock; tests use it.
func (s *Store) WithClock(now func() time.Time) *Store {
	s.now = now
	return s
}

func (s *Store) today() time.Time {
	n := s.now().UTC()
	return time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, time.UTC)
}

// Site returns the connected Plausible site id, or "" when none is connected.
func (s *Store) Site(ctx context.Context) (string, error) {
	site, _, err := s.Connection(ctx)
	return site, err
}

// Connection returns the connected Plausible site id, or "" when none is
// connected, and the connection revision. A sync reads both before its
// provider calls and hands the revision back to Save or MarkAttention.
func (s *Store) Connection(ctx context.Context) (string, int64, error) {
	var provider, site *string
	var revision int64
	err := s.pool.QueryRow(ctx, `SELECT analytics_provider, analytics_site_id, analytics_revision FROM site_settings`).Scan(&provider, &site, &revision)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", 0, nil
	}
	if err != nil {
		return "", 0, fmt.Errorf("read analytics connection: %w", err)
	}
	if provider == nil || *provider != settings.AnalyticsProviderPlausible || site == nil {
		return "", revision, nil
	}
	return *site, revision, nil
}

// lockConnection locks the site settings row and reports whether siteID is
// still the connected Plausible site at the revision the sync read. Called
// first in the transaction that applies a sync result, it makes a switch,
// disconnect or reconnect made while the provider calls were pending win over
// the stale result. The settings write locks the same row before it touches
// integrations, so the two never wait on each other in a cycle.
func lockConnection(ctx context.Context, tx pgx.Tx, siteID string, revision int64) (bool, error) {
	var provider, site *string
	var current int64
	err := tx.QueryRow(ctx, `SELECT analytics_provider, analytics_site_id, analytics_revision FROM site_settings FOR UPDATE`).Scan(&provider, &site, &current)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("lock analytics connection: %w", err)
	}
	return current == revision && provider != nil && *provider == settings.AnalyticsProviderPlausible && site != nil && *site == siteID, nil
}

// Save replaces the site's stored reports with a finished sync. days covers
// the 14-day window starting on from and replaces every stored day, so a day
// the provider now leaves out loses its old counts. last_visit_at moves to the
// end of the newest day with a visit, and stays put when the window had none.
// The result is dropped, and Save returns false, when the connection
// changed since the sync read revision: another site, a disconnect, or any
// later save of the analytics settings.
func (s *Store) Save(ctx context.Context, siteID string, revision int64, from time.Time, days []Day, pages []Page) (bool, error) {
	now := s.now().UTC()
	var lastVisit *time.Time
	for _, d := range days {
		if d.Visitors > 0 {
			end := d.Date.AddDate(0, 0, 1)
			if end.After(now) {
				end = now
			}
			if lastVisit == nil || end.After(*lastVisit) {
				lastVisit = &end
			}
		}
	}
	saved := false
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		current, err := lockConnection(ctx, tx, siteID, revision)
		if err != nil || !current {
			return err
		}
		saved = true
		if _, err := tx.Exec(ctx, `DELETE FROM analytics_daily`); err != nil {
			return fmt.Errorf("prune daily totals: %w", err)
		}
		for _, d := range days {
			if _, err := tx.Exec(ctx, `INSERT INTO analytics_daily (site_id, day, visitors, pageviews) VALUES ($1, $2, $3, $4)
				ON CONFLICT (site_id, day) DO UPDATE SET visitors = EXCLUDED.visitors, pageviews = EXCLUDED.pageviews`,
				siteID, d.Date, d.Visitors, d.Pageviews); err != nil {
				return fmt.Errorf("store daily totals: %w", err)
			}
		}
		if _, err := tx.Exec(ctx, `DELETE FROM analytics_top_pages`); err != nil {
			return fmt.Errorf("clear top pages: %w", err)
		}
		for i, p := range pages {
			if _, err := tx.Exec(ctx, `INSERT INTO analytics_top_pages (site_id, position, path, views) VALUES ($1, $2, $3, $4)`,
				siteID, i, p.Path, p.Views); err != nil {
				return fmt.Errorf("store top pages: %w", err)
			}
		}
		if _, err := tx.Exec(ctx, `DELETE FROM analytics_sync WHERE site_id <> $1`, siteID); err != nil {
			return fmt.Errorf("prune sync state: %w", err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO analytics_sync (site_id, synced_at, last_visit_at) VALUES ($1, $2, $3)
			ON CONFLICT (site_id) DO UPDATE SET synced_at = EXCLUDED.synced_at,
				last_visit_at = COALESCE(EXCLUDED.last_visit_at, analytics_sync.last_visit_at)`,
			siteID, now, lastVisit); err != nil {
			return fmt.Errorf("store sync state: %w", err)
		}
		if _, err := tx.Exec(ctx, `UPDATE integrations SET status = $1, summary = 'Plausible site ' || $2::text,
				last_checked_at = $3, updated_at = $3 WHERE provider = 'analytics'`,
			integrations.StatusConnected, siteID, now); err != nil {
			return fmt.Errorf("update analytics status: %w", err)
		}
		return nil
	})
	return saved, err
}

// MarkAttention sets the analytics status to attention with the fixed
// sentence, unless the connection changed since revision was read.
func (s *Store) MarkAttention(ctx context.Context, siteID string, revision int64) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		current, err := lockConnection(ctx, tx, siteID, revision)
		if err != nil || !current {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE integrations SET status = $1, summary = $2, last_checked_at = $3, updated_at = $3
			WHERE provider = 'analytics'`, integrations.StatusAttention, AttentionSummary, s.now().UTC()); err != nil {
			return fmt.Errorf("mark analytics attention: %w", err)
		}
		return nil
	})
}

// LastVisitAt returns the end of the newest period with a visit that a sync
// saw for siteID, or nil.
func (s *Store) LastVisitAt(ctx context.Context, siteID string) (*time.Time, error) {
	var at *time.Time
	err := s.pool.QueryRow(ctx, `SELECT last_visit_at FROM analytics_sync WHERE site_id = $1`, siteID).Scan(&at)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read last visit: %w", err)
	}
	return at, nil
}

// Summary totals the stored days: the last 7 days (today included) against
// the 7 before.
func (s *Store) Summary(ctx context.Context, siteID string) (Summary, error) {
	today := s.today()
	curFrom := today.AddDate(0, 0, -(windowDays - 1))
	prevFrom := curFrom.AddDate(0, 0, -windowDays)
	out := Summary{
		Current:  Period{From: curFrom.Format(dateLayout), To: today.Format(dateLayout)},
		Previous: Period{From: prevFrom.Format(dateLayout), To: curFrom.AddDate(0, 0, -1).Format(dateLayout)},
	}
	err := s.pool.QueryRow(ctx, `SELECT
			COALESCE(SUM(visitors) FILTER (WHERE day >= $2), 0), COALESCE(SUM(pageviews) FILTER (WHERE day >= $2), 0),
			COALESCE(SUM(visitors) FILTER (WHERE day < $2), 0), COALESCE(SUM(pageviews) FILTER (WHERE day < $2), 0)
		FROM analytics_daily WHERE site_id = $1 AND day >= $3 AND day <= $4`, siteID, curFrom, prevFrom, today).
		Scan(&out.Current.Visitors, &out.Current.Pageviews, &out.Previous.Visitors, &out.Previous.Pageviews)
	if err != nil {
		return Summary{}, fmt.Errorf("read analytics summary: %w", err)
	}
	err = s.pool.QueryRow(ctx, `SELECT synced_at FROM analytics_sync WHERE site_id = $1`, siteID).Scan(&out.SyncedAt)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return Summary{}, fmt.Errorf("read analytics sync time: %w", err)
	}
	out.Change = Change{
		Visitors:         out.Current.Visitors - out.Previous.Visitors,
		Pageviews:        out.Current.Pageviews - out.Previous.Pageviews,
		VisitorsPercent:  percent(out.Current.Visitors, out.Previous.Visitors),
		PageviewsPercent: percent(out.Current.Pageviews, out.Previous.Pageviews),
	}
	return out, nil
}

func percent(cur, prev int) *float64 {
	if prev == 0 {
		return nil
	}
	p := float64(cur-prev) / float64(prev) * 100
	return &p
}

// TopPages returns the stored top pages of the week in order, at most limit.
func (s *Store) TopPages(ctx context.Context, siteID string, limit int) ([]TopPage, error) {
	rows, err := s.pool.Query(ctx, `SELECT path, views FROM analytics_top_pages WHERE site_id = $1 ORDER BY position LIMIT $2`, siteID, limit)
	if err != nil {
		return nil, fmt.Errorf("read top pages: %w", err)
	}
	pages, err := pgx.CollectRows(rows, pgx.RowToStructByPos[TopPage])
	if err != nil {
		return nil, fmt.Errorf("read top pages: %w", err)
	}
	if pages == nil {
		pages = []TopPage{}
	}
	return pages, nil
}
