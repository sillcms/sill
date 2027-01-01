package netaccess

import (
	"context"
	"net/netip"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Attempt struct {
	Address string
	Kind    string
	Subject string
	At      time.Time
	Blocked bool
	Reason  string
}

type attemptKey struct{ Address, Kind, Subject, Day, Reason string }
type attemptCount struct {
	Address string    `json:"address"`
	Kind    string    `json:"kind"`
	Subject string    `json:"subject"`
	Day     string    `json:"day"`
	Reason  string    `json:"reason"`
	Count   int64     `json:"count"`
	Blocked int64     `json:"blocked_count"`
	LastAt  time.Time `json:"last_at"`
}

type Counter struct {
	pool     *pgxpool.Pool
	mu       sync.Mutex
	flush    sync.Mutex
	attempts map[attemptKey]attemptCount
	unnamed  int
	named    int
	subjects map[string]int
	used     map[string]time.Time
}

func NewCounter(pool *pgxpool.Pool) *Counter {
	return &Counter{pool: pool, attempts: make(map[attemptKey]attemptCount), subjects: make(map[string]int), used: make(map[string]time.Time)}
}

// AttemptAddress is the address an attempt is counted under. A caller usually
// holds a whole IPv6 /64, and could fill the table by changing addresses in it.
func AttemptAddress(address string) string {
	addr, err := netip.ParseAddr(address)
	if err != nil {
		return address
	}
	addr = addr.WithZone("").Unmap()
	if addr.Is4() {
		return addr.String()
	}
	return netip.PrefixFrom(addr, 64).Masked().String()
}

func (c *Counter) Record(a Attempt) {
	c.mu.Lock()
	defer c.mu.Unlock()
	key := attemptKey{AttemptAddress(a.Address), a.Kind, a.Subject, a.At.UTC().Format("2006-01-02"), a.Reason}
	if key.Reason == "" {
		key.Reason = "network"
	}
	key = c.place(key)
	n := c.attempts[key]
	n.Address, n.Kind, n.Subject, n.Day, n.Reason = key.Address, key.Kind, key.Subject, key.Day, key.Reason
	n.Count++
	if a.Blocked {
		n.Blocked++
	}
	if a.At.After(n.LastAt) {
		n.LastAt = a.At
	}
	c.attempts[key] = n
}

func (c *Counter) place(key attemptKey) attemptKey {
	if _, exists := c.attempts[key]; exists || key.Address == "other" {
		return key
	}
	count, limit := &c.unnamed, 899
	if key.Subject != "" {
		count, limit = &c.named, 100
	}
	// One name gets a fifth of the room, so it can't push the others out.
	if *count >= limit || key.Subject != "" && c.subjects[key.Subject] >= 20 {
		return attemptKey{"other", "other", "", "1970-01-01", key.Reason}
	}
	*count++
	if key.Subject != "" {
		c.subjects[key.Subject]++
	}
	return key
}

func (c *Counter) Used(id string, at time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.used[id]; !exists && len(c.used) >= 100 {
		return
	}
	if at.After(c.used[id]) {
		c.used[id] = at
	}
}

func (c *Counter) Pending() int { c.mu.Lock(); defer c.mu.Unlock(); return len(c.attempts) }

func (c *Counter) Flush(ctx context.Context) error {
	c.flush.Lock()
	defer c.flush.Unlock()
	c.mu.Lock()
	attempts, used := c.attempts, c.used
	c.attempts, c.used = make(map[attemptKey]attemptCount), make(map[string]time.Time)
	c.unnamed, c.named, c.subjects = 0, 0, make(map[string]int)
	c.mu.Unlock()
	rows := make([]attemptCount, 0, len(attempts))
	for _, count := range attempts {
		rows = append(rows, count)
	}
	err := pgx.BeginFunc(ctx, c.pool, func(tx pgx.Tx) error {
		if len(rows) > 0 {
			if _, err := tx.Exec(ctx, `LOCK TABLE network_access_attempts IN EXCLUSIVE MODE`); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `WITH incoming AS (
				SELECT * FROM jsonb_to_recordset($1::jsonb) AS x(address text, kind text, subject text, day date, reason text, count bigint, blocked_count bigint, last_at timestamptz)
			), marked AS (
				SELECT i.*, EXISTS(SELECT 1 FROM network_access_attempts a WHERE (a.address,a.kind,a.subject,a.day,a.reason)=(i.address,i.kind,i.subject,i.day,i.reason)) AS present FROM incoming i
			), shared AS (
				SELECT *, NOT present AND address <> 'other' AND (subject = '' OR
					row_number() OVER (PARTITION BY subject, present, address = 'other' ORDER BY address,kind,day,reason)
					+ (SELECT count(*) FROM network_access_attempts a WHERE a.subject = marked.subject) <= 100) AS wants_row FROM marked
			), ranked AS (
				SELECT *, sum(CASE WHEN wants_row THEN 1 ELSE 0 END) OVER (PARTITION BY (subject <> '') ORDER BY address,kind,subject,day,reason) AS new_number FROM shared
			), placed AS (
				SELECT *, present OR address = 'other' OR wants_row AND new_number <= least(
					CASE WHEN subject = ''
						THEN 8999-(SELECT count(*) FROM network_access_attempts WHERE address <> 'other' AND subject = '')
						ELSE 1000-(SELECT count(*) FROM network_access_attempts WHERE address <> 'other' AND subject <> '') END,
					9999-(SELECT count(*) FROM network_access_attempts WHERE address <> 'other')) AS fits FROM ranked
			), grouped AS (
				SELECT CASE WHEN fits THEN address ELSE 'other' END AS address,
				CASE WHEN fits THEN kind ELSE 'other' END AS kind,
				CASE WHEN fits THEN subject ELSE '' END AS subject,
				CASE WHEN fits THEN day ELSE DATE '1970-01-01' END AS day,
				reason,
				sum(count) AS count, sum(blocked_count) AS blocked_count, max(last_at) AS last_at FROM placed GROUP BY 1,2,3,4,5
			) INSERT INTO network_access_attempts(address,kind,subject,day,reason,count,blocked_count,last_at)
			SELECT address,kind,subject,day,reason,count,blocked_count,last_at FROM grouped
			ON CONFLICT(address,kind,subject,day,reason) DO UPDATE SET count=network_access_attempts.count+EXCLUDED.count,
			blocked_count=network_access_attempts.blocked_count+EXCLUDED.blocked_count,last_at=greatest(network_access_attempts.last_at,EXCLUDED.last_at)`, rows)
			if err != nil {
				return err
			}
		}
		if len(used) > 0 {
			_, err := tx.Exec(ctx, `UPDATE network_access SET networks = (SELECT coalesce(jsonb_agg(
				CASE WHEN $1::jsonb ? (n->>'id') THEN jsonb_set(n, '{last_used_at}', to_jsonb(greatest(coalesce((n->>'last_used_at')::timestamptz, '-infinity'::timestamptz), ($1::jsonb->>(n->>'id'))::timestamptz))) ELSE n END), '[]'::jsonb)
				FROM jsonb_array_elements(networks) n) WHERE id`, used)
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		c.mu.Lock()
		for key, n := range attempts {
			key = c.place(key)
			current := c.attempts[key]
			current.Address, current.Kind, current.Subject, current.Day, current.Reason = key.Address, key.Kind, key.Subject, key.Day, key.Reason
			current.Count += n.Count
			current.Blocked += n.Blocked
			if n.LastAt.After(current.LastAt) {
				current.LastAt = n.LastAt
			}
			c.attempts[key] = current
		}
		for id, at := range used {
			if len(c.used) < 100 && at.After(c.used[id]) {
				c.used[id] = at
			}
		}
		c.mu.Unlock()
	}
	return err
}

// Run flushes every interval until ctx ends, then flushes once more. Errors go
// to report.
func (c *Counter) Run(ctx context.Context, interval time.Duration, report func(error)) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			final, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			if err := c.Flush(final); err != nil && report != nil {
				report(err)
			}
			return
		case <-ticker.C:
			if err := c.Flush(ctx); err != nil && ctx.Err() == nil && report != nil {
				report(err)
			}
		}
	}
}
