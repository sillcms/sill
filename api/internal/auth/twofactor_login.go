package auth

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"gocms/api/internal/db"
)

// ResolvePendingSecondFactor resolves a session cookie whose first step has
// succeeded but whose second step has not. It never authorizes ordinary API
// access; callers use it only for enrollment and verification endpoints.
func (s *Store) ResolvePendingSecondFactor(ctx context.Context, plaintext string) (*User, *Session, error) {
	if !validHex64(plaintext) {
		return nil, nil, ErrInvalidToken
	}
	hash := HashToken(plaintext)
	var sess Session
	var u User
	var role string
	err := s.pool.QueryRow(ctx, `SELECT s.id, s.user_id, s.created_at, s.last_seen_at, s.expires_at,
		s.ip_address, s.user_agent, s.second_factor_state,
		u.id, u.email, u.name, u.role, u.created_at, u.updated_at, NOT u.can_publish
		FROM admin_sessions s JOIN users u ON u.id = s.user_id CROSS JOIN session_policy p
		WHERE s.token_hash = $1 AND s.second_factor_state IN ('pending_verification', 'pending_enrollment') AND`+activeSessionWhere,
		hash[:]).Scan(&sess.ID, &sess.UserID, &sess.CreatedAt, &sess.LastSeenAt, &sess.ExpiresAt,
		&sess.IPAddress, &sess.UserAgent, &sess.SecondFactorState,
		&u.ID, &u.Email, &u.Name, &role, &u.CreatedAt, &u.UpdatedAt, &u.PublishingWithdrawn)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, ErrInvalidToken
	}
	if err != nil {
		return nil, nil, err
	}
	u.Role = Role(role)
	return &u, &sess, nil
}

// CompleteTwoFactorLogin verifies a pending sign-in with an authenticator or
// recovery code, completes enrollment when that was the missing step, records
// the sign-in and rotates the pending token into a verified session token.
func (s *Store) CompleteTwoFactorLogin(ctx context.Context, plaintext, code string, recovery bool, meta LoginMetadata) (LoginResult, error) {
	meta = cleanLoginMetadata(meta)
	u, sess, err := s.ResolvePendingSecondFactor(ctx, plaintext)
	if err != nil {
		return LoginResult{}, err
	}
	rec, err := s.totpRecord(ctx, u.ID)
	if err != nil {
		return LoginResult{}, err
	}
	if rec == nil {
		return LoginResult{}, ErrTwoFactorNotEnabled
	}
	method := "totp"
	if recovery {
		method = "recovery_code"
	}
	var remainingRecovery string
	var totpStep int64
	codeValid := false
	switch sess.SecondFactorState {
	case "pending_verification":
		if !rec.enabled {
			return LoginResult{}, ErrTwoFactorNotEnabled
		}
	case "pending_enrollment":
		if rec.enabled || recovery {
			return LoginResult{}, ErrInvalidTwoFactorCode
		}
	default:
		return LoginResult{}, ErrInvalidToken
	}

	if recovery {
		remaining, ok, err := consumeRecoveryCode(rec.recoveryHashes, code)
		if err != nil {
			return LoginResult{}, fmt.Errorf("decode recovery codes: %w", err)
		}
		if !ok {
			if err := s.recordLogin(ctx, &u.ID, u.Email, false, method, meta); err != nil {
				return LoginResult{}, err
			}
			return LoginResult{}, ErrInvalidTwoFactorCode
		}
		remainingRecovery = remaining
	} else {
		var err error
		totpStep, err = s.checkTOTPCode(rec, code)
		if err != nil {
			if errors.Is(err, ErrInvalidTwoFactorCode) {
				if recordErr := s.recordLogin(ctx, &u.ID, u.Email, false, method, meta); recordErr != nil {
					return LoginResult{}, recordErr
				}
			}
			return LoginResult{}, err
		}
	}
	codeValid = true

	newToken, err := randomHex()
	if err != nil {
		return LoginResult{}, err
	}
	newHash := HashToken(newToken)
	oldHash := HashToken(plaintext)
	type outcome struct {
		expiresAt time.Time
	}
	out, err := db.InTx(ctx, s.pool, func(tx pgx.Tx) (outcome, error) {
		if sess.SecondFactorState == "pending_enrollment" {
			res, err := tx.Exec(ctx, `UPDATE user_totp SET enabled = true, last_used_step = $3, updated_at = now()
				WHERE user_id = $1 AND NOT enabled AND secret_ciphertext = $2
				AND (last_used_step IS NULL OR last_used_step < $3)`, u.ID, rec.secretCiphertext, totpStep)
			if err != nil {
				return outcome{}, err
			}
			if res.RowsAffected() != 1 {
				return outcome{}, ErrInvalidTwoFactorCode
			}
		} else if !recovery {
			res, err := tx.Exec(ctx, `UPDATE user_totp SET last_used_step = $2, updated_at = now()
				WHERE user_id = $1 AND (last_used_step IS NULL OR last_used_step < $2)`, u.ID, totpStep)
			if err != nil {
				return outcome{}, err
			}
			if res.RowsAffected() != 1 {
				return outcome{}, ErrInvalidTwoFactorCode
			}
		}
		if recovery {
			res, err := tx.Exec(ctx, `UPDATE user_totp SET recovery_code_hashes = $3, updated_at = now()
				WHERE user_id = $1 AND recovery_code_hashes = $2`, u.ID, rec.recoveryHashes, remainingRecovery)
			if err != nil {
				return outcome{}, err
			}
			if res.RowsAffected() == 0 {
				return outcome{}, ErrInvalidTwoFactorCode
			}
		}
		var expiresAt time.Time
		err := tx.QueryRow(ctx, `UPDATE admin_sessions s
			SET second_factor_state = 'verified', token_hash = $3, token_created_at = now(), last_seen_at = now(), method = $5,
				expires_at = now() + make_interval(secs => CASE WHEN s.keep_signed_in AND p.allow_keep_signed_in THEN GREATEST(p.absolute_seconds, $6) ELSE p.absolute_seconds END)
			FROM session_policy p
			WHERE s.id = $1 AND s.token_hash = $2 AND s.second_factor_state = $4
			RETURNING s.expires_at`, sess.ID, oldHash[:], newHash[:], sess.SecondFactorState, method, KeepSignedInLifetime.Seconds()).Scan(&expiresAt)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return outcome{}, ErrInvalidToken
			}
			return outcome{}, err
		}
		if err := s.recordLoginTx(ctx, tx, &u.ID, u.Email, true, method, meta); err != nil {
			return outcome{}, err
		}
		return outcome{expiresAt: expiresAt}, nil
	})
	if err != nil {
		if codeValid && errors.Is(err, ErrInvalidTwoFactorCode) {
			if recordErr := s.recordLogin(ctx, &u.ID, u.Email, false, method, meta); recordErr != nil {
				return LoginResult{}, recordErr
			}
		}
		return LoginResult{}, err
	}
	return LoginResult{SessionToken: newToken, User: *u, ExpiresAt: out.expiresAt}, nil
}
