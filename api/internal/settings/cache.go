package settings

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/db"
	"gocms/api/internal/deploy"
	"gocms/api/internal/logging"
	"gocms/api/internal/redirects"
)

const cacheClearCooldown = time.Minute

const cdnTestTimeout = 10 * time.Second

// CacheClearActor identifies the user who last cleared the page cache.
type CacheClearActor struct {
	ID    uuid.UUID `json:"id"`
	Name  string    `json:"name"`
	Email string    `json:"email"`
}

// CacheStatus reports when the site cache was last cleared manually and by
// whom, and the state of CDN purging.
type CacheStatus struct {
	LastClearedAt *time.Time       `json:"last_cleared_at"`
	LastClearedBy *CacheClearActor `json:"last_cleared_by"`
	CDN           CDNStatus        `json:"cdn"`
}

// CDNStatus reports whether CDN purging is configured (CDN_PURGE_* with cdn in
// PUBLISHERS) and turned on, and how the latest deploy run, which carries the
// purge, ended.
type CDNStatus struct {
	Configured bool         `json:"configured"`
	Enabled    bool         `json:"enabled"`
	LastPurge  *PurgeResult `json:"last_purge"`
}

// PurgeResult is the latest deploys run that ran the publishers; the row of a
// cache clear or an address purge only queues one.
type PurgeResult struct {
	Status     string     `json:"status"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at"`
}

// CDNTestResult is the outcome of a CDN connection test. Error is a class
// from deploy.CDNErrorClass, empty when OK.
type CDNTestResult struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

// ErrCDNNotConfigured refuses CDN purge actions when no CDN is configured.
var ErrCDNNotConfigured = db.Conflict("CDN purging is not configured: set CDN_PURGE_URL and add cdn to PUBLISHERS")

// CDNTestRateLimitError is returned when TestCDN is called again before the
// cooldown after the previous test has elapsed.
type CDNTestRateLimitError struct {
	RetryAfter time.Duration
}

func (e CDNTestRateLimitError) Error() string {
	secs := max(1, int(math.Ceil(e.RetryAfter.Seconds())))
	if secs == 1 {
		return "the CDN connection was tested recently; try again in 1 second"
	}
	return fmt.Sprintf("the CDN connection was tested recently; try again in %d seconds", secs)
}

// CacheClearRateLimitError is returned when ClearCache is called before the
// cooldown after the previous clear has elapsed.
type CacheClearRateLimitError struct {
	RetryAfter time.Duration
}

func (e CacheClearRateLimitError) Error() string {
	secs := max(1, int(math.Ceil(e.RetryAfter.Seconds())))
	if secs == 1 {
		return "cache was cleared recently; try again in 1 second"
	}
	return fmt.Sprintf("cache was cleared recently; try again in %d seconds", secs)
}

// CacheStatus reads when the site cache was last cleared manually and by whom.
// Both fields are nil until the cache has been cleared at least once.
func (s *Store) CacheStatus(ctx context.Context) (CacheStatus, error) {
	return s.readCacheStatus(ctx, s.pool)
}

