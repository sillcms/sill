package auth

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/db"
)

const (
	SecondFactorVerification = "verification"
	SecondFactorEnrollment   = "enrollment"

	secondFactorPendingLifetime = 10 * time.Minute
	recoveryCodeCount           = 10
)

var (
	ErrInvalidTwoFactorCode   = errors.New("invalid two-step verification code")
	ErrTwoFactorNotEnabled    = db.NotFound("two-step verification is not enabled")
	ErrTwoFactorAlreadyOn     = db.Conflict("two-step verification is already enabled")
	ErrTwoFactorKeyChanged    = db.Conflict("two-step verification key changed")
	errTwoFactorUnavailable   = errors.New("two-step verification is unavailable")
	ErrTwoFactorRequired      = errors.New("two-step verification is required")
	ErrTwoFactorSetupRequired = errors.New("two-step verification setup is required")
)

// TwoFactorStatus is the signed-in user's two-step verification state.
type TwoFactorStatus struct {
	Enabled                bool      `json:"enabled"`
	Required               bool      `json:"required"`
	RecoveryCodesRemaining int       `json:"recovery_codes_remaining"`
	UpdatedAt              time.Time `json:"updated_at,omitempty"`
}

// TwoFactorEnrollment is shown once when enrollment starts. Only encrypted
// secret material and recovery-code hashes are stored.
type TwoFactorEnrollment struct {
	URI           string   `json:"uri"`
	RecoveryCodes []string `json:"recovery_codes"`
}

