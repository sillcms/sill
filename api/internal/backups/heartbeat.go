package backups

import (
	"context"
	"os"
	"strconv"
	"strings"
	"time"
)

// HeartbeatInterval is how often a running API server refreshes its row in
// server_heartbeats.
const HeartbeatInterval = 15 * time.Second

// heartbeatFresh is how recent another server's heartbeat must be for a
// restore to count it as running: two intervals, so one late beat is not
// mistaken for a stopped server.
const heartbeatFresh = 2 * HeartbeatInterval

// heartbeatForget is how old a heartbeat gets before it is deleted; a server
// that stopped without a clean exit leaves its row behind.
const heartbeatForget = 24 * time.Hour

// Heartbeat records this server as running until ctx ends, then deletes its
// row so a restore need not wait for it to go stale. report receives errors
// that do not stop the loop.
func (s *Store) Heartbeat(ctx context.Context, report func(error)) {
	host, _ := os.Hostname() // the name only labels the row in a refusal
	ticker := time.NewTicker(HeartbeatInterval)
	defer ticker.Stop()
	for {
		if err := s.beat(ctx, host); err != nil && ctx.Err() == nil {
			report(err)
		}
		select {
		case <-ctx.Done():
			final, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			if _, err := s.pool.Exec(final, `DELETE FROM server_heartbeats WHERE id = $1`, s.instance); err != nil {
				report(err)
			}
			return
		case <-ticker.C:
		}
	}
}

func (s *Store) beat(ctx context.Context, host string) error {
	if _, err := s.pool.Exec(ctx, `INSERT INTO server_heartbeats (id, hostname) VALUES ($1, $2)
		ON CONFLICT (id) DO UPDATE SET last_seen = now()`, s.instance, host); err != nil {
		return err
	}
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
