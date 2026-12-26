package auth

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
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
	err := s.pool.QueryRow(ctx, `SELECT s.id, s.user_id, s.created_at, s.last_seen_at, s.expires_at,
		s.ip_address, s.user_agent, s.second_factor_state,
		u.id, u.email, u.name, `+RoleColumn("u.role")+`, u.created_at, u.updated_at, NOT u.can_publish
		FROM admin_sessions s JOIN users u ON u.id = s.user_id CROSS JOIN `+oneSessionPolicy+`
		WHERE s.token_hash = $1 AND s.second_factor_state IN ('pending_verification', 'pending_enrollment') AND`+s.activeSession("$2"),
		hash[:], s.passkeyRP()).Scan(&sess.ID, &sess.UserID, &sess.CreatedAt, &sess.LastSeenAt, &sess.ExpiresAt,
		&sess.IPAddress, &sess.UserAgent, &sess.SecondFactorState,
		&u.ID, &u.Email, &u.Name, u.ScanRole(), &u.CreatedAt, &u.UpdatedAt, &u.PublishingWithdrawn)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, ErrInvalidToken
	}
	if err != nil {
		return nil, nil, err
	}
	return &u, &sess, nil
}

// CompleteTwoFactorLogin verifies a pending sign-in with an authenticator or
// recovery code, completes enrollment when that was the missing step, records
// the sign-in and rotates the pending token into a verified session token. It
// trusts the browser when meta asks for it. A step that the site's rules do not
// count is ErrSecondStepNotCounted.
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
	if rec == nil && sess.SecondFactorState == "pending_enrollment" {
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
		// Someone who has only a passkey to give has no code that is right.
		if rec == nil || !rec.enabled {
			if err := s.recordLogin(ctx, &u.ID, u.Email, false, method, meta); err != nil {
				return LoginResult{}, err
			}
			return LoginResult{}, ErrInvalidTwoFactorCode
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
	res, err := db.InTx(ctx, s.pool, func(tx pgx.Tx) (LoginResult, error) {
		var transitional, transitionEnds bool
		var transitionDeadline *time.Time
		if sess.SecondFactorState == "pending_enrollment" {
			if err := s.lockSetUp(ctx, tx, u.ID, sess.ID, SecondStepApp); err != nil {
				return LoginResult{}, err
			}
			res, err := tx.Exec(ctx, `UPDATE user_totp SET enabled = true, last_used_step = $3, updated_at = now()
				WHERE user_id = $1 AND NOT enabled AND secret_ciphertext = $2
				AND (last_used_step IS NULL OR last_used_step < $3)`, u.ID, rec.secretCiphertext, totpStep)
			if err != nil {
				return LoginResult{}, err
			}
			if res.RowsAffected() != 1 {
				return LoginResult{}, ErrInvalidTwoFactorCode
			}
		} else if rules, err := s.lockSecondStep(ctx, tx, u.ID, recovery); err != nil {
			return LoginResult{}, err
		} else if !recovery {
			// Someone whose second step counts has a deadline too, often a past one.
			if transitional = rules.transitional(); transitional {
				transitionEnds, transitionDeadline = rules.due, rules.deadline
			}
			res, err := tx.Exec(ctx, `UPDATE user_totp SET last_used_step = $2, updated_at = now()
				WHERE user_id = $1 AND (last_used_step IS NULL OR last_used_step < $2)`, u.ID, totpStep)
			if err != nil {
				return LoginResult{}, err
			}
			if res.RowsAffected() != 1 {
				return LoginResult{}, ErrInvalidTwoFactorCode
			}
		}
		if recovery {
			res, err := tx.Exec(ctx, `UPDATE user_totp SET recovery_code_hashes = $3, updated_at = now()
				WHERE user_id = $1 AND recovery_code_hashes = $2`, u.ID, rec.recoveryHashes, remainingRecovery)
			if err != nil {
				return LoginResult{}, err
			}
			if res.RowsAffected() == 0 {
				return LoginResult{}, ErrInvalidTwoFactorCode
			}
		}
		var expiresAt time.Time
		if transitional && transitionEnds {
			err = tx.QueryRow(ctx, `UPDATE admin_sessions s
				SET second_factor_state = 'pending_enrollment', token_hash = $3, token_created_at = now(), last_seen_at = now(),
					keep_signed_in = COALESCE($6 AND p.allow_keep_signed_in, s.keep_signed_in), expires_at = now() + make_interval(secs => $5)
				FROM session_policy p
				WHERE s.id = $1 AND s.token_hash = $2 AND s.second_factor_state = $4
				RETURNING s.expires_at`, sess.ID, oldHash[:], newHash[:], sess.SecondFactorState,
				secondFactorPendingLifetime.Seconds(), meta.KeepSignedInChoice).Scan(&expiresAt)
		} else {
			err = tx.QueryRow(ctx, `UPDATE admin_sessions s
				SET second_factor_state = 'verified', token_hash = $3, token_created_at = now(), last_seen_at = now(), method = $5,
					keep_signed_in = COALESCE($7 AND p.allow_keep_signed_in, s.keep_signed_in),
					expires_at = CASE WHEN $8::timestamptz IS NULL THEN now() + make_interval(secs => CASE WHEN COALESCE($7, s.keep_signed_in) AND p.allow_keep_signed_in THEN GREATEST(p.absolute_seconds, $6) ELSE p.absolute_seconds END)
						ELSE LEAST(now() + make_interval(secs => CASE WHEN COALESCE($7, s.keep_signed_in) AND p.allow_keep_signed_in THEN GREATEST(p.absolute_seconds, $6) ELSE p.absolute_seconds END), $8) END
				FROM session_policy p
				WHERE s.id = $1 AND s.token_hash = $2 AND s.second_factor_state = $4
				RETURNING s.expires_at`, sess.ID, oldHash[:], newHash[:], sess.SecondFactorState, method,
				KeepSignedInLifetime.Seconds(), meta.KeepSignedInChoice, transitionDeadline).Scan(&expiresAt)
		}
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return LoginResult{}, ErrInvalidToken
			}
			return LoginResult{}, err
		}
		if err := s.recordLoginTx(ctx, tx, &u.ID, u.Email, true, method, meta); err != nil {
			return LoginResult{}, err
		}
		if sess.SecondFactorState == "pending_enrollment" {
			if err := s.endWaitingSignIns(ctx, tx, u.ID, sess.ID); err != nil {
				return LoginResult{}, err
			}
			if err := endTrust(ctx, tx, u.ID); err != nil {
				return LoginResult{}, err
			}
		}
		res := LoginResult{SessionToken: newToken, User: *u, ExpiresAt: expiresAt}
		if transitional && transitionEnds {
			res.SecondFactor = SecondFactorEnrollment
			res.SecondFactorMethod = SecondStepPasskey
			return res, nil
		}
		if meta.TrustBrowser && !transitional {
			err = trustBrowser(ctx, tx, u.ID, meta, &res)
		}
		return res, err
	})
	if err != nil {
		if codeValid && errors.Is(err, ErrInvalidTwoFactorCode) {
			if recordErr := s.recordLogin(ctx, &u.ID, u.Email, false, method, meta); recordErr != nil {
				return LoginResult{}, recordErr
			}
		}
		return LoginResult{}, err
	}
	return res, nil
}

