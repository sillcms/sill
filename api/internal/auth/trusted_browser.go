package auth

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/db"
)

// TrustedBrowserLifetime is how long a browser skips the second step after its
// user asked for it. Signing in does not extend it.
const TrustedBrowserLifetime = 30 * 24 * time.Hour

// maxTrustedBrowsers is how many one person can have: few enough that the list on
// Account security shows them all.
const maxTrustedBrowsers = 50

// TrustedBrowser is the safe API view of one browser that skips the second step
// of its user's password sign-in.
type TrustedBrowser struct {
	ID         uuid.UUID  `json:"id"`
	Current    bool       `json:"current"`
	Device     string     `json:"device"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
	ExpiresAt  time.Time  `json:"expires_at"`
}

// trustHolds matches a trusted browser b that skips the second step of its user
// under two_factor_policy tp. Everything else that ends trust deletes the row
// (see endTrust).
var trustHolds = `(tp.allow_trusted_browsers AND b.expires_at > now() AND ` + notRestored("b.created_at") + `)`

// useTrustedBrowser reports whether token lets userID skip the second step, and
// records the use. Only a sign-in whose password was right may call it, in the
// transaction that starts the session and with the user's row locked: whatever
// ends the trust of one user locks that row first. The lock on session_policy
// makes a sign-in wait for PutTwoFactorPolicy, which deletes trusted browsers
// after it locked that row. Expired sessions go before the browser row, the order
// of a sign-in that trusts a new browser.
func (s *Store) useTrustedBrowser(ctx context.Context, tx pgx.Tx, userID uuid.UUID, token string) (bool, error) {
	if !validHex64(token) {
		return false, nil
	}
	if err := lockPolicies(ctx, tx); err != nil {
		return false, err
	}
	if err := s.deleteExpiredSessions(ctx, tx, userID); err != nil {
		return false, err
	}
	hash := HashToken(token)
	tag, err := tx.Exec(ctx, `UPDATE trusted_browsers b SET last_used_at = now() FROM two_factor_policy tp
		WHERE tp.id AND b.token_hash = $1 AND b.user_id = $2 AND `+trustHolds, hash[:], userID)
	return tag.RowsAffected() == 1, err
}

// lockPolicies makes the rules for signing in stay as they are until tx ends:
// PutSessionPolicy and PutTwoFactorPolicy start with a lock on this row that
// conflicts. A sign-in takes it after the lock on the user and before any session
// or trusted browser.
func lockPolicies(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `SELECT 1 FROM session_policy WHERE id FOR SHARE`)
	return err
}

// trustBrowser makes the browser of a sign-in that just used a second step skip
// it from now on and sets its token in res. The oldest ones above
// maxTrustedBrowsers end. It does nothing while the site does not allow it. The
// caller holds the locks of useTrustedBrowser and knows since then that the second
// step counts. It is the last thing a transaction does, because it makes two
// sign-ins of one person wait for each other: they share the lock on the user.
func trustBrowser(ctx context.Context, tx pgx.Tx, userID uuid.UUID, meta LoginMetadata, res *LoginResult) error {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('trusted_browsers:' || $1::text, 0))`, userID); err != nil {
		return err
	}
	token, err := randomHex()
	if err != nil {
		return err
	}
	id, err := db.NewID()
	if err != nil {
		return err
	}
	hash := HashToken(token)
	rows, err := tx.Query(ctx, `INSERT INTO trusted_browsers (id, user_id, token_hash, user_agent, expires_at)
		SELECT $1, $2, $3, $4, now() + make_interval(secs => $5) FROM two_factor_policy tp
		WHERE tp.id AND tp.allow_trusted_browsers RETURNING expires_at`,
		id, userID, hash[:], meta.UserAgent, TrustedBrowserLifetime.Seconds())
	if err != nil {
		return err
	}
	expires, err := pgx.CollectRows(rows, pgx.RowTo[time.Time])
	if err != nil || len(expires) == 0 {
		return err
	}
	res.TrustedBrowserToken, res.TrustedBrowserExpires = token, expires[0]
	return deleteTrustedBrowsers(ctx, tx, `id IN (SELECT id FROM trusted_browsers WHERE user_id = $1
		ORDER BY created_at DESC, id DESC OFFSET $2)`, userID, maxTrustedBrowsers)
}

