package auth

import (
	"context"
	"errors"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// lockedOut reports whether the email has failed enough password sign-ins
// from clientKey since its last success there, within the lockout window, to
// be held back. Failures count per email and client key (LoginMetadata), so an attacker
// who knows an administrator's email can only lock out their own address, not
// the administrator's. Unknown addresses lock too, so the reply does not reveal
// which emails have accounts.
func lockedOut(ctx context.Context, q rowQuerier, email, clientKey string) (bool, error) {
	var locked bool
	err := q.QueryRow(ctx, `SELECT count(*) >= p.lockout_attempts
		FROM password_policy p
		JOIN login_history h ON h.email = $1 AND h.client_key = $2 AND NOT h.success AND h.method = 'password'
			AND h.created_at > now() - make_interval(mins => p.lockout_minutes)
			AND h.created_at > COALESCE((SELECT max(ok.created_at) FROM login_history ok
				WHERE ok.email = $1 AND ok.client_key = $2 AND ok.success), '-infinity')
		WHERE p.id AND p.lockout_attempts > 0
		GROUP BY p.lockout_attempts`, email, clientKey).Scan(&locked)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return locked, err
}

// rowQuerier is a pool or a transaction.
type rowQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// revokeSignIns deletes everything except a browser session that lets the user
// in without the password: OAuth codes and tokens, personal API tokens,
// passkeys, linked single sign-on identities, outstanding reset links and a
// pending email change, whose link would move the account to another address. A
// password change or reset runs it so someone who knew the old password keeps no
// way back in. It ends the trust of the user's browsers too. With the identity
// gone no provider manages the user's email, so they may change it themselves.
//
// Passkeys stay when they are the second step that the next sign-in asks for.
// Without them a reset link alone would open the account. Each then needs the new
// password once (see CompletePasskeyLogin), because someone who knew the old one
// may have added it.
//
// It locks the user's row first. Every path that issues one of these
// credentials takes a share lock on that row (holdSignIns), so issuance and
// revocation run one after the other: a revocation waits for an issuance in
// flight and then deletes what it created, and an issuance that waited for a
// revocation sees it.
func (s *Store) revokeSignIns(ctx context.Context, tx pgx.Tx, userID uuid.UUID) error {
	if _, err := tx.Exec(ctx, `SELECT 1 FROM users WHERE id = $1 FOR NO KEY UPDATE`, userID); err != nil {
		return err
	}
	if err := keepDays(ctx, tx, s.passkeyRP(), userID); err != nil {
		return err
	}
	keep, err := s.passkeyIsAskedFor(ctx, tx, userID)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM passkey_credentials
		WHERE user_id = $1 AND NOT ($2 AND rp_id = $3 AND NOT clone_warning)`, userID, keep, s.passkeyRP()); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE passkey_credentials SET needs_password = true WHERE user_id = $1`, userID); err != nil {
		return err
	}
	for _, table := range []string{
		"oauth_authorization_codes",
		"oauth_access_tokens",
		"oauth_refresh_tokens",
		"api_tokens",
		"user_identities",
		"password_reset_tokens",
		"email_changes",
	} {
		if _, err := tx.Exec(ctx, `DELETE FROM `+table+` WHERE user_id = $1`, userID); err != nil {
			return err
		}
	}
	if err := endTrust(ctx, tx, userID); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE users SET email_managed_by = NULL WHERE id = $1 AND email_managed_by IS NOT NULL`, userID)
	return err
}

// Credential is what authenticated a request: a browser session or a personal
// API token. The zero value is a trusted caller, such as the command line.
type Credential struct {
	SessionID uuid.UUID
	TokenID   uuid.UUID
}

// holdSignIns must be the first statement of a transaction that issues a
// credential for userID: an OAuth code or token, an API token or an email change
// (lockSetUp does the same for a second step). It takes a share lock on the user's
// row, which waits for a password change or reset in flight (see revokeSignIns).
// Under READ COMMITTED the transaction's later statements then see what that
// revocation deleted, including via. It returns ErrInvalidToken when via no longer
// exists, so a session or token revoked while its request ran cannot mint a
// replacement.
func holdSignIns(ctx context.Context, tx pgx.Tx, userID uuid.UUID, via Credential) error {
	if _, err := tx.Exec(ctx, `SELECT 1 FROM users WHERE id = $1 FOR SHARE`, userID); err != nil {
		return err
	}
	if via == (Credential{}) {
		return nil
	}
	var valid bool
	err := tx.QueryRow(ctx, `SELECT
		($2 = '00000000-0000-0000-0000-000000000000'::uuid OR EXISTS (
			SELECT 1 FROM admin_sessions WHERE id = $2 AND user_id = $1 AND expires_at > now()))
		AND ($3 = '00000000-0000-0000-0000-000000000000'::uuid OR EXISTS (
			SELECT 1 FROM api_tokens WHERE id = $3 AND user_id = $1 AND (expires_at IS NULL OR expires_at > now())))`,
		userID, via.SessionID, via.TokenID).Scan(&valid)
	if err != nil {
		return err
	}
	if !valid {
		return ErrInvalidToken
	}
	return nil
}

// ChangePassword sets a new password for a user who proves the current one,
// then signs out every other session and revokes the user's OAuth codes and
// tokens, API tokens, passkeys, reset links and pending email change (see
// revokeSignIns).
// currentSessionID stays signed in.
//
// The current password is checked against the stored hash before the
// transaction, and the transaction then requires, with the user's row locked,
// that the hash is still the one checked and that currentSessionID still
// exists. A reset or another change that commits in between therefore makes
// this one fail with ErrInvalidCredentials or ErrInvalidToken and change
// nothing, the way insertLoginSession handles a sign-in.
func (s *Store) ChangePassword(ctx context.Context, userID, currentSessionID uuid.UUID, currentPassword, password string) error {
	var owner PasswordOwner
	var verifiedHash *string
	err := s.pool.QueryRow(ctx, `SELECT name, email, password_hash FROM users WHERE id = $1`, userID).
		Scan(&owner.Name, &owner.Email, &verifiedHash)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if !verifyLoginPassword(currentPassword, verifiedHash) {
		return ErrInvalidCredentials
	}
	if err := s.validateNewPassword(ctx, password, owner); err != nil {
		return err
	}
	hashed, err := hashPassword(password)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// The user's row is locked first, as revokeSignIns and ResetPassword
		// lock it. The checks run in a later statement, so under READ
		// COMMITTED they see what a reset or change that held the lock
		// committed.
		if _, err := tx.Exec(ctx, `SELECT 1 FROM users WHERE id = $1 FOR NO KEY UPDATE`, userID); err != nil {
			return err
		}
		var sameHash, sessionLive bool
		err := tx.QueryRow(ctx, `SELECT u.password_hash = $2,
				EXISTS (SELECT 1 FROM admin_sessions WHERE id = $3 AND user_id = $1 AND expires_at > now())
			FROM users u WHERE u.id = $1`, userID, *verifiedHash, currentSessionID).
			Scan(&sameHash, &sessionLive)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if !sessionLive {
			return ErrInvalidToken
		}
		if !sameHash {
			return ErrInvalidCredentials
		}
		if _, err := tx.Exec(ctx, `UPDATE users SET password_hash = $2, password_changed_at = now(), updated_at = now() WHERE id = $1`, userID, hashed); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM admin_sessions WHERE user_id = $1 AND id <> $2`, userID, currentSessionID); err != nil {
			return err
		}
		return s.revokeSignIns(ctx, tx, userID)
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
