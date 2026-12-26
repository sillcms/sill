package redirects

import (
	"context"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// HitCounter counts served redirects in memory and adds them to
// redirect_hit_days in one statement per flush, so serving a redirect never
// waits on the database.
type HitCounter struct {
	pool        *pgxpool.Pool
	mu          sync.Mutex
	counts      map[uuid.UUID]int64
	keepOldDays bool
}

func NewHitCounter(pool *pgxpool.Pool) *HitCounter {
	return &HitCounter{pool: pool, counts: map[uuid.UUID]int64{}}
}

// KeepDaysForArchive leaves old daily hit rows to the archive job.
func (h *HitCounter) KeepDaysForArchive() *HitCounter {
	h.keepOldDays = true
	return h
}

// RecordHit counts one visit to the redirect with id.
func (h *HitCounter) RecordHit(id uuid.UUID) {
	if id == uuid.Nil {
		return
	}
	h.mu.Lock()
	h.counts[id]++
	h.mu.Unlock()
}

// Flush writes the counted hits to today's rows and prunes rows older than 30
// days. Hits for a redirect deleted since are dropped; on a failed write the
// counts are kept for the next flush.
func (h *HitCounter) Flush(ctx context.Context) error {
	h.mu.Lock()
	counts := h.counts
	h.counts = map[uuid.UUID]int64{}
	h.mu.Unlock()
	if len(counts) > 0 {
		ids := make([]uuid.UUID, 0, len(counts))
		hits := make([]int64, 0, len(counts))
		for id, n := range counts {
			ids = append(ids, id)
			hits = append(hits, n)
		}
		_, err := h.pool.Exec(ctx, `INSERT INTO redirect_hit_days (redirect_id, day, hits)
			SELECT t.id, current_date, t.n FROM unnest($1::uuid[], $2::bigint[]) AS t(id, n)
			WHERE EXISTS (SELECT 1 FROM redirects r WHERE r.id = t.id)
			ON CONFLICT (redirect_id, day) DO UPDATE SET hits = redirect_hit_days.hits + EXCLUDED.hits`, ids, hits)
		if err != nil {
			h.mu.Lock()
			for id, n := range counts {
				h.counts[id] += n
			}
			h.mu.Unlock()
			return err
		}
	}
	if h.keepOldDays {
		return nil
	}
	_, err := h.pool.Exec(ctx, `DELETE FROM redirect_hit_days WHERE day <= current_date - 30`)
	return err
}

// Run flushes every interval until ctx ends, then flushes once more. Errors go
// to report.
func (h *HitCounter) Run(ctx context.Context, interval time.Duration, report func(error)) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			final, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			if err := h.Flush(final); err != nil {
				report(err)
			}
			return
		case <-ticker.C:
			if err := h.Flush(ctx); err != nil && ctx.Err() == nil {
				report(err)
			}
		}
	}
}
