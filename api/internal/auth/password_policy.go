package auth

import (
	"context"
	"errors"
	"fmt"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

const (
	// DefaultPasswordMinLength applies until an administrator replaces the policy.
	DefaultPasswordMinLength = 12
	// MaxPasswordLength is the upper bound for a new password, in Unicode characters.
	MaxPasswordLength       = 128
	minPasswordPolicyLength = 8
)

// PasswordPolicy holds the administrator-configured rules for new passwords.
type PasswordPolicy struct {
	MinLength   int       `json:"min_length"`
	BreachCheck bool      `json:"breach_check"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// GetPasswordPolicy reads the configured rules, or the defaults when the
// singleton row has not been inserted yet.
func (s *Store) GetPasswordPolicy(ctx context.Context) (PasswordPolicy, error) {
	var p PasswordPolicy
	err := s.pool.QueryRow(ctx, `SELECT min_length, breach_check, updated_at FROM password_policy WHERE id = true`).
		Scan(&p.MinLength, &p.BreachCheck, &p.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return PasswordPolicy{MinLength: DefaultPasswordMinLength}, nil
	}
	return p, err
}

func validatePasswordPolicy(minLength int) error {
	if minLength < minPasswordPolicyLength || minLength > MaxPasswordLength {
		return ValidationError{Msg: "min_length must be between 8 and 128", Field: "min_length"}
	}
	return nil
}

// PutPasswordPolicy replaces the rules for new passwords.
func (s *Store) PutPasswordPolicy(ctx context.Context, minLength int, breachCheck bool) (PasswordPolicy, error) {
	if err := validatePasswordPolicy(minLength); err != nil {
		return PasswordPolicy{}, err
	}
	var p PasswordPolicy
	err := s.pool.QueryRow(ctx, `INSERT INTO password_policy (id, min_length, breach_check)
		VALUES (true, $1, $2)
		ON CONFLICT (id) DO UPDATE SET min_length = EXCLUDED.min_length,
			breach_check = EXCLUDED.breach_check, updated_at = now()
		RETURNING min_length, breach_check, updated_at`, minLength, breachCheck).
		Scan(&p.MinLength, &p.BreachCheck, &p.UpdatedAt)
	return p, err
}

func validatePassword(password string, minLength int) error {
	length := utf8.RuneCountInString(password)
	if length < minLength || length > MaxPasswordLength {
		return ValidationError{Msg: fmt.Sprintf("password must be %d to %d characters", minLength, MaxPasswordLength), Field: "password"}
	}
	return nil
}

func (s *Store) validateNewPassword(ctx context.Context, password string) error {
	policy, err := s.GetPasswordPolicy(ctx)
	if err != nil {
		return err
	}
	if err := validatePassword(password, policy.MinLength); err != nil {
		return err
	}
	if !policy.BreachCheck {
		return nil
	}
	breached, err := s.passwordBreachChecker.Breached(ctx, password)
	if err != nil {
		return fmt.Errorf("check new password against breach corpus: %w", err)
	}
	if breached {
		return ValidationError{Msg: "password appears in a known data breach", Field: "password"}
	}
	return nil
}
