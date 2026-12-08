package auth

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"
)

const (
	SessionCookieName  = "cms_session"
	SessionLifetime    = 24 * time.Hour
	SessionIdleTimeout = 2 * time.Hour
	ResetTokenLifetime = time.Hour

	minPasswordLength = 12
	// bcrypt ignores everything after 72 bytes.
	maxPasswordBytes = 72
)

var (
	ErrInvalidCredentials = errors.New("invalid email or password")
	ErrInvalidResetToken  = errors.New("invalid or expired reset token")
)

type Session struct {
	ID        uuid.UUID
	UserID    uuid.UUID
	ExpiresAt time.Time
}

// dummyHash lets a login for an unknown email cost the same bcrypt work as a
// wrong password, so response time does not reveal which emails exist.
var dummyHash = sync.OnceValue(func() []byte {
	h, _ := bcrypt.GenerateFromPassword([]byte("not a real password"), bcrypt.DefaultCost)
	return h
})

func randomHex() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

func validHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func validatePassword(password string) error {
	if len(password) < minPasswordLength || len(password) > maxPasswordBytes {
		return ValidationError{Msg: "password must be 12 to 72 characters", Field: "password"}
	}
	return nil
}

// Login checks the email and password and starts a session. It returns the
// session's plaintext id, which only the cookie holds; the table stores its hash.
func (s *Store) Login(ctx context.Context, email, password string) (string, User, error) {
	var hash *string
	var u User
	var role string
	err := s.pool.QueryRow(ctx, `SELECT `+userCols+`, password_hash FROM users WHERE email = $1`,
		normalizeEmail(email)).Scan(&u.ID, &u.Email, &u.Name, &role, &u.CreatedAt, &u.UpdatedAt, &hash)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", User{}, err
	}
	u.Role = Role(role)
	if hash == nil {
		_ = bcrypt.CompareHashAndPassword(dummyHash(), []byte(password))
		return "", User{}, ErrInvalidCredentials
	}
	if bcrypt.CompareHashAndPassword([]byte(*hash), []byte(password)) != nil {
		return "", User{}, ErrInvalidCredentials
	}

	plaintext, err := randomHex()
	if err != nil {
		return "", User{}, err
	}
	tokenHash := HashToken(plaintext)
	if _, err := s.pool.Exec(ctx, `DELETE FROM admin_sessions WHERE user_id = $1
		AND (expires_at <= now() OR last_seen_at <= now() - make_interval(secs => $2))`, u.ID, SessionIdleTimeout.Seconds()); err != nil {
		return "", User{}, err
	}
	if _, err := s.pool.Exec(ctx, `INSERT INTO admin_sessions (id, user_id, token_hash, expires_at)
		VALUES ($1, $2, $3, now() + make_interval(secs => $4))`, uuid.New(), u.ID, tokenHash[:], SessionLifetime.Seconds()); err != nil {
		return "", User{}, err
	}
	return plaintext, u, nil
}

// ResolveSession returns the user behind a session cookie. Sessions end at
// expires_at or after SessionIdleTimeout without a request; last_seen_at moves
// forward at most once per minute.
func (s *Store) ResolveSession(ctx context.Context, plaintext string) (*User, *Session, error) {
	if !validHex64(plaintext) {
		return nil, nil, ErrInvalidToken
	}
	hash := HashToken(plaintext)
	var sess Session
	var u User
	var role string
	err := s.pool.QueryRow(ctx, `SELECT s.id, s.user_id, s.expires_at,
		u.id, u.email, u.name, u.role, u.created_at, u.updated_at
		FROM admin_sessions s JOIN users u ON u.id = s.user_id
		WHERE s.token_hash = $1 AND s.expires_at > now() AND s.last_seen_at > now() - make_interval(secs => $2)`,
		hash[:], SessionIdleTimeout.Seconds()).Scan(&sess.ID, &sess.UserID, &sess.ExpiresAt,
		&u.ID, &u.Email, &u.Name, &role, &u.CreatedAt, &u.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, ErrInvalidToken
	}
	if err != nil {
		return nil, nil, err
	}
	u.Role = Role(role)
	if _, err := s.pool.Exec(ctx, `UPDATE admin_sessions SET last_seen_at = now()
		WHERE id = $1 AND last_seen_at < now() - interval '1 minute'`, sess.ID); err != nil {
		return nil, nil, err
	}
	return &u, &sess, nil
}

func (s *Store) DeleteSession(ctx context.Context, id uuid.UUID) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM admin_sessions WHERE id = $1`, id)
	return err
}

// CreateResetToken issues a one-time password reset token for the user and
// replaces any earlier unused one. Only the token's hash is stored.
func (s *Store) CreateResetToken(ctx context.Context, email string) (string, User, error) {
	u, err := scanUser(s.pool.QueryRow(ctx, `SELECT `+userCols+` FROM users WHERE email = $1`, normalizeEmail(email)))
	if err != nil {
		return "", User{}, err
	}
	plaintext, err := randomHex()
	if err != nil {
		return "", User{}, err
	}
	hash := HashToken(plaintext)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", User{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `DELETE FROM password_reset_tokens WHERE user_id = $1`, u.ID); err != nil {
		return "", User{}, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO password_reset_tokens (id, user_id, token_hash, expires_at)
		VALUES ($1, $2, $3, now() + make_interval(secs => $4))`, uuid.New(), u.ID, hash[:], ResetTokenLifetime.Seconds()); err != nil {
		return "", User{}, err
	}
	return plaintext, u, tx.Commit(ctx)
}

// ResetPassword spends a reset token, sets the new password and ends every
// session of the user, so a stolen session does not outlive the reset.
func (s *Store) ResetPassword(ctx context.Context, token, password string) error {
	if err := validatePassword(password); err != nil {
		return err
	}
	if !validHex64(token) {
		return ErrInvalidResetToken
	}
	hashed, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	tokenHash := HashToken(token)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var userID uuid.UUID
	err = tx.QueryRow(ctx, `UPDATE password_reset_tokens SET used_at = now()
		WHERE token_hash = $1 AND used_at IS NULL AND expires_at > now()
		RETURNING user_id`, tokenHash[:]).Scan(&userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrInvalidResetToken
	}
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE users SET password_hash = $2, updated_at = now() WHERE id = $1`, userID, string(hashed)); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM admin_sessions WHERE user_id = $1`, userID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
