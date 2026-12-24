package sitecache

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	// hitRetention is how long cache_hit_hours keeps an hour.
	hitRetention = 35 * 24 * time.Hour
	// hitMergeAfter is the age at which the rows of all processes for an hour
	// become one. It must stay well above hitRetryFor: a process that wrote its
	// own row again after the merge would count that hour twice.
	hitMergeAfter = 48 * time.Hour
	hitRetryFor   = 24 * time.Hour
	// hitFinalFlush bounds the last write, so a database that is down does not
	// hold up the shutdown.
	hitFinalFlush = 3 * time.Second
)

// MaxHitHours is the longest period HitCounter.Stats compares. Two of them fit
// in what cache_hit_hours keeps.
const MaxHitHours = 14 * 24

type requestTotals [len(requestMetricLanes)][len(requestMetricStatuses)]int64

// requestCounts holds one counter per lane and status since the process started.
type requestCounts [len(requestMetricLanes)][len(requestMetricStatuses)]atomic.Int64

func (r *requestCounts) load() requestTotals {
	var t requestTotals
	for lane := range r {
		for status := range r[lane] {
			t[lane][status] = r[lane][status].Load()
		}
	}
	return t
}

// HitCounter adds up how the page cache answered visitors and writes the counts
// to cache_hit_hours in the background, so serving a visitor never waits on the
// database. While the database is down the counts stay in memory, which takes
// the same space however long that lasts, and go to the hour it comes back in.
type HitCounter struct {
	pool     *pgxpool.Pool
	instance uuid.UUID
	counts   requestCounts

	flushMu sync.Mutex // one flush at a time; guards the fields below
	// hour is the hour of the row being filled, before the totals when that row
	// began and written the totals it was last given. The row holds the
	// difference, not an increment, so writing it twice counts nothing twice.
	hour            time.Time
	before, written requestTotals
	// saved is the last written that is known to have landed.
	saved   requestTotals
	cleaned time.Time
}

func NewHitCounter(pool *pgxpool.Pool) *HitCounter {
	return &HitCounter{pool: pool, instance: uuid.New()}
}

// Flush writes the requests counted since the last flush to the current hour's
// row. Once an hour it also merges and deletes old rows.
func (h *HitCounter) Flush(ctx context.Context) error {
	h.flushMu.Lock()
	defer h.flushMu.Unlock()
	// The database's clock decides the hour for every process and for Stats.
	var hour time.Time
	if err := h.pool.QueryRow(ctx, `SELECT date_trunc('hour', now(), 'UTC')`).Scan(&hour); err != nil {
		return fmt.Errorf("read the database hour: %w", err)
	}
	if h.saved != h.written {
		if hour.Sub(h.hour) > hitRetryFor {
			// Too late to write that row again, so its last counts go to this hour.
			h.written = h.saved
		} else if err := h.write(ctx); err != nil {
			return err
		}
	}
	if now := h.counts.load(); now != h.written {
		// A clock set back must not reopen an hour whose row is complete.
		if hour.After(h.hour) {
			h.hour, h.before = hour, h.written
		}
		h.written = now
		if err := h.write(ctx); err != nil {
			return err
		}
	}
	if !hour.After(h.cleaned) {
		return nil
	}
	if err := h.clean(ctx, hour); err != nil {
		return err
	}
	h.cleaned = hour
	return nil
}

func (h *HitCounter) write(ctx context.Context) error {
	var lanes []string
	var values [len(requestMetricStatuses)][]int64
	for lane := range h.written {
		if h.written[lane] == h.before[lane] {
			continue
		}
		lanes = append(lanes, requestMetricLanes[lane])
		for status := range values {
			values[status] = append(values[status], h.written[lane][status]-h.before[lane][status])
		}
	}
	_, err := h.pool.Exec(ctx, `INSERT INTO cache_hit_hours (hour, instance_id, lane, hits, misses, stale, bypass)
		SELECT $1, $2, t.* FROM unnest($3::text[], $4::bigint[], $5::bigint[], $6::bigint[], $7::bigint[]) AS t
		ON CONFLICT (hour, instance_id, lane) DO UPDATE SET
			hits = EXCLUDED.hits, misses = EXCLUDED.misses, stale = EXCLUDED.stale, bypass = EXCLUDED.bypass`,
		h.hour, h.instance, lanes, values[statusHit], values[statusMiss], values[statusStale], values[statusBypass])
	if err != nil {
		return fmt.Errorf("write cache hit counts: %w", err)
	}
	h.saved = h.written
	return nil
}