// ClearCache records the clear with actor and publishes the "site" tag inside
// the same transaction so the deploy pipeline purges every cached page. The run
// is credited to actor with summary. It returns CacheClearRateLimitError when
// called again before the cooldown elapses.
func (s *Store) ClearCache(ctx context.Context, actor uuid.UUID, summary string) (CacheStatus, error) {
	status, err := db.InTx(ctx, s.pool, func(tx pgx.Tx) (CacheStatus, error) {
		if _, err := tx.Exec(ctx, `INSERT INTO cache_clear_state (id) VALUES (true) ON CONFLICT (id) DO NOTHING`); err != nil {
			return CacheStatus{}, fmt.Errorf("ensure cache clear state: %w", err)
		}
		var lastCleared *time.Time
		var dbNow time.Time
		if err := tx.QueryRow(ctx, `SELECT cleared_at, now() FROM cache_clear_state WHERE id = true FOR UPDATE`).
			Scan(&lastCleared, &dbNow); err != nil {
			return CacheStatus{}, fmt.Errorf("lock cache clear state: %w", err)
		}
		if lastCleared != nil {
			if elapsed := dbNow.Sub(*lastCleared); elapsed < cacheClearCooldown {
				return CacheStatus{}, CacheClearRateLimitError{RetryAfter: cacheClearCooldown - elapsed}
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE cache_clear_state SET cleared_at = now(), cleared_by = $1 WHERE id = true`, actor); err != nil {
			return CacheStatus{}, fmt.Errorf("record cache clear: %w", err)
		}
		if err := deploy.RecordCacheClearTx(ctx, tx, actor, summary); err != nil {
			return CacheStatus{}, fmt.Errorf("record cache clear run: %w", err)
		}
		// RecordCacheClearTx above already named this change.
		if err := s.notify.PublicContentChangedTx(ctx, tx, []string{"site"}, deploy.Change{Kind: deploy.KindTagsOnly}); err != nil {
			return CacheStatus{}, fmt.Errorf("queue cache clear: %w", err)
		}
		return s.readCacheStatus(ctx, tx)
	})
	if err != nil {
		return CacheStatus{}, err
	}
	logging.FromContext(ctx).InfoContext(ctx, "site cache cleared", "event", "cache.cleared", "actor_id", actor)
	return status, nil
}

const (
	// MaxPurgePaths is how many addresses one PurgePaths call takes.
	MaxPurgePaths = 50
	// MaxPurgePathLen is the longest address PurgePaths takes.
	MaxPurgePathLen = 2048
)

// PurgePaths drops the cached copies of the given site addresses, in this
// instance, the shared store and the CDN, through the same publish that
// clears a changed page. Each path must start with "/" but not "//". The purge
// is its own cache_purge run in the history, credited to actor.
func (s *Store) PurgePaths(ctx context.Context, actor uuid.UUID, paths []string) error {
	if len(paths) == 0 || len(paths) > MaxPurgePaths {
		return ValidationError{Msg: fmt.Sprintf("paths must list 1 to %d addresses", MaxPurgePaths), Field: "paths"}
	}
	tags := make([]string, 0, len(paths))
	for _, p := range paths {
		if !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") || utf8.RuneCountInString(p) > MaxPurgePathLen {
			return ValidationError{
				Msg:   fmt.Sprintf("path %q must start with a single / and be at most %d characters", p, MaxPurgePathLen),
				Field: "paths",
			}
		}
		tags = append(tags, deploy.PathTag(redirects.CleanPath(redirects.PagePath(p))))
	}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := deploy.RecordAddressPurgeTx(ctx, tx, actor, addressPurgeSummary(paths)); err != nil {
			return fmt.Errorf("record address purge run: %w", err)
		}
		return s.notify.PublicContentChangedTx(ctx, tx, tags, deploy.Change{Kind: deploy.KindRepurge})
	})
	if err != nil {
		return fmt.Errorf("queue cache purge: %w", err)
	}
	logging.FromContext(ctx).InfoContext(ctx, "cached pages purged", "event", "cache.paths_purged", "actor_id", actor, "paths", paths)
	return nil
}

// maxPurgeSummary bounds, in characters, the addresses one summary lists.
const maxPurgeSummary = 500

// addressPurgeSummary lists the purged addresses. A list past maxPurgeSummary
// ends in a count of the rest.
func addressPurgeSummary(paths []string) string {
	if len(paths) == 1 {
		return "Purged the address " + paths[0]
	}
	list, size := paths[0], utf8.RuneCountInString(paths[0])
	for i, p := range paths[1:] {
		size += len(", ") + utf8.RuneCountInString(p)
		if size > maxPurgeSummary {
			list += fmt.Sprintf(" and %d more", len(paths)-1-i)
			break
		}
		list += ", " + p
	}
	return fmt.Sprintf("Purged %d addresses: %s", len(paths), list)
}

// SetCDNPurge turns CDN purging on or off. It calls no deploy notifier: the
// flag changes no page, only whether later publishes reach the CDN. Every API
// process reloads its settings, because the front door tells a CDN that is not
// purged to keep its copies for a shorter time. Pages that
// changed while purging was off stay cached at the CDN until they expire or the
// cache is cleared. updated_at is left alone so an open settings form does not
// go stale.
func (s *Store) SetCDNPurge(ctx context.Context, actor uuid.UUID, on bool) (CacheStatus, error) {
	if s.CDNTest == nil {
		return CacheStatus{}, ErrCDNNotConfigured
	}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO site_settings (id, cdn_purge_enabled) VALUES (true, $1)
			ON CONFLICT (id) DO UPDATE SET cdn_purge_enabled = EXCLUDED.cdn_purge_enabled`, on); err != nil {
			return err
		}
		return deploy.ReloadSettingsTx(ctx, tx)
	})
	if err != nil {
		return CacheStatus{}, fmt.Errorf("set cdn purge: %w", err)
	}
	logging.FromContext(ctx).InfoContext(ctx, "cdn purge toggled", "event", "cache.cdn_purge_toggled", "enabled", on, "actor_id", actor)
	return s.readCacheStatus(ctx, s.pool)
}

// TestCDN runs the configured connection test at most once a minute across
// API instances. The cooldown is taken before the CDN call, so a slow or
// failing CDN cannot be hit by repeated presses.
func (s *Store) TestCDN(ctx context.Context, actor uuid.UUID) (CDNTestResult, error) {
	if s.CDNTest == nil {
		return CDNTestResult{}, ErrCDNNotConfigured
	}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO cache_clear_state (id) VALUES (true) ON CONFLICT (id) DO NOTHING`); err != nil {
			return fmt.Errorf("ensure cache clear state: %w", err)
		}
		var last *time.Time
		var dbNow time.Time
		if err := tx.QueryRow(ctx, `SELECT cdn_tested_at, now() FROM cache_clear_state WHERE id = true FOR UPDATE`).
			Scan(&last, &dbNow); err != nil {
			return fmt.Errorf("lock cache clear state: %w", err)
		}
		if last != nil {
			if elapsed := dbNow.Sub(*last); elapsed < cacheClearCooldown {
				return CDNTestRateLimitError{RetryAfter: cacheClearCooldown - elapsed}
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE cache_clear_state SET cdn_tested_at = now() WHERE id = true`); err != nil {
			return fmt.Errorf("record cdn test: %w", err)
		}
		return nil
	})
	if err != nil {
		return CDNTestResult{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, cdnTestTimeout)
	defer cancel()
	if err := s.CDNTest(ctx); err != nil {
		class := deploy.CDNErrorClass(err)
		logging.FromContext(ctx).WarnContext(ctx, "cdn connection test failed", "event", "cache.cdn_test_failed", "class", class, "actor_id", actor)
		return CDNTestResult{Error: class}, nil
	}
	logging.FromContext(ctx).InfoContext(ctx, "cdn connection test passed", "event", "cache.cdn_test_passed", "actor_id", actor)
	return CDNTestResult{OK: true}, nil
}

