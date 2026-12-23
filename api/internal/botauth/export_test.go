package botauth

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	MaxUnsavedBots = maxUnsavedBots
	MaxSeenRows    = maxSeenRows
	MaxHostBots    = maxHostBots
	RetryWindow    = retryWindow
)

func (s *SeenStore) SetPool(p *pgxpool.Pool)   { s.pool = p }
func (s *SeenStore) SetNow(f func() time.Time) { s.now = f }

// TakeBatch moves the pending counts into the in-flight batch, as a flush does.
func (s *SeenStore) TakeBatch() { s.takeBatch() }

// WriteInFlight writes the in-flight batch without clearing it, like a write
// whose answer was lost.
func (s *SeenStore) WriteInFlight(ctx context.Context) error { return s.write(ctx, s.inflight) }

func (s *SeenStore) InFlight() bool { return s.inflight != nil }

func (s *SeenStore) PendingLen() int { return len(s.pending) }

func (s *SeenStore) PendingCount(agent, keyID string) int64 {
	return s.pending[botKey{agent, keyID}].count
}
