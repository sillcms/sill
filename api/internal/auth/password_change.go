package auth

import (
	"context"
	"errors"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// lockedOut reports whether the email has failed enough password sign-ins
// from ipAddress since its last success there, within the lockout window, to
// be held back. Failures count per email and client address, so an attacker
// who knows an administrator's email can only lock out their own address, not
// the administrator's. Unknown addresses lock too, so the reply does not reveal
// which emails have accounts.
func (s *Store) lockedOut(ctx context.Context, email, ipAddress string) (bool, error) {
	var locked bool
	err := s.pool.QueryRow(ctx, `SELECT count(*) >= p.lockout_attempts
		FROM password_policy p
		JOIN login_history h ON h.email = $1 AND h.ip_address = $2 AND NOT h.success AND h.method = 'password'
			AND h.created_at > now() - make_interval(mins => p.lockout_minutes)
			AND h.created_at > COALESCE((SELECT max(ok.created_at) FROM login_history ok
				WHERE ok.email = $1 AND ok.ip_address = $2 AND ok.success), '-infinity')
		WHERE p.id AND p.lockout_attempts > 0
		GROUP BY p.lockout_attempts`, email, ipAddress).Scan(&locked)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return locked, err
}

// revokeSignIns deletes everything except a browser session that lets the user
// in without the password: OAuth codes and tokens, personal API tokens,
// passkeys and outstanding reset links. A password change or reset runs it so
// someone who knew the old password keeps no way back in.
func revokeSignIns(ctx context.Context, tx pgx.Tx, userID uuid.UUID) error {
	for _, table := range []string{
		"oauth_authorization_codes",
		"oauth_access_tokens",
		"oauth_refresh_tokens",
		"api_tokens",
		"passkey_credentials",
		"password_reset_tokens",
	} {
		if _, err := tx.Exec(ctx, `DELETE FROM `+table+` WHERE user_id = $1`, userID); err != nil {
			return err
		}
	}
	return nil
}

// ChangePassword sets a new password for a user who has already proved the
// current one, then signs out every other session and revokes the user's OAuth
// codes and tokens, API tokens, passkeys and reset links (see revokeSignIns).
// currentSessionID stays signed in.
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
		return revokeSignIns(ctx, tx, userID)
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