// CDNPurgeEnabled reads the CDN purge flag for the deploy worker. A site that
// never saved it purges.
func CDNPurgeEnabled(ctx context.Context, q querier) (bool, error) {
	var on bool
	err := q.QueryRow(ctx, `SELECT cdn_purge_enabled FROM site_settings`).Scan(&on)
	if errors.Is(err, pgx.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return true, fmt.Errorf("read cdn purge flag: %w", err)
	}
	return on, nil
}

func (s *Store) readCacheStatus(ctx context.Context, q querier) (CacheStatus, error) {
	out := CacheStatus{CDN: CDNStatus{Configured: s.CDNTest != nil}}
	var actorID *uuid.UUID
	var actorName, actorEmail, purgeStatus *string
	var purgeStarted *time.Time
	var purgeFinished *time.Time
	err := q.QueryRow(ctx, `SELECT c.cleared_at, u.id, u.name, u.email,
			COALESCE((SELECT cdn_purge_enabled FROM site_settings), true),
			d.status, d.started_at, d.finished_at
		FROM (SELECT 1) one
		LEFT JOIN cache_clear_state c ON c.id = true
		LEFT JOIN users u ON u.id = c.cleared_by
		LEFT JOIN LATERAL (SELECT status, started_at, finished_at FROM deploys WHERE kind NOT IN ('cache_clear', 'hook') AND (kind <> 'cache_purge' OR job_id IS NOT NULL) ORDER BY id DESC LIMIT 1) d ON true`).
		Scan(&out.LastClearedAt, &actorID, &actorName, &actorEmail, &out.CDN.Enabled, &purgeStatus, &purgeStarted, &purgeFinished)
	if err != nil {
		return CacheStatus{}, fmt.Errorf("read cache clear state: %w", err)
	}
	if actorID != nil {
		out.LastClearedBy = &CacheClearActor{
			ID:    *actorID,
			Name:  deref(actorName),
			Email: deref(actorEmail),
		}
	}
	if purgeStatus != nil && purgeStarted != nil {
		out.CDN.LastPurge = &PurgeResult{Status: *purgeStatus, StartedAt: *purgeStarted, FinishedAt: purgeFinished}
	}
	return out, nil
}