// TwoFactorPolicy is the administrator-configured set of roles that must use
// two-step verification.
type TwoFactorPolicy struct {
	RequiredRoles []Role    `json:"required_roles"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// ConfigureTwoFactor installs the key encrypting TOTP secrets and the issuer
// authenticator apps show.
func (s *Store) ConfigureTwoFactor(secret, issuer string) error {
	cipher, err := newTOTPCipher(secret)
	if err != nil {
		return err
	}
	issuer = strings.TrimSpace(issuer)
	if issuer == "" {
		issuer = "Sill"
	}
	s.totpCipher = cipher
	s.totpIssuer = issuer
	return nil
}

func (s *Store) twoFactorReady() error {
	if s.totpCipher == nil {
		return errTwoFactorUnavailable
	}
	return nil
}

type totpRecord struct {
	secretCiphertext string
	recoveryHashes   string
	enabled          bool
	updatedAt        time.Time
}

func scanTOTPRecord(row pgx.Row) (*totpRecord, error) {
	var rec totpRecord
	err := row.Scan(&rec.secretCiphertext, &rec.recoveryHashes, &rec.enabled, &rec.updatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &rec, nil
}

func (s *Store) totpRecord(ctx context.Context, userID uuid.UUID) (*totpRecord, error) {
	return scanTOTPRecord(s.pool.QueryRow(ctx, `SELECT secret_ciphertext, recovery_code_hashes::text, enabled, updated_at
		FROM user_totp WHERE user_id = $1`, userID))
}

// StartTwoFactorEnrollment creates a fresh unenabled secret and recovery-code
// set. Restarting enrollment replaces only an unfinished enrollment.
func (s *Store) StartTwoFactorEnrollment(ctx context.Context, userID uuid.UUID) (TwoFactorEnrollment, error) {
	if err := s.twoFactorReady(); err != nil {
		return TwoFactorEnrollment{}, err
	}
	u, err := scanUser(s.pool.QueryRow(ctx, `SELECT `+userCols+` FROM users WHERE id = $1`, userID))
	if err != nil {
		return TwoFactorEnrollment{}, err
	}
	secret, err := generateTOTPSecret()
	if err != nil {
		return TwoFactorEnrollment{}, err
	}
	encrypted, err := s.totpCipher.encrypt(secret)
	if err != nil {
		return TwoFactorEnrollment{}, err
	}
	codes, err := generateRecoveryCodes(recoveryCodeCount)
	if err != nil {
		return TwoFactorEnrollment{}, err
	}
	hashes, err := hashRecoveryCodes(codes)
	if err != nil {
		return TwoFactorEnrollment{}, err
	}
	stored, err := json.Marshal(hashes)
	if err != nil {
		return TwoFactorEnrollment{}, err
	}
	res, err := s.pool.Exec(ctx, `INSERT INTO user_totp (user_id, secret_ciphertext, recovery_code_hashes, enabled)
		VALUES ($1, $2, $3, false)
		ON CONFLICT (user_id) DO UPDATE
		SET secret_ciphertext = EXCLUDED.secret_ciphertext,
			recovery_code_hashes = EXCLUDED.recovery_code_hashes,
			enabled = false,
			updated_at = now()
		WHERE NOT user_totp.enabled`, userID, encrypted, string(stored))
	if err != nil {
		return TwoFactorEnrollment{}, err
	}
	if res.RowsAffected() == 0 {
		return TwoFactorEnrollment{}, ErrTwoFactorAlreadyOn
	}
	return TwoFactorEnrollment{URI: totpURI(secret, s.totpIssuer, u.Email), RecoveryCodes: codes}, nil
}

func hashRecoveryCodes(codes []string) ([]string, error) {
	hashes := make([]string, len(codes))
	for i, code := range codes {
		hash, err := hashPassword(code)
		if err != nil {
			return nil, err
		}
		hashes[i] = hash
	}
	return hashes, nil
}

func consumeRecoveryCode(stored, code string) (remaining string, ok bool, err error) {
	var hashes []string
	if err := json.Unmarshal([]byte(stored), &hashes); err != nil {
		return "", false, err
	}
	code = strings.ToLower(strings.TrimSpace(code))
	if code == "" {
		return "", false, nil
	}
	for i, hash := range hashes {
		if verifyPassword(code, hash) {
			rest := make([]string, 0, len(hashes)-1)
			rest = append(rest, hashes[:i]...)
			rest = append(rest, hashes[i+1:]...)
			out, err := json.Marshal(rest)
			return string(out), err == nil, err
		}
	}
	return "", false, nil
}

// checkTOTPCode returns the time step of a valid code. A secret sealed under
// the legacy key is re-sealed under the current one once an unused code proves
// it, and rec.secretCiphertext is updated so the caller's compare-and-set still
// matches, also when a concurrent request re-sealed the row first.
func (s *Store) checkTOTPCode(ctx context.Context, userID uuid.UUID, rec *totpRecord, code string) (int64, error) {
	if err := s.twoFactorReady(); err != nil {
		return 0, err
	}
	secret, stale, err := s.totpCipher.decrypt(rec.secretCiphertext)
	if err != nil {
		return 0, ErrTwoFactorKeyChanged
	}
	step, ok := validTOTPCode(secret, strings.TrimSpace(code), time.Now())
	if !ok {
		return 0, ErrInvalidTwoFactorCode
	}
	if stale {
		sealed, err := s.totpCipher.encrypt(secret)
		if err != nil {
			return 0, err
		}
		res, err := s.pool.Exec(ctx, `UPDATE user_totp SET secret_ciphertext = $3
			WHERE user_id = $1 AND secret_ciphertext = $2
			AND (last_used_step IS NULL OR last_used_step < $4)`, userID, rec.secretCiphertext, sealed, step)
		if err != nil {
			return 0, fmt.Errorf("re-seal two-factor secret: %w", err)
		}
		if res.RowsAffected() == 1 {
			rec.secretCiphertext = sealed
			return step, nil
		}
		if err := s.adoptResealedSecret(ctx, userID, rec, secret); err != nil {
			return 0, err
		}
	}
	return step, nil
}

// adoptResealedSecret points rec at the stored ciphertext when it opens under
// the current key to the same secret, which is the case when a concurrent
// request won the re-seal. A row that is gone, still legacy-sealed or holds a
// different secret leaves rec alone, so the caller's compare-and-set fails.
func (s *Store) adoptResealedSecret(ctx context.Context, userID uuid.UUID, rec *totpRecord, secret string) error {
	var current string
	err := s.pool.QueryRow(ctx, `SELECT secret_ciphertext FROM user_totp WHERE user_id = $1`, userID).Scan(&current)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("re-read two-factor secret: %w", err)
	}
	plain, stale, err := s.totpCipher.decrypt(current)
	if err == nil && !stale && subtle.ConstantTimeCompare([]byte(plain), []byte(secret)) == 1 {
		rec.secretCiphertext = current
	}
	return nil
}

// CompleteTwoFactorEnrollment enables a started enrollment after the user
// proves their authenticator can produce its codes.
func (s *Store) CompleteTwoFactorEnrollment(ctx context.Context, userID uuid.UUID, code string) error {
	rec, err := s.totpRecord(ctx, userID)
	if err != nil {
		return err
	}
	if rec == nil {
		return ErrTwoFactorNotEnabled
	}
	if rec.enabled {
		return ErrTwoFactorAlreadyOn
	}
	step, err := s.checkTOTPCode(ctx, userID, rec, code)
	if err != nil {
		return err
	}
	res, err := s.pool.Exec(ctx, `UPDATE user_totp SET enabled = true, last_used_step = $3, updated_at = now()
		WHERE user_id = $1 AND NOT enabled AND secret_ciphertext = $2
		AND (last_used_step IS NULL OR last_used_step < $3)`, userID, rec.secretCiphertext, step)
	if err != nil {
		return err
	}
	if res.RowsAffected() != 1 {
		return ErrTwoFactorAlreadyOn
	}
	return nil
}

// VerifyPassword checks a user's current password as reauthentication for a
// sensitive operation and records a failed check in the login history.
func (s *Store) VerifyPassword(ctx context.Context, userID uuid.UUID, password string, meta LoginMetadata) (bool, error) {
	var hash *string
	err := s.pool.QueryRow(ctx, `SELECT password_hash FROM users WHERE id = $1`, userID).Scan(&hash)
	if err != nil {
		return false, err
	}
	ok := verifyLoginPassword(password, hash)
	if !ok {
		if err := s.recordReauthenticationFailure(ctx, userID, "reauth_password", meta); err != nil {
			return false, err
		}
	}
	return ok, nil
}

func (s *Store) recordReauthenticationFailure(ctx context.Context, userID uuid.UUID, method string, meta LoginMetadata) error {
	var email string
	if err := s.pool.QueryRow(ctx, `SELECT email FROM users WHERE id = $1`, userID).Scan(&email); err != nil {
		return err
	}
	return s.recordLogin(ctx, &userID, email, false, method, cleanLoginMetadata(meta))
}

// ConsumeTwoFactorCode checks a current authenticator code as reauthentication
// for a sensitive operation, records a failed check in the login history and
// atomically marks a correct code's time step as used.
func (s *Store) ConsumeTwoFactorCode(ctx context.Context, userID uuid.UUID, code string, meta LoginMetadata) error {
	rec, err := s.totpRecord(ctx, userID)
	if err != nil {
		return err
	}
	if rec == nil || !rec.enabled {
		return ErrTwoFactorNotEnabled
	}
	step, err := s.checkTOTPCode(ctx, userID, rec, code)
	if err != nil {
		if errors.Is(err, ErrInvalidTwoFactorCode) {
			if recordErr := s.recordReauthenticationFailure(ctx, userID, "reauth_totp", meta); recordErr != nil {
				return recordErr
			}
		}
		return err
	}
	res, err := s.pool.Exec(ctx, `UPDATE user_totp SET last_used_step = $3, updated_at = now()
		WHERE user_id = $1 AND enabled AND secret_ciphertext = $2
		AND (last_used_step IS NULL OR last_used_step < $3)`, userID, rec.secretCiphertext, step)
	if err != nil {
		return err
	}
	if res.RowsAffected() != 1 {
		if err := s.recordReauthenticationFailure(ctx, userID, "reauth_totp", meta); err != nil {
			return err
		}
		return ErrInvalidTwoFactorCode
	}
	return nil
}

// DisableTwoFactor removes the user's enrollment. A role required by policy
// cannot remove its protection.
func (s *Store) DisableTwoFactor(ctx context.Context, userID uuid.UUID) error {
	required, err := s.twoFactorRequired(ctx, userID)
	if err != nil {
		return err
	}
	if required {
		return ValidationError{Msg: "two-step verification is required for your role"}
	}
	res, err := s.pool.Exec(ctx, `DELETE FROM user_totp WHERE user_id = $1`, userID)
	if err != nil {
		return err
	}
	if res.RowsAffected() == 0 {
		return ErrTwoFactorNotEnabled
	}
	return nil
}

// RegenerateRecoveryCodes replaces every recovery code and returns the new
// plaintext set once.
func (s *Store) RegenerateRecoveryCodes(ctx context.Context, userID uuid.UUID) ([]string, error) {
	codes, err := generateRecoveryCodes(recoveryCodeCount)
	if err != nil {
		return nil, err
	}
	hashes, err := hashRecoveryCodes(codes)
	if err != nil {
		return nil, err
	}
	stored, err := json.Marshal(hashes)
	if err != nil {
		return nil, err
	}
	res, err := s.pool.Exec(ctx, `UPDATE user_totp SET recovery_code_hashes = $2, updated_at = now()
		WHERE user_id = $1 AND enabled`, userID, string(stored))
	if err != nil {
		return nil, err
	}
	if res.RowsAffected() == 0 {
		return nil, ErrTwoFactorNotEnabled
	}
	return codes, nil
}

// CountFailedTwoFactorAttempts counts failed sign-in codes and sensitive-operation
// reauthentication proofs in the window, across sessions and API replicas.
func (s *Store) CountFailedTwoFactorAttempts(ctx context.Context, userID uuid.UUID, window time.Duration) (int, error) {
	var count int
	err := s.pool.QueryRow(ctx, `SELECT count(*) FROM login_history
		WHERE user_id = $1 AND NOT success AND method IN ('totp', 'recovery_code', 'reauth_password', 'reauth_totp', 'passkey')
		AND created_at > now() - make_interval(secs => $2)`, userID, window.Seconds()).Scan(&count)
	return count, err
}

// TwoFactorStatus reads the user's enrollment and whether policy requires it
// for their role.
func (s *Store) TwoFactorStatus(ctx context.Context, userID uuid.UUID) (TwoFactorStatus, error) {
	required, err := s.twoFactorRequired(ctx, userID)
	if err != nil {
		return TwoFactorStatus{}, err
	}
	rec, err := s.totpRecord(ctx, userID)
	if err != nil {
		return TwoFactorStatus{}, err
	}
	status := TwoFactorStatus{Required: required}
	if rec == nil || !rec.enabled {
		return status, nil
	}
	var hashes []string
	if err := json.Unmarshal([]byte(rec.recoveryHashes), &hashes); err != nil {
		return TwoFactorStatus{}, fmt.Errorf("decode recovery code hashes: %w", err)
	}
	status.Enabled = true
	status.RecoveryCodesRemaining = len(hashes)
	status.UpdatedAt = rec.updatedAt
	return status, nil
}

func (s *Store) twoFactorRequired(ctx context.Context, userID uuid.UUID) (bool, error) {
	var required bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS (
		SELECT 1 FROM users u JOIN two_factor_policy p ON u.role = ANY (p.required_roles)
		WHERE u.id = $1 AND p.id = true)`, userID).Scan(&required)
	return required, err
}

