package botauth

import (
	"context"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// How the front door treated a verified bot's request.
const (
	TreatmentServed      = "served"
	TreatmentRateLimited = "rate_limited"
	TreatmentRefused     = "refused"
)

const (
	// A bot picks its own key ids, so the unflushed set is bounded.
	maxPendingBots = 1000
	seenRetention  = 30 * 24 * time.Hour
	maxSeenAgent   = 253
	maxSeenKeyID   = 256
)

// SeenBot is one row of signed_bots.
type SeenBot struct {
	KeyID         string    `json:"key_id"`
	Agent         string    `json:"agent"`
	FirstSeen     time.Time `json:"first_seen"`
	LastSeen      time.Time `json:"last_seen"`
	Count         int64     `json:"count"`
	LastTreatment string    `json:"last_treatment"`
}

type pendingBot struct {
	agent     string
	count     int64
	firstSeen time.Time
	lastSeen  time.Time
	treatment string
}

// SeenStore counts verified bots in memory and writes them to signed_bots in
// one statement per flush, so serving a visitor never waits on the database.
type SeenStore struct {
	pool    *pgxpool.Pool
	now     func() time.Time
	mu      sync.Mutex
	pending map[string]pendingBot
}

func NewSeenStore(pool *pgxpool.Pool) *SeenStore {
	return &SeenStore{pool: pool, now: time.Now, pending: map[string]pendingBot{}}
}

// Record counts one request from a verified bot. It never blocks on the
// database and never fails.
func (s *SeenStore) Record(bot Bot, treatment string) {
	if bot.KeyID == "" || len(bot.KeyID) > maxSeenKeyID || len(bot.Agent) > maxSeenAgent {
		return
	}
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.pending[bot.KeyID]
	if !ok {
		if len(s.pending) >= maxPendingBots {
			return
		}
		p.firstSeen = now
	}
	p.agent, p.treatment, p.lastSeen = bot.Agent, treatment, now
	p.count++
	s.pending[bot.KeyID] = p
}

// Flush adds the counted requests to signed_bots and deletes rows not seen for
// 30 days. On a failed write the counts are kept for the next flush.
func (s *SeenStore) Flush(ctx context.Context) error {
	s.mu.Lock()
	batch := s.pending
	s.pending = map[string]pendingBot{}
	s.mu.Unlock()
	if len(batch) > 0 {
		n := len(batch)
		ids, agents, first, last := make([]string, 0, n), make([]string, 0, n), make([]time.Time, 0, n), make([]time.Time, 0, n)
		counts, treatments := make([]int64, 0, n), make([]string, 0, n)
		for id, p := range batch {
			ids, agents, first, last = append(ids, id), append(agents, p.agent), append(first, p.firstSeen), append(last, p.lastSeen)
			counts, treatments = append(counts, p.count), append(treatments, p.treatment)
		}
		_, err := s.pool.Exec(ctx, `INSERT INTO signed_bots (key_id, agent, first_seen, last_seen, hits, last_treatment)
			SELECT * FROM unnest($1::text[], $2::text[], $3::timestamptz[], $4::timestamptz[], $5::bigint[], $6::text[])
			ON CONFLICT (key_id) DO UPDATE SET agent = EXCLUDED.agent,
				last_seen = GREATEST(signed_bots.last_seen, EXCLUDED.last_seen),
				hits = signed_bots.hits + EXCLUDED.hits,
				last_treatment = EXCLUDED.last_treatment`, ids, agents, first, last, counts, treatments)
		if err != nil {
			s.restore(batch)
			return err
		}
	}
	_, err := s.pool.Exec(ctx, `DELETE FROM signed_bots WHERE last_seen < $1`, s.now().Add(-seenRetention))
	return err
}

func (s *SeenStore) restore(batch map[string]pendingBot) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, old := range batch {
		cur, ok := s.pending[id]
		if !ok {
			if len(s.pending) >= maxPendingBots {
				continue
			}
			s.pending[id] = old
			continue
		}
		cur.count += old.count
		cur.firstSeen = old.firstSeen
		s.pending[id] = cur
	}
}

// Run flushes every interval until ctx ends, then flushes once more. Errors go
// to report.
func (s *SeenStore) Run(ctx context.Context, interval time.Duration, report func(error)) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			final, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			if err := s.Flush(final); err != nil {
				report(err)
			}
			return
		case <-ticker.C:
			if err := s.Flush(ctx); err != nil && ctx.Err() == nil {
				report(err)
			}
		}
	}
}

// List returns the bots seen in the last 30 days, most recent first.
func (s *SeenStore) List(ctx context.Context, limit int) ([]SeenBot, error) {
	rows, err := s.pool.Query(ctx, `SELECT key_id, agent, first_seen, last_seen, hits, last_treatment
		FROM signed_bots ORDER BY last_seen DESC, key_id LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SeenBot{}
	for rows.Next() {
		var b SeenBot
		if err := rows.Scan(&b.KeyID, &b.Agent, &b.FirstSeen, &b.LastSeen, &b.Count, &b.LastTreatment); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}
