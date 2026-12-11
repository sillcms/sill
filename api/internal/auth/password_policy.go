package auth

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

const (
	// DefaultPasswordMinLength applies until an administrator replaces the policy.
	DefaultPasswordMinLength = 12
	// MaxPasswordLength is the upper bound for a new password, in Unicode characters.
	MaxPasswordLength       = 128
	minPasswordPolicyLength = 8
	defaultLockoutMinutes   = 15
	// Shorter names, such as "Ben" or "Art", would refuse too many ordinary passwords.
	minBlockedNameLength = 4
)

// PasswordPolicy holds the administrator-configured rules for new passwords.
type PasswordPolicy struct {
	MinLength       int       `json:"min_length"`
	BreachCheck     bool      `json:"breach_check"`
	BlockSiteName   bool      `json:"block_site_name"`
	LockoutAttempts int       `json:"lockout_attempts"`
	LockoutMinutes  int       `json:"lockout_minutes"`
	ChangeEveryDays int       `json:"change_every_days"`
	UpdatedAt       time.Time `json:"updated_at"`
}

// PasswordPolicyInput replaces the whole policy. Zero LockoutAttempts and
// ChangeEveryDays turn those rules off.
type PasswordPolicyInput struct {
	MinLength       int  `json:"min_length"`
	BreachCheck     bool `json:"breach_check"`
	BlockSiteName   bool `json:"block_site_name"`
	LockoutAttempts int  `json:"lockout_attempts"`
	LockoutMinutes  int  `json:"lockout_minutes"`
	ChangeEveryDays int  `json:"change_every_days"`
}

// PasswordPolicySummary is the part of the policy any signed-in user may read
// to choose a password that will be accepted.
type PasswordPolicySummary struct {
	MinLength     int  `json:"min_length"`
	MaxLength     int  `json:"max_length"`
	BreachCheck   bool `json:"breach_check"`
	BlockSiteName bool `json:"block_site_name"`
}

// Summary drops the lockout and scheduled-change settings, which tell an
// attacker how many guesses are safe.
func (p PasswordPolicy) Summary() PasswordPolicySummary {
	return PasswordPolicySummary{MinLength: p.MinLength, MaxLength: MaxPasswordLength, BreachCheck: p.BreachCheck, BlockSiteName: p.BlockSiteName}
}

const passwordPolicyCols = `min_length, breach_check, block_site_name, lockout_attempts, lockout_minutes, change_every_days, updated_at`

func scanPasswordPolicy(row pgx.Row) (PasswordPolicy, error) {
	var p PasswordPolicy
	err := row.Scan(&p.MinLength, &p.BreachCheck, &p.BlockSiteName, &p.LockoutAttempts, &p.LockoutMinutes, &p.ChangeEveryDays, &p.UpdatedAt)
	return p, err
}

// GetPasswordPolicy reads the configured rules, or the defaults when the
// singleton row has not been inserted yet.
func (s *Store) GetPasswordPolicy(ctx context.Context) (PasswordPolicy, error) {
	p, err := scanPasswordPolicy(s.pool.QueryRow(ctx, `SELECT `+passwordPolicyCols+` FROM password_policy WHERE id = true`))
	if errors.Is(err, pgx.ErrNoRows) {
		return PasswordPolicy{MinLength: DefaultPasswordMinLength, LockoutMinutes: defaultLockoutMinutes}, nil
	}
	return p, err
}

func validatePasswordPolicy(in PasswordPolicyInput) error {
	if in.MinLength < minPasswordPolicyLength || in.MinLength > MaxPasswordLength {
		return ValidationError{Msg: "min_length must be between 8 and 128", Field: "min_length"}
	}
	if in.LockoutAttempts != 0 && (in.LockoutAttempts < 3 || in.LockoutAttempts > 100) {
		return ValidationError{Msg: "lockout_attempts must be 0 or between 3 and 100", Field: "lockout_attempts"}
	}
	if in.LockoutMinutes < 0 || in.LockoutMinutes > 1440 || in.LockoutAttempts > 0 && in.LockoutMinutes == 0 {
		return ValidationError{Msg: "lockout_minutes must be between 1 and 1440 when lockout is on", Field: "lockout_minutes"}
	}
	if in.ChangeEveryDays < 0 || in.ChangeEveryDays > 3650 {
		return ValidationError{Msg: "change_every_days must be between 0 and 3650", Field: "change_every_days"}
	}
	return nil
}

// PutPasswordPolicy replaces the rules for new passwords.
func (s *Store) PutPasswordPolicy(ctx context.Context, in PasswordPolicyInput) (PasswordPolicy, error) {
	if err := validatePasswordPolicy(in); err != nil {
		return PasswordPolicy{}, err
	}
	return scanPasswordPolicy(s.pool.QueryRow(ctx, `INSERT INTO password_policy
			(id, min_length, breach_check, block_site_name, lockout_attempts, lockout_minutes, change_every_days)
		VALUES (true, $1, $2, $3, $4, $5, $6)
		ON CONFLICT (id) DO UPDATE SET min_length = EXCLUDED.min_length,
			breach_check = EXCLUDED.breach_check, block_site_name = EXCLUDED.block_site_name,
			lockout_attempts = EXCLUDED.lockout_attempts, lockout_minutes = EXCLUDED.lockout_minutes,
			change_every_days = EXCLUDED.change_every_days, updated_at = now()
		RETURNING `+passwordPolicyCols,
		in.MinLength, in.BreachCheck, in.BlockSiteName, in.LockoutAttempts, in.LockoutMinutes, in.ChangeEveryDays))
}

