package backups

import (
	"context"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const heartbeatTimeout = 5 * time.Second
const serverMembershipLockKey int64 = 0x636d735f737276

func (s *Store) RegisterHeartbeat(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, heartbeatTimeout)
	defer cancel()
	host, _ := os.Hostname()
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, serverMembershipLockKey); err != nil {
			return err
		}
		var fenced bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM restore_drills WHERE fenced)`).Scan(&fenced); err != nil {
			return err
		}
		if fenced {
			return ErrFenced
		}
		_, err := tx.Exec(ctx, `INSERT INTO server_heartbeats (id, hostname, last_seen) VALUES ($1, $2, clock_timestamp())
			ON CONFLICT (id) DO UPDATE SET last_seen = clock_timestamp()`, s.instance, host)
		return err
	})
}

// HeartbeatInterval is how often a running API server refreshes its row in
// server_heartbeats.
const HeartbeatInterval = 5 * time.Second

// heartbeatFresh is how recent another server's heartbeat must be for a
// restore to count it as running.
const heartbeatFresh = 30 * time.Second

// heartbeatForget is how old a heartbeat gets before it is deleted; a server
// that stopped without a clean exit leaves its row behind.
const heartbeatForget = 24 * time.Hour

type heartbeatTiming struct {
	interval time.Duration // between successful refreshes
	retry    time.Duration // after a failed refresh
	timeout  time.Duration // for each statement
	// budget is how long after the last successful refresh was sent a failure
	// is reported. The last retry ends by budget + retry + timeout, which must
	// come before the row stops counting as fresh.
	budget time.Duration
}

var defaultHeartbeat = heartbeatTiming{
	interval: HeartbeatInterval,
	retry:    time.Second,
	timeout:  heartbeatTimeout,
	budget:   heartbeatFresh - heartbeatTimeout - 5*time.Second,
}

// Heartbeat records this server as running until ctx ends, then deletes its
// row so a restore need not wait for it to go stale. A failed refresh is
// retried, and report gets the error once no refresh has succeeded for long
// enough that the row may soon stop counting as fresh. A returned error means
// the final row deletion failed.
func (s *Store) Heartbeat(ctx context.Context, report func(error)) error {
	return s.heartbeat(ctx, report, defaultHeartbeat)
}

func (s *Store) heartbeat(ctx context.Context, report func(error), t heartbeatTiming) error {
	host, _ := os.Hostname() // the name only labels the row in a refusal
	// RegisterHeartbeat, called just before, sent its row at most one
	// timeout ago.
	lastSent := time.Now().Add(-t.timeout)
	for {
		sent := time.Now()
		err := s.refresh(ctx, host, t.timeout)
		wait := t.interval
		switch {
		case err == nil:
			lastSent = sent
			if err := s.forgetStopped(ctx, t.timeout); err != nil && ctx.Err() == nil {
				slog.WarnContext(ctx, "forget stopped servers", "event", "backups.heartbeat_forget_failed", "err", err)
			}
		case ctx.Err() == nil:
			wait = t.retry
			if time.Since(lastSent) >= t.budget {
				report(err)
			}
		}
		select {
		case <-ctx.Done():
			final, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			_, err := s.pool.Exec(final, `DELETE FROM server_heartbeats WHERE id = $1`, s.instance)
			return err
		case <-time.After(wait):
		}
	}
}

// refresh reads whether a restore replaces the database, refuses or accepts reads
// accordingly, and only then writes the heartbeat. last_seen is the time of that
// look, not of the write: stopReads takes a last_seen after its own start as proof
// that this server refuses reads.
func (s *Store) refresh(ctx context.Context, host string, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	looked, err := s.followRestore(ctx)
	if err != nil {
		return err
	}
	_, err = s.pool.Exec(ctx, `INSERT INTO server_heartbeats (id, hostname, last_seen) VALUES ($1, $2, $3)
		ON CONFLICT (id) DO UPDATE SET last_seen = $3`, s.instance, host, looked)
	return err
}

// followRestore refuses or accepts reads by whether a restore replaces the
// database, and returns when it looked.
func (s *Store) followRestore(ctx context.Context) (time.Time, error) {
	s.readsMu.Lock()
	defer s.readsMu.Unlock()
	looked, replacing, err := s.lookForRestore(ctx, uuid.Nil)
	if err != nil {
		return time.Time{}, err
	}
	// The server that runs a restore knows better than a no that may be from just
	// before it. A yes can also be about another server's restore.
	if replacing || !s.restoring.Load() {
		s.readsStopped.Store(replacing)
	}
	return looked, nil
}

func (s *Store) forgetStopped(ctx context.Context, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	_, err := s.pool.Exec(ctx, `DELETE FROM server_heartbeats WHERE last_seen < now() - make_interval(secs => $1)`,
		heartbeatForget.Seconds())
	return err
}

// otherServers says which other API servers are running, as a restore
// problem, or returns "" when this server is the only one.
func (s *Store) otherServers(ctx context.Context, q querier) (string, error) {
	var hosts []string
	if err := q.QueryRow(ctx, `SELECT coalesce(array_agg(hostname ORDER BY hostname), '{}') FROM server_heartbeats
		WHERE id <> $1 AND last_seen > now() - make_interval(secs => $2)`, s.instance, heartbeatFresh.Seconds()).Scan(&hosts); err != nil {
		return "", err
	}
	if len(hosts) == 0 {
		return "", nil
	}
	running := "another API server is running"
	if len(hosts) > 1 {
		running = strconv.Itoa(len(hosts)) + " other API servers are running"
	}
	return running + " (" + strings.Join(hosts, ", ") + "); stop them first, or restore with force", nil
}