type secondStepRules struct {
	appOn, app, has, due bool
	deadline             *time.Time
}

// transitional reports whether the app is the person's only remaining proof:
// it no longer counts, and no method that counts is set up.
func (r secondStepRules) transitional() bool {
	return r.appOn && !r.app && !r.has
}

// lockSecondStep takes the locks that useTrustedBrowser describes, and returns
// ErrSecondStepNotCounted when a code from an authenticator app does not count,
// except for the transitional proof. A recovery code counts for anyone with a
// second step that does.
func (s *Store) lockSecondStep(ctx context.Context, tx pgx.Tx, userID uuid.UUID, recovery bool) (secondStepRules, error) {
	var rules secondStepRules
	if _, err := tx.Exec(ctx, `SELECT 1 FROM users WHERE id = $1 FOR SHARE`, userID); err != nil {
		return rules, err
	}
	if err := lockPolicies(ctx, tx); err != nil {
		return rules, err
	}
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM user_totp t WHERE t.user_id = u.id AND t.enabled), `+appCounts("$2")+`, `+hasSecondStep("$2")+`,
			COALESCE(d.at <= clock_timestamp(), false), d.at
		FROM users u LEFT JOIN two_factor_policy tp ON tp.id
		CROSS JOIN LATERAL (SELECT `+twoFactorDeadline("$2")+` AS at) d
		WHERE u.id = $1`, userID, s.passkeyRP()).Scan(&rules.appOn, &rules.app, &rules.has, &rules.due, &rules.deadline)
	if err != nil {
		return rules, err
	}
	if recovery && !rules.has || !recovery && !rules.app && !rules.transitional() {
		return rules, ErrSecondStepNotCounted
	}
	return rules, nil
}

// lockSetUp must be the first statement of a transaction in which the user's
// session sets up method. It takes the locks that useTrustedBrowser describes, but
// on the user the one that lets no other set-up or sign-in in, so that of two
// set-ups at once the second sees what the first added. Then it runs checkSetUp.
func (s *Store) lockSetUp(ctx context.Context, tx pgx.Tx, userID, sessionID uuid.UUID, method string) error {
	if _, err := tx.Exec(ctx, `SELECT 1 FROM users WHERE id = $1 FOR NO KEY UPDATE`, userID); err != nil {
		return err
	}
	if err := lockPolicies(ctx, tx); err != nil {
		return err
	}
	return s.checkSetUp(ctx, tx, userID, sessionID, method)
}

// checkSetUp returns ErrInvalidToken when the session has ended, and for one that
// waits for set-up also when the user has a second step that counts: it proved
// only a password, so it may add the first one and nothing else. A method that
// does not count is ErrSecondStepNotCounted, except for a passkey that a signed-in
// user adds, which also signs in on its own.
func (s *Store) checkSetUp(ctx context.Context, q rowQuerier, userID, sessionID uuid.UUID, method string) error {
	counts := `tp.passkey_off_since IS NULL`
	if method == SecondStepApp {
		counts = appCounts("$3")
	}
	var state string
	var ok, has bool
	err := q.QueryRow(ctx, `SELECT s.second_factor_state, `+counts+`, `+hasSecondStep("$3")+`
		FROM admin_sessions s JOIN users u ON u.id = s.user_id LEFT JOIN two_factor_policy tp ON tp.id
		WHERE s.id = $1 AND s.user_id = $2 AND s.expires_at > now()`, sessionID, userID, s.passkeyRP()).Scan(&state, &ok, &has)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return ErrInvalidToken
	case err != nil:
		return err
	case state != "verified" && (state != "pending_enrollment" || has):
		return ErrInvalidToken
	case !ok && (state != "verified" || method != SecondStepPasskey):
		return ErrSecondStepNotCounted
	}
	return nil
}

// endWaitingSignIns ends the user's sign-ins that wait for set-up, except
// keepSessionID, once a set-up under lockSetUp gave the user a second step that
// counts.
func (s *Store) endWaitingSignIns(ctx context.Context, tx pgx.Tx, userID, keepSessionID uuid.UUID) error {
	_, err := tx.Exec(ctx, `DELETE FROM admin_sessions s USING users u LEFT JOIN two_factor_policy tp ON tp.id
		WHERE u.id = $1 AND s.user_id = u.id AND s.id <> $2 AND s.second_factor_state = 'pending_enrollment'
			AND `+hasSecondStep("$3"), userID, keepSessionID, s.passkeyRP())
	return err
}
