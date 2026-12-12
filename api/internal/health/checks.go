package health

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Statuses a Result can carry.
const (
	StatusOK      = "ok"
	StatusWarning = "warning"
	StatusProblem = "problem"
)

// Result is one admin health check. Message is fixed text chosen here, never
// an error string, so the admin never sees a host, port or driver error.
type Result struct {
	Key       string    `json:"key"`
	Status    string    `json:"status"`
	Message   string    `json:"message"`
	CheckedAt time.Time `json:"checked_at"`
}

// SitemapLag is how long a content change may wait for a successful static
// deploy before the sitemap check warns.
const SitemapLag = 30 * time.Minute

// Checker runs the admin health checks.
type Checker struct {
	Pool *pgxpool.Pool
	// CachePing reaches the shared page cache server; nil when the page cache
	// lives in memory or is off.
	CachePing Check
	// Static reports whether the site is published as static files.
	Static func(ctx context.Context) (bool, error)
}

// Run returns the database, cache, jobs and sitemap checks in that order.
func (k Checker) Run(ctx context.Context) []Result {
	return []Result{
		k.database(ctx),
		k.cache(ctx),
		k.jobs(ctx),
		k.sitemap(ctx),
	}
}

func result(key, status, message string) Result {
	return Result{Key: key, Status: status, Message: message, CheckedAt: time.Now().UTC()}
}

func (k Checker) database(ctx context.Context) Result {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	if err := k.Pool.Ping(ctx); err != nil {
		slog.WarnContext(ctx, "health check failed", "event", "health.check_failed", "check", "database", "err", err)
		return result("database", StatusProblem, "Database unreachable")
	}
	return result("database", StatusOK, "Database reachable")
}

func (k Checker) cache(ctx context.Context) Result {
	if k.CachePing == nil {
		return result("cache", StatusOK, "In-memory cache")
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	if err := k.CachePing(ctx); err != nil {
		slog.WarnContext(ctx, "health check failed", "event", "health.check_failed", "check", "cache", "err", err)
		return result("cache", StatusProblem, "Cache server unreachable")
	}
	return result("cache", StatusOK, "Cache server reachable")
}

func (k Checker) jobs(ctx context.Context) Result {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	var discarded, waiting bool
	err := k.Pool.QueryRow(ctx, `SELECT
		EXISTS (SELECT 1 FROM river_job WHERE state = 'discarded' AND finalized_at > now() - interval '24 hours'),
		EXISTS (SELECT 1 FROM river_job WHERE state = 'available' AND scheduled_at < now() - interval '10 minutes')`).
		Scan(&discarded, &waiting)
	switch {
	case err != nil:
		slog.WarnContext(ctx, "health check failed", "event", "health.check_failed", "check", "jobs", "err", err)
		return result("jobs", StatusProblem, "Background jobs could not be checked")
	case discarded:
		return result("jobs", StatusProblem, "Background jobs failed in the last 24 hours")
	case waiting:
		return result("jobs", StatusWarning, "Background jobs have waited more than 10 minutes")
	}
	return result("jobs", StatusOK, "Background jobs running")
}

func (k Checker) sitemap(ctx context.Context) Result {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	static, err := k.Static(ctx)
	if err != nil {
		slog.WarnContext(ctx, "health check failed", "event", "health.check_failed", "check", "sitemap", "err", err)
		return result("sitemap", StatusProblem, "Sitemap could not be checked")
	}
	if !static {
		return result("sitemap", StatusOK, "Sitemap is built on each request")
	}
	since, err := UnpublishedSince(ctx, k.Pool)
	if err != nil {
		slog.WarnContext(ctx, "health check failed", "event", "health.check_failed", "check", "sitemap", "err", err)
		return result("sitemap", StatusProblem, "Sitemap could not be checked")
	}
	if since != nil && time.Since(*since) > SitemapLag {
		return result("sitemap", StatusWarning, "Sitemap is more than 30 minutes behind the content")
	}
	return result("sitemap", StatusOK, "Sitemap is up to date")
}

// UnpublishedSince returns the oldest sign of a change the static site does
// not have yet, or nil when it is up to date. A failed deploy puts its tags
// back with a fresh changed_at, so the first failed deploy since the last
// success also counts: it started soon after the change it failed to publish.
func UnpublishedSince(ctx context.Context, pool *pgxpool.Pool) (*time.Time, error) {
	var since *time.Time
	err := pool.QueryRow(ctx, `WITH last_ok AS (
			SELECT coalesce(max(started_at), '-infinity') AS at FROM deploys WHERE status = 'succeeded')
		SELECT least(
			(SELECT min(changed_at) FROM pending_publish_tags),
			(SELECT min(started_at) FROM deploys, last_ok WHERE status = 'failed' AND started_at > last_ok.at))`).
		Scan(&since)
	return since, err
}
