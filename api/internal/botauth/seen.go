package botauth

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// How the front door treated a verified bot's request.
const (
	TreatmentServed      = "served"
	TreatmentRateLimited = "rate_limited"
	TreatmentRefused     = "refused"
	// TreatmentError: the handler failed with an error that is not an HTTP status.
	TreatmentError = "error"
)

const (
	// A bot picks its own key ids, so everything not yet stored (the pending
	// bots and the batch being written or waiting for a retry) is bounded.
	maxUnsavedBots = 1000
	// maxSeenRows bounds the table: bots seen once go first, then the oldest
	// last_seen.
	maxSeenRows = 10000
	// maxHostBots bounds the bots of one directory host, unsaved and in the
	// table, so one host that keeps changing keys cannot fill the record. A
	// directory lists at most maxDirectoryKeys keys at a time.
	// The totals already bound a registrable domain spread over many hosts, so the cap stays per host.
	maxHostBots    = maxDirectoryKeys
	seenRetention  = 30 * 24 * time.Hour
	flushRetention = 24 * time.Hour
	// idlePrune is how often a store with nothing to write still prunes.
	idlePrune = time.Hour
	// A failed batch is retried only this long after it was taken, well inside
	// flushRetention, so its receipt still exists when a retry lands.
	retryWindow  = time.Hour
	maxSeenAgent = 253
	maxSeenKeyID = 256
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

// botKey identifies a bot by its key directory host and key id, so a
// directory someone else hosts cannot reuse a real bot's key id.
type botKey struct{ agent, keyID string }

type pendingBot struct {
	count     int64
	firstSeen time.Time
	lastSeen  time.Time
	treatment string
}

// batch is a set of counts with an id, so writing it twice counts it once.
type batch struct {
	id    uuid.UUID
	taken time.Time
	items map[botKey]pendingBot
}

// SeenStore counts verified bots in memory and writes them to signed_bots in
// one statement per flush, so serving a visitor never waits on the database.
type SeenStore struct {
	pool    *pgxpool.Pool
	now     func() time.Time
	flushMu sync.Mutex // one flush at a time; guards wrote and pruned
	wrote   bool       // a write since the last complete prune
	pruned  time.Time  // the last complete prune
	mu      sync.Mutex // guards pending and inflight; held only for map work
	pending map[botKey]pendingBot
	// inflight is the batch last handed to the database. It stays until a
	// write succeeds and is retried under the same id.
	inflight *batch
	// shared counts the bots in both pending and inflight, so the cap counts
	// each bot once.
	shared int
}

func NewSeenStore(pool *pgxpool.Pool) *SeenStore {
	return &SeenStore{pool: pool, now: time.Now, pending: map[botKey]pendingBot{}}
}

// Record counts one request from a verified bot. It never blocks on the
// database and never fails. A bot that is neither pending nor in flight and
// arrives while 1,000 distinct bots, or 16 of its directory host, are unsaved
// is dropped.
func (s *SeenStore) Record(bot Bot, treatment string) {
	if bot.KeyID == "" || len(bot.KeyID) > maxSeenKeyID || bot.Agent == "" || len(bot.Agent) > maxSeenAgent {
		return
	}
	now := s.now()
	k := botKey{bot.Agent, bot.KeyID}
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.pending[k]
	if !ok {
		var inFlight bool
		if s.inflight != nil {
			_, inFlight = s.inflight.items[k]
		}
		if !inFlight && (s.unsavedLocked() >= maxUnsavedBots || s.unsavedOfHostLocked(k.agent) >= maxHostBots) {
			return
		}
		if inFlight {
			s.shared++
		}
		p.firstSeen, p.lastSeen = now, now
	}
	// now was read before the lock, so an earlier request can get here second.
	if now.Before(p.firstSeen) {
		p.firstSeen = now
	}
	if !now.Before(p.lastSeen) {
		p.treatment, p.lastSeen = treatment, now
	}
	p.count++
	s.pending[k] = p
}

// unsavedLocked counts the distinct bots in pending and inflight. s.mu must be held.
func (s *SeenStore) unsavedLocked() int {
	n := len(s.pending) - s.shared
	if s.inflight != nil {
		n += len(s.inflight.items)
	}
	return n
}

// unsavedOfHostLocked counts the distinct bots of one directory host in pending
// and inflight. s.mu must be held.
func (s *SeenStore) unsavedOfHostLocked(agent string) int {
	n := 0
	for k := range s.pending {
		if k.agent == agent {
			n++
		}
	}
	if s.inflight != nil {
		for k := range s.inflight.items {
			if _, both := s.pending[k]; k.agent == agent && !both {
				n++
			}
		}
	}
	return n
}

// Flush adds the counted requests to signed_bots, then deletes rows not seen
// for 30 days and rows past the host and table caps. With nothing to write it
// prunes only once an hour. A batch whose write failed is
// retried under the same id by the next flush; the database records the id
// with the counts, so a write that did land is not added twice. The id is
// kept for a day, so a batch still unsaved an hour after it was taken is
// dropped rather than retried after its id may be gone.
func (s *SeenStore) Flush(ctx context.Context) error {
	s.flushMu.Lock()
	defer s.flushMu.Unlock()
	// The retried batch first, then what arrived since.
	for range 2 {
		b := s.takeBatch()
		if b == nil {
			break
		}
		if s.now().Sub(b.taken) > retryWindow {
			var hits int64
			for _, p := range b.items {
				hits += p.count
			}
			slog.WarnContext(ctx, "signed bots batch dropped", "event", "signed_bots.batch_dropped",
				"bots", len(b.items), "hits", hits)
			s.clearInflight()
			continue
		}
		if err := s.write(ctx, b); err != nil {
			return err
		}
		s.wrote = true
		s.clearInflight()
	}
	now := s.now()
	if !s.wrote && now.Sub(s.pruned) < idlePrune {
		return nil
	}
	if err := s.prune(ctx, now); err != nil {
		return err
	}
	s.wrote, s.pruned = false, now
	return nil
}

func (s *SeenStore) clearInflight() {
	s.mu.Lock()
	s.inflight, s.shared = nil, 0
	s.mu.Unlock()
}

// takeBatch returns the batch to write: the one still in flight, else the
// pending counts moved into a new batch. Swapping the map keeps the lock short.
func (s *SeenStore) takeBatch() *batch {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.inflight == nil && len(s.pending) > 0 {
		s.inflight = &batch{id: uuid.New(), taken: now, items: s.pending}
		s.pending = map[botKey]pendingBot{}
	}
	return s.inflight
}

func (s *SeenStore) write(ctx context.Context, b *batch) error {
	n := len(b.items)
	agents, ids, first, last := make([]string, 0, n), make([]string, 0, n), make([]time.Time, 0, n), make([]time.Time, 0, n)
	counts, treatments := make([]int64, 0, n), make([]string, 0, n)
	for k, p := range b.items {
		agents, ids, first, last = append(agents, k.agent), append(ids, k.keyID), append(first, p.firstSeen), append(last, p.lastSeen)
		counts, treatments = append(counts, p.count), append(treatments, p.treatment)
	}
	// One statement: the batch id and the counts land together or not at all.
	// A batch id seen before adds nothing. A later last_seen decides the
	// treatment, so two front doors flushing out of order agree.
	_, err := s.pool.Exec(ctx, `WITH new_batch AS (
			INSERT INTO signed_bot_flushes (batch_id) VALUES ($1) ON CONFLICT DO NOTHING RETURNING batch_id)
		INSERT INTO signed_bots (agent, key_id, first_seen, last_seen, hits, last_treatment)
		SELECT u.* FROM unnest($2::text[], $3::text[], $4::timestamptz[], $5::timestamptz[], $6::bigint[], $7::text[])
			AS u(agent, key_id, first_seen, last_seen, hits, last_treatment)
		WHERE EXISTS (SELECT 1 FROM new_batch)
		ON CONFLICT (agent, key_id) DO UPDATE SET
			first_seen = LEAST(signed_bots.first_seen, EXCLUDED.first_seen),
			last_seen = GREATEST(signed_bots.last_seen, EXCLUDED.last_seen),
			hits = signed_bots.hits + EXCLUDED.hits,
			last_treatment = CASE WHEN EXCLUDED.last_seen >= signed_bots.last_seen
				THEN EXCLUDED.last_treatment ELSE signed_bots.last_treatment END`,
		b.id, agents, ids, first, last, counts, treatments)
	return err
}

// prune runs every delete even when an earlier one fails.
func (s *SeenStore) prune(ctx context.Context, now time.Time) error {
	_, expired := s.pool.Exec(ctx, `DELETE FROM signed_bots WHERE last_seen < $1`, now.Add(-seenRetention))
	// The next two deletes also match the last_seen they selected, so a row
	// another front door refreshes meanwhile is rechecked against its new
	// last_seen and kept.
	_, perHost := s.pool.Exec(ctx, `DELETE FROM signed_bots b USING (
			SELECT agent, key_id, last_seen, row_number() OVER (PARTITION BY agent ORDER BY last_seen DESC, key_id) AS n
			FROM signed_bots) old
			WHERE old.n > $1 AND b.agent = old.agent AND b.key_id = old.key_id AND b.last_seen = old.last_seen`, maxHostBots)
	_, overCap := s.pool.Exec(ctx, `DELETE FROM signed_bots b USING (
			SELECT agent, key_id, last_seen FROM signed_bots
			ORDER BY (hits > 1) DESC, last_seen DESC, agent, key_id OFFSET $1) old
			WHERE b.agent = old.agent AND b.key_id = old.key_id AND b.last_seen = old.last_seen`, maxSeenRows)
	_, receipts := s.pool.Exec(ctx, `DELETE FROM signed_bot_flushes WHERE at < $1`, now.Add(-flushRetention))
	return errors.Join(expired, perHost, overCap, receipts)
}

// Start runs Run in the background. The returned stop ends it and waits for the
// last flush, so call it after the front door has drained. It ignores its
// context: that flush has its own five seconds.
func (s *SeenStore) Start(interval time.Duration, report func(error)) (stop func(context.Context) error) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.Run(ctx, interval, report)
	}()
	return func(context.Context) error {
		cancel()
		<-done
		return nil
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

// List returns the bots seen in the last 30 days, most recent first. Rows
// older than that are hidden even before the next prune removes them.
func (s *SeenStore) List(ctx context.Context, limit int) ([]SeenBot, error) {
	rows, err := s.pool.Query(ctx, `SELECT key_id, agent, first_seen, last_seen, hits, last_treatment
		FROM signed_bots WHERE last_seen >= $2 ORDER BY last_seen DESC, agent, key_id LIMIT $1`, limit, s.now().Add(-seenRetention))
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
