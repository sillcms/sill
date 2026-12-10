package auth

import (
	"context"
	"errors"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// lockedOut reports whether the email has failed enough password sign-ins
// since its last success, within the lockout window, to be held back. It
// counts by email rather than account so unknown addresses lock too.
func (s *Store) lockedOut(ctx context.Context, email string) (bool, error) {
	var locked bool
	err := s.pool.QueryRow(ctx, `SELECT count(*) >= p.lockout_attempts
		FROM password_policy p
		JOIN login_history h ON h.email = $1 AND NOT h.success AND h.method = 'password'
			AND h.created_at > now() - make_interval(mins => p.lockout_minutes)
			AND h.created_at > COALESCE((SELECT max(ok.created_at) FROM login_history ok
				WHERE ok.email = $1 AND ok.success), '-infinity')
		WHERE p.id AND p.lockout_attempts > 0
		GROUP BY p.lockout_attempts`, email).Scan(&locked)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return locked, err
}

// ChangePassword sets a new password for a user who has already proved the
// current one, then signs out every other session and OAuth token of the user
// and drops any reset link still outstanding. currentSessionID stays signed in.
func (s *Store) ChangePassword(ctx context.Context, userID, currentSessionID uuid.UUID, password string) error {
	var owner PasswordOwner
	err := s.pool.QueryRow(ctx, `SELECT name, email FROM users WHERE id = $1`, userID).Scan(&owner.Name, &owner.Email)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if err := s.validateNewPassword(ctx, password, owner); err != nil {
		return err
	}
	hashed, err := hashPassword(password)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE users SET password_hash = $2, password_changed_at = now(), updated_at = now() WHERE id = $1`, userID, hashed); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM admin_sessions WHERE user_id = $1 AND id <> $2`, userID, currentSessionID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM oauth_access_tokens WHERE user_id = $1`, userID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM oauth_refresh_tokens WHERE user_id = $1`, userID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM password_reset_tokens WHERE user_id = $1`, userID); err != nil {
			return err
		}
		return nil
	})
}

// RequestPasswordReset queues a reset email for whoever owns email. The job
// looks the address up, so the request does the same work, and takes the same
// time, whether or not an account exists. It returns
// ErrEmailDeliveryUnavailable when no mailer is configured.
func (s *Store) RequestPasswordReset(ctx context.Context, email string) error {
	if s.emailJobs == nil {
		return ErrEmailDeliveryUnavailable
	}
	email = normalizeEmail(email)
	if len(email) > 254 || !strings.Contains(email, "@") {
		return nil
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		_, err := s.emailJobs.InsertTx(ctx, tx, PasswordResetMailArgs{Email: email}, nil)
		return err
	})
}