// endTrust deletes every trusted browser of userID and ends the proofs of the
// second step, whether or not a browser is left. A change that ends the trust
// calls it with the user's row locked, after it deleted the user's sessions.
func endTrust(ctx context.Context, tx pgx.Tx, userID uuid.UUID) error {
	if err := endSecondStepProofs(ctx, tx, userID); err != nil {
		return err
	}
	return deleteTrustedBrowsers(ctx, tx, `user_id = $1`, userID)
}

func endSecondStepProofs(ctx context.Context, tx pgx.Tx, userID uuid.UUID) error {
	_, err := tx.Exec(ctx, `UPDATE admin_sessions SET second_step_at = NULL
		WHERE user_id = $1 AND second_step_at IS NOT NULL`, userID)
	return err
}

// deleteTrustedBrowsers locks the rows in one order, so that two deletes of
// several rows at once cannot deadlock, and the sessions before the browsers, as
// signing somebody out does. The proofs made under that trust end with it; one
// made after the trust had expired does not.
func deleteTrustedBrowsers(ctx context.Context, tx pgx.Tx, where string, args ...any) error {
	if _, err := tx.Exec(ctx, `WITH going AS (SELECT user_id, expires_at FROM trusted_browsers WHERE `+where+`)
		UPDATE admin_sessions s SET second_step_at = NULL WHERE s.second_step_at IS NOT NULL AND EXISTS
			(SELECT FROM going WHERE going.user_id = s.user_id AND (going.expires_at > now() OR s.second_step_at < going.expires_at))`,
		args...); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `DELETE FROM trusted_browsers WHERE id IN (
		SELECT id FROM trusted_browsers WHERE `+where+` ORDER BY id FOR UPDATE)`, args...)
	return err
}

// ListTrustedBrowsers returns the browsers that skip the user's second step,
// newest first. current is the token of the browser that asks, if it has one.
func (s *Store) ListTrustedBrowsers(ctx context.Context, userID uuid.UUID, current string, limit, offset int) ([]TrustedBrowser, error) {
	hash := HashToken(current)
	rows, err := s.pool.Query(ctx, `SELECT b.id, b.token_hash = $2, b.user_agent, b.created_at, b.last_used_at, b.expires_at
		FROM trusted_browsers b JOIN two_factor_policy tp ON tp.id
		WHERE b.user_id = $1 AND `+trustHolds+`
		ORDER BY b.created_at DESC, b.id DESC LIMIT $3 OFFSET $4`, userID, hash[:], limit, offset)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (TrustedBrowser, error) {
		var b TrustedBrowser
		var agent string
		err := row.Scan(&b.ID, &b.Current, &agent, &b.CreatedAt, &b.LastUsedAt, &b.ExpiresAt)
		b.Device = DeviceLabel(agent)
		return b, err
	})
}

// RemoveTrustedBrowser ends the trust of one of the user's browsers. Another
// user's id is ErrNotFound, like one that does not exist.
func (s *Store) RemoveTrustedBrowser(ctx context.Context, userID, id uuid.UUID) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT 1 FROM users WHERE id = $1 FOR NO KEY UPDATE`, userID); err != nil {
			return err
		}
		if err := endSecondStepProofs(ctx, tx, userID); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `DELETE FROM trusted_browsers WHERE id = $1 AND user_id = $2`, id, userID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return nil
	})
}

// RemoveTrustedBrowsers ends the trust of every browser of the user.
func (s *Store) RemoveTrustedBrowsers(ctx context.Context, userID uuid.UUID) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT 1 FROM users WHERE id = $1 FOR NO KEY UPDATE`, userID); err != nil {
			return err
		}
		return endTrust(ctx, tx, userID)
	})
}
