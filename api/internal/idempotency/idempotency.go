// Package idempotency stores admin create responses so clients can retry them
// safely. Responses carrying one-time credentials are marked complete without
// their bodies, so a retry cannot reveal them again.
package idempotency

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrBodyMismatch means a key was already used with a different request body.
var ErrBodyMismatch = errors.New("idempotency key used with a different body")

// ErrInProgress means another request with the same key has not finished yet.
var ErrInProgress = errors.New("idempotency key request is in progress")

// ErrNotReplayable means the first response is complete but carries a credential.
var ErrNotReplayable = errors.New("idempotent response carries a credential")

const leaseDuration = 5 * time.Minute

type Store struct {
	pool *pgxpool.Pool
}

// StoredResponse is the response data replayed for a matching key. Rate-limit
// headers are excluded because they describe one attempt's limiter state.
type StoredResponse struct {
	Status      int
	ContentType string
	Location    string
	Body        []byte
}

// Claim is the outcome of reserving an idempotency key. LeaseToken fences the
// reservation when Owned is true; when Owned is false and there is no error,
// Stored is the completed response to replay.
type Claim struct {
	Owned      bool
	LeaseToken uuid.UUID
	Stored     StoredResponse
}

func NewStore(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool}
}

// Begin reserves key for one request. When the key already has a completed
// response, Begin returns it in Claim.Stored with Owned false. An in-progress
// key whose five-minute lease expired can be taken over by the same request
// body.
func (s *Store) Begin(ctx context.Context, userID uuid.UUID, method, path, key string, bodyHash []byte) (Claim, error) {
	var claim Claim
	if _, err := s.pool.Exec(ctx, `DELETE FROM idempotency_keys WHERE expires_at <= now()`); err != nil {
		return claim, fmt.Errorf("delete expired idempotency keys: %w", err)
	}
	leaseToken := uuid.New()
	inserted, err := s.pool.Exec(ctx, `INSERT INTO idempotency_keys (user_id, method, path, key, body_hash, lease_token, locked_until)
		VALUES ($1, $2, $3, $4, $5, $6, now() + make_interval(secs => $7)) ON CONFLICT DO NOTHING`,
		userID, method, path, key, bodyHash, leaseToken, int32(leaseDuration/time.Second))
	if err != nil {
		return claim, fmt.Errorf("reserve idempotency key: %w", err)
	}
	if inserted.RowsAffected() == 1 {
		claim.Owned = true
		claim.LeaseToken = leaseToken
		return claim, nil
	}

	var status *int
	var responseBody []byte
	var existingHash []byte
	var replayable bool
	var leaseExpired bool
	err = s.pool.QueryRow(ctx, `SELECT body_hash, status, content_type, location, response_body, replayable, locked_until <= now() FROM idempotency_keys
		WHERE user_id = $1 AND method = $2 AND path = $3 AND key = $4`, userID, method, path, key).
		Scan(&existingHash, &status, &claim.Stored.ContentType, &claim.Stored.Location, &responseBody, &replayable, &leaseExpired)
	if errors.Is(err, pgx.ErrNoRows) {
		return claim, ErrInProgress
	}
	if err != nil {
		return claim, fmt.Errorf("load idempotency key: %w", err)
	}
	if string(existingHash) != string(bodyHash) {
		return claim, ErrBodyMismatch
	}
	if status == nil {
		if !leaseExpired {
			return claim, ErrInProgress
		}
		leaseToken = uuid.New()
		taken, err := s.pool.Exec(ctx, `UPDATE idempotency_keys SET lease_token = $5, locked_until = now() + make_interval(secs => $6)
			WHERE user_id = $1 AND method = $2 AND path = $3 AND key = $4 AND status IS NULL AND locked_until <= now()`,
			userID, method, path, key, leaseToken, int32(leaseDuration/time.Second))
		if err != nil {
			return claim, fmt.Errorf("take over idempotency key: %w", err)
		}
		if taken.RowsAffected() == 1 {
			claim.Owned = true
			claim.LeaseToken = leaseToken
			return claim, nil
		}
		return claim, ErrInProgress
	}
	if !replayable {
		return claim, ErrNotReplayable
	}
	claim.Stored.Status = *status
	claim.Stored.Body = responseBody
	return claim, nil
}

// Complete stores response for a reserved key. When replayable is false, the
// row is marked complete without the response body. The result is false when
// the caller no longer holds the lease.
func (s *Store) Complete(ctx context.Context, userID uuid.UUID, method, path, key string, leaseToken uuid.UUID, response StoredResponse, replayable bool) (bool, error) {
	return complete(ctx, s.pool, userID, method, path, key, leaseToken, response, replayable)
}

// execer runs a statement on the pool or inside a caller's transaction.
type execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

func complete(ctx context.Context, q execer, userID uuid.UUID, method, path, key string, leaseToken uuid.UUID, response StoredResponse, replayable bool) (bool, error) {
	body := response.Body
	location := response.Location
	if !replayable {
		body = nil
		location = ""
	}
	tag, err := q.Exec(ctx, `UPDATE idempotency_keys SET status = $6, content_type = $7, response_body = $8, replayable = $9, location = $10
		WHERE user_id = $1 AND method = $2 AND path = $3 AND key = $4 AND lease_token = $5`,
		userID, method, path, key, leaseToken, response.Status, response.ContentType, body, replayable, location)
	if err != nil {
		return false, fmt.Errorf("store idempotent response: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// Abandon releases a reservation whose request did not produce a response
// worth replaying. The result is false when the caller no longer holds the
// lease.
func (s *Store) Abandon(ctx context.Context, userID uuid.UUID, method, path, key string, leaseToken uuid.UUID) (bool, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM idempotency_keys
		WHERE user_id = $1 AND method = $2 AND path = $3 AND key = $4 AND lease_token = $5 AND status IS NULL`,
		userID, method, path, key, leaseToken)
	if err != nil {
		return false, fmt.Errorf("release idempotency key: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// DeleteExpired removes rows whose 24 hour retention has ended.
func (s *Store) DeleteExpired(ctx context.Context) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM idempotency_keys WHERE expires_at <= now()`)
	if err != nil {
		return fmt.Errorf("delete expired idempotency keys: %w", err)
	}
	return nil
}
