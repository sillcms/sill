package settings

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/db"
	"gocms/api/internal/logging"
)

// DefaultCacheClearCooldown is the wait between manual cache clears.
const DefaultCacheClearCooldown = time.Minute

// CacheClearActor identifies the user who last cleared the page cache.
type CacheClearActor struct {
	ID    uuid.UUID `json:"id"`
	Name  string    `json:"name"`
	Email string    `json:"email"`
}

// CacheStatus reports when the site cache was last cleared manually and by whom.
type CacheStatus struct {
	LastClearedAt *time.Time       `json:"last_cleared_at"`
	LastClearedBy *CacheClearActor `json:"last_cleared_by"`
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

// CacheClearCooldownDuration returns the active wait between manual cache clears.
func (s *Store) CacheClearCooldownDuration() time.Duration {
	if s.CacheClearCooldown > 0 {
		return s.CacheClearCooldown
	}
	return DefaultCacheClearCooldown
}

// CacheStatus reads when the site cache was last cleared manually and by whom.
// Both fields are nil until the cache has been cleared at least once.
func (s *Store) CacheStatus(ctx context.Context) (CacheStatus, error) {
	return readCacheStatus(ctx, s.pool)
}

// ClearCache records the clear with actor and publishes the "site" tag inside
// the same transaction so the deploy pipeline purges every cached page. It
// returns CacheClearRateLimitError when called again before the cooldown elapses.
func (s *Store) ClearCache(ctx context.Context, actor uuid.UUID) (CacheStatus, error) {
	cooldown := s.CacheClearCooldownDuration()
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
			if elapsed := dbNow.Sub(*lastCleared); elapsed < cooldown {
				return CacheStatus{}, CacheClearRateLimitError{RetryAfter: cooldown - elapsed}
			}
		}
		var actorPtr *uuid.UUID
		if actor != uuid.Nil {
			actorPtr = &actor
		}
		if _, err := tx.Exec(ctx, `UPDATE cache_clear_state SET cleared_at = now(), cleared_by = $1 WHERE id = true`, actorPtr); err != nil {
			return CacheStatus{}, fmt.Errorf("record cache clear: %w", err)
		}
		if err := s.notify.PublicContentChangedTx(ctx, tx, []string{"site"}); err != nil {
			return CacheStatus{}, fmt.Errorf("queue cache clear: %w", err)
		}
		return readCacheStatus(ctx, tx)
	})
	if err != nil {
		return CacheStatus{}, err
	}
	logging.FromContext(ctx).InfoContext(ctx, "site cache cleared", "event", "cache.cleared", "actor_id", actor)
	return status, nil
}

func readCacheStatus(ctx context.Context, q querier) (CacheStatus, error) {
	var out CacheStatus
	var actorID *uuid.UUID
	var actorName, actorEmail *string
	err := q.QueryRow(ctx, `SELECT c.cleared_at, u.id, u.name, u.email
		FROM cache_clear_state c
		LEFT JOIN users u ON u.id = c.cleared_by
		WHERE c.id = true`).Scan(&out.LastClearedAt, &actorID, &actorName, &actorEmail)
	if errors.Is(err, pgx.ErrNoRows) {
		return CacheStatus{}, nil
	}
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
	return out, nil
}