// GetTwoFactorPolicy reads the role enforcement policy.
func (s *Store) GetTwoFactorPolicy(ctx context.Context) (TwoFactorPolicy, error) {
	var policy TwoFactorPolicy
	var roles []string
	err := s.pool.QueryRow(ctx, `SELECT required_roles, updated_at FROM two_factor_policy WHERE id = true`).Scan(&roles, &policy.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return TwoFactorPolicy{}, nil
	}
	if err != nil {
		return TwoFactorPolicy{}, err
	}
	for _, role := range roles {
		policy.RequiredRoles = append(policy.RequiredRoles, Role(role))
	}
	return policy, nil
}

// PutTwoFactorPolicy replaces the roles required to use two-step verification.
func (s *Store) PutTwoFactorPolicy(ctx context.Context, roles []Role) (TwoFactorPolicy, error) {
	seen := map[Role]bool{}
	values := make([]string, 0, len(roles))
	for _, role := range roles {
		if !role.Valid() {
			return TwoFactorPolicy{}, ValidationError{Msg: "required_roles entries must be administrator, editor, author or contributor", Field: "required_roles"}
		}
		if !seen[role] {
			seen[role] = true
			values = append(values, string(role))
		}
	}
	var policy TwoFactorPolicy
	var stored []string
	err := s.pool.QueryRow(ctx, `INSERT INTO two_factor_policy (id, required_roles)
		VALUES (true, $1)
		ON CONFLICT (id) DO UPDATE SET required_roles = EXCLUDED.required_roles, updated_at = now()
		RETURNING required_roles, updated_at`, values).Scan(&stored, &policy.UpdatedAt)
	if err != nil {
		return TwoFactorPolicy{}, err
	}
	for _, role := range stored {
		policy.RequiredRoles = append(policy.RequiredRoles, Role(role))
	}
	return policy, nil
}