// PasswordOwner is the account a new password is for, so the check can
// refuse a password built from the person's own name or address.
type PasswordOwner struct {
	Name  string
	Email string
}

// Codes a PasswordFailure can carry.
const (
	PasswordTooShort     = "too_short"
	PasswordTooLong      = "too_long"
	PasswordContainsName = "contains_name"
	PasswordBreached     = "breached"
)

// PasswordFailure is one rule a candidate password breaks.
type PasswordFailure struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// PasswordCheck is the result of checking a candidate password against the
// policy. BreachCount is set only when the breach corpus answered.
type PasswordCheck struct {
	OK            bool              `json:"ok"`
	Failures      []PasswordFailure `json:"failures"`
	BreachChecked bool              `json:"breach_checked"`
	BreachCount   *int              `json:"breach_count,omitempty"`
}

// CheckPassword reports every rule the password breaks, for a form that
// checks as the user types. An unreachable breach service leaves
// BreachChecked false rather than failing the check; setting the password
// still refuses it then.
func (s *Store) CheckPassword(ctx context.Context, password string, owner PasswordOwner) (PasswordCheck, error) {
	check, err := s.evaluatePassword(ctx, password, owner)
	if breachErr, ok := errors.AsType[breachCheckError](err); ok {
		slog.WarnContext(ctx, "password breach check unavailable", "event", "auth.breach_check_unavailable", "err", breachErr.err)
		return check, nil
	}
	return check, err
}

type breachCheckError struct{ err error }

func (e breachCheckError) Error() string {
	return "check new password against breach corpus: " + e.err.Error()
}

func (e breachCheckError) Unwrap() error { return e.err }

func (s *Store) evaluatePassword(ctx context.Context, password string, owner PasswordOwner) (PasswordCheck, error) {
	policy, err := s.GetPasswordPolicy(ctx)
	if err != nil {
		return PasswordCheck{}, err
	}
	check := PasswordCheck{Failures: []PasswordFailure{}}
	length := utf8.RuneCountInString(password)
	lengthFailed := length < policy.MinLength || length > MaxPasswordLength
	switch {
	case length < policy.MinLength:
		check.Failures = append(check.Failures, PasswordFailure{Code: PasswordTooShort,
			Message: fmt.Sprintf("use at least %d characters", policy.MinLength)})
	case length > MaxPasswordLength:
		check.Failures = append(check.Failures, PasswordFailure{Code: PasswordTooLong,
			Message: fmt.Sprintf("use at most %d characters", MaxPasswordLength)})
	}
	if policy.BlockSiteName {
		names, err := s.blockedPasswordNames(ctx, owner)
		if err != nil {
			return PasswordCheck{}, err
		}
		if containsAnyName(password, names) {
			check.Failures = append(check.Failures, PasswordFailure{Code: PasswordContainsName,
				Message: "do not use the site's name or your own name or email"})
		}
	}
	// A password with the wrong length is refused anyway, so it is not sent
	// to the breach service on every keystroke.
	if policy.BreachCheck && !lengthFailed {
		count, err := s.passwordBreachChecker.Breaches(ctx, password)
		if err != nil {
			check.OK = len(check.Failures) == 0
			return check, breachCheckError{err: err}
		}
		check.BreachChecked = true
		check.BreachCount = &count
		if count > 0 {
			check.Failures = append(check.Failures, PasswordFailure{Code: PasswordBreached,
				Message: fmt.Sprintf("this password has appeared %d times in known data breaches", count)})
		}
	}
	check.OK = len(check.Failures) == 0
	return check, nil
}

// blockedPasswordNames lists the site's name in every language and the
// owner's name, the words in it and the local part of their email.
func (s *Store) blockedPasswordNames(ctx context.Context, owner PasswordOwner) ([]string, error) {
	rows, err := s.pool.Query(ctx, `SELECT site_name FROM site_language_settings WHERE site_name <> ''`)
	if err != nil {
		return nil, err
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	names = append(names, owner.Name)
	names = append(names, strings.FieldsFunc(owner.Name, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })...)
	if local, _, ok := strings.Cut(owner.Email, "@"); ok {
		names = append(names, local)
	}
	return names, nil
}

func containsAnyName(password string, names []string) bool {
	candidate := compactName(password)
	for _, name := range names {
		name = compactName(name)
		if utf8.RuneCountInString(name) >= minBlockedNameLength && strings.Contains(candidate, name) {
			return true
		}
	}
	return false
}

// compactName lowercases and drops spaces and punctuation, so "My Site"
// matches "mysite2024" and "my.site".
func compactName(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, s)
}

// validateNewPassword refuses a password that breaks the policy. Unlike
// CheckPassword it fails closed when the breach service cannot be reached.
func (s *Store) validateNewPassword(ctx context.Context, password string, owner PasswordOwner) error {
	check, err := s.evaluatePassword(ctx, password, owner)
	if err != nil {
		return err
	}
	if len(check.Failures) == 0 {
		return nil
	}
	switch f := check.Failures[0]; f.Code {
	case PasswordTooShort, PasswordTooLong:
		policy, err := s.GetPasswordPolicy(ctx)
		if err != nil {
			return err
		}
		return ValidationError{Msg: fmt.Sprintf("password must be %d to %d characters", policy.MinLength, MaxPasswordLength), Field: "password"}
	case PasswordBreached:
		return ValidationError{Msg: "password appears in a known data breach", Field: "password"}
	default:
		return ValidationError{Msg: f.Message, Field: "password"}
	}
}