func (h *HitCounter) clean(ctx context.Context, hour time.Time) error {
	if _, err := h.pool.Exec(ctx, `DELETE FROM cache_hit_hours WHERE hour < $1`, hour.Add(-hitRetention)); err != nil {
		return fmt.Errorf("delete old cache hit counts: %w", err)
	}
	// Every start brings a new instance_id, so without the merge a server that
	// keeps restarting would add rows to every hour it keeps.
	_, err := h.pool.Exec(ctx, `WITH old AS (
			DELETE FROM cache_hit_hours WHERE hour < $1 AND instance_id <> $2
			RETURNING hour, lane, hits, misses, stale, bypass)
		INSERT INTO cache_hit_hours (hour, instance_id, lane, hits, misses, stale, bypass)
		SELECT hour, $2, lane, sum(hits), sum(misses), sum(stale), sum(bypass) FROM old GROUP BY hour, lane
		ON CONFLICT (hour, instance_id, lane) DO UPDATE SET
			hits = cache_hit_hours.hits + EXCLUDED.hits, misses = cache_hit_hours.misses + EXCLUDED.misses,
			stale = cache_hit_hours.stale + EXCLUDED.stale, bypass = cache_hit_hours.bypass + EXCLUDED.bypass`,
		hour.Add(-hitMergeAfter), uuid.Nil)
	if err != nil {
		return fmt.Errorf("merge old cache hit counts: %w", err)
	}
	return nil
}

// Start flushes every interval in the background and sends errors to report.
// The returned stop ends that and waits for a last flush of at most three
// seconds, so call it after the front door has drained.
func (h *HitCounter) Start(interval time.Duration, report func(error)) (stop func(context.Context) error) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				// A database that stops answering must not keep a connection busy.
				flush, cancelFlush := context.WithTimeout(ctx, interval)
				if err := h.Flush(flush); err != nil && ctx.Err() == nil {
					report(err)
				}
				cancelFlush()
			}
		}
	}()
	return func(ctx context.Context) error {
		cancel()
		<-done
		final, cancelFinal := context.WithTimeout(context.WithoutCancel(ctx), hitFinalFlush)
		defer cancelFinal()
		if err := h.Flush(final); err != nil {
			report(err)
		}
		return nil
	}
}

// HitPeriod counts the page requests of one period. HitRate is hits divided by
// hits and misses, nil when there were none.
type HitPeriod struct {
	Hits    int64    `json:"hits"`
	Misses  int64    `json:"misses"`
	HitRate *float64 `json:"hit_rate"`
}

func newHitPeriod(hits, misses int64) HitPeriod {
	p := HitPeriod{Hits: hits, Misses: misses}
	if total := hits + misses; total > 0 {
		rate := float64(hits) / float64(total)
		p.HitRate = &rate
	}
	return p
}

// HitStats compares the last Hours hours with the same number before them.
type HitStats struct {
	Hours    int       `json:"hours"`
	Current  HitPeriod `json:"current"`
	Previous HitPeriod `json:"previous"`
}

// Stats adds up the pages lane of every process over the last hours whole
// hours, the running one included, and over as many before them. The caller
// keeps hours between 1 and MaxHitHours.
func (h *HitCounter) Stats(ctx context.Context, hours int) (HitStats, error) {
	var current, previous struct{ hits, misses int64 }
	err := h.pool.QueryRow(ctx, `WITH period AS (
			SELECT date_trunc('hour', now(), 'UTC') - make_interval(hours => $1) AS edge)
		SELECT coalesce(sum(hits) FILTER (WHERE hour > edge), 0)::bigint,
			coalesce(sum(misses) FILTER (WHERE hour > edge), 0)::bigint,
			coalesce(sum(hits) FILTER (WHERE hour <= edge), 0)::bigint,
			coalesce(sum(misses) FILTER (WHERE hour <= edge), 0)::bigint
		FROM cache_hit_hours, period
		WHERE lane = 'pages' AND hour > edge - make_interval(hours => $1)`, hours).
		Scan(&current.hits, &current.misses, &previous.hits, &previous.misses)
	if err != nil {
		return HitStats{}, fmt.Errorf("read cache hit counts: %w", err)
	}
	return HitStats{
		Hours:    hours,
		Current:  newHitPeriod(current.hits, current.misses),
		Previous: newHitPeriod(previous.hits, previous.misses),
	}, nil
}
