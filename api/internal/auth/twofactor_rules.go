package auth

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
)

// MaxTwoFactorGraceDays is the longest time a policy may give people to set up
// two-step verification.
const MaxTwoFactorGraceDays = 90

// twoFactorReminderInterval is how long one person is left alone after a
// reminder, whoever sent it.
const twoFactorReminderInterval = 24 * time.Hour

// twoFactorDeadline is when user u must have a second step under
// two_factor_policy tp, or null while their role needs none. It counts from the
// later of two stored times: when the role began to need one and when u got it.
const twoFactorDeadline = `(CASE WHEN u.role = ANY (tp.required_roles) THEN
		GREATEST((tp.required_since ->> u.role)::timestamptz, u.role_since) + make_interval(secs => tp.grace_days * 86400) END)`

// hasSecondStep matches a user u who has set up an authenticator app or a
// passkey. A passkey marked as cloned opens nothing, so it does not count.
const hasSecondStep = `(EXISTS (SELECT 1 FROM user_totp t WHERE t.user_id = u.id AND t.enabled)
		OR EXISTS (SELECT 1 FROM passkey_credentials k WHERE k.user_id = u.id AND NOT k.clone_warning))`

// RoleSecondSteps counts a role's active people by whether they have a second
// step.
type RoleSecondSteps struct {
	Role    Role  `json:"role"`
	With    int64 `json:"with_second_step"`
	Without int64 `json:"without_second_step"`
}

// secondStepCounts returns every role, also one that nobody has.
func (s *Store) secondStepCounts(ctx context.Context) ([]RoleSecondSteps, error) {
	rows, err := s.pool.Query(ctx, `SELECT r.role, count(u.id) FILTER (WHERE `+hasSecondStep+`), count(u.id) FILTER (WHERE NOT `+hasSecondStep+`)
		FROM unnest($1::text[]) WITH ORDINALITY AS r (role, position)
		LEFT JOIN users u ON u.role = r.role AND u.deactivated_at IS NULL
		GROUP BY r.role, r.position ORDER BY r.position`,
		[]string{string(RoleAdministrator), string(RoleEditor), string(RoleAuthor), string(RoleContributor)})
	if err != nil {
		return nil, fmt.Errorf("count second steps: %w", err)
	}
	counts, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (RoleSecondSteps, error) {
		var c RoleSecondSteps
		var role string
		err := row.Scan(&role, &c.With, &c.Without)
		c.Role = Role(role)
		return c, err
	})
	if err != nil {
		return nil, fmt.Errorf("count second steps: %w", err)
	}
	return counts, nil
}

// ReminderTooSoonError refuses a reminder to someone who got one within the
// last day.
type ReminderTooSoonError struct {
	RetryAfter time.Duration
}

func (ReminderTooSoonError) Error() string {
	return "this person already got a reminder in the last 24 hours"
}

// SendTwoFactorReminder queues a mail that asks an active user to set up a
// second step. It returns ErrEmailDeliveryUnavailable when no mailer is
// configured and a ReminderTooSoonError within a day of the last one.
func (s *Store) SendTwoFactorReminder(ctx context.Context, id uuid.UUID) error {
	if s.emailJobs == nil {
		return ErrEmailDeliveryUnavailable
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var active, has bool
		var wait *float64
		// The lock makes two reminders sent at once run one after the other.
		err := tx.QueryRow(ctx, `SELECT u.deactivated_at IS NULL, `+hasSecondStep+`,
				extract(epoch FROM u.two_factor_reminded_at + make_interval(secs => $2) - now())::float8
			FROM users u WHERE u.id = $1 FOR NO KEY UPDATE OF u`, id, twoFactorReminderInterval.Seconds()).Scan(&active, &has, &wait)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return ErrNotFound
		case err != nil:
			return err
		case !active:
			return ValidationError{Msg: "reactivate the user before sending a reminder"}
		case has:
			return ValidationError{Msg: "this person already has a second step"}
		case wait != nil && *wait > 0:
			return ReminderTooSoonError{RetryAfter: time.Duration(*wait * float64(time.Second))}
		}
		if _, err := tx.Exec(ctx, `UPDATE users SET two_factor_reminded_at = now() WHERE id = $1`, id); err != nil {
			return err
		}
		_, err = s.emailJobs.InsertTx(ctx, tx, TwoFactorReminderMailArgs{UserID: id}, nil)
		return err
	})
}

// ResetTwoFactor removes every second step of someone who can no longer use
// them, the authenticator app with its recovery codes and the passkeys, ends all
// their sessions and queues a mail that tells them. Their password, API tokens
// and OAuth grants stay. It returns ErrTwoFactorNotEnabled when there is nothing
// to remove. Without a mailer the reset still happens, unannounced.
func (s *Store) ResetTwoFactor(ctx context.Context, userID uuid.UUID) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// The lock waits out a sign-in in flight (see insertLoginSession), so its
		// session is there to delete.
		tag, err := tx.Exec(ctx, `SELECT 1 FROM users WHERE id = $1 FOR NO KEY UPDATE`, userID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		totp, err := tx.Exec(ctx, `DELETE FROM user_totp WHERE user_id = $1 AND enabled`, userID)
		if err != nil {
			return err
		}
		passkeys, err := tx.Exec(ctx, `DELETE FROM passkey_credentials WHERE user_id = $1`, userID)
		if err != nil {
			return err
		}
		if totp.RowsAffected()+passkeys.RowsAffected() == 0 {
			return ErrTwoFactorNotEnabled
		}
		if _, err := tx.Exec(ctx, `DELETE FROM admin_sessions WHERE user_id = $1`, userID); err != nil {
			return err
		}
		if s.emailJobs == nil {
			return nil
		}
		_, err = s.emailJobs.InsertTx(ctx, tx, TwoFactorResetMailArgs{UserID: userID}, nil)
		return err
	})
}

// TwoFactorReminderMailArgs asks one user to set up a second step.
type TwoFactorReminderMailArgs struct {
	UserID uuid.UUID `json:"user_id"`
}

func (TwoFactorReminderMailArgs) Kind() string { return "two_factor_reminder_mail" }

func (TwoFactorReminderMailArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{MaxAttempts: 10}
}

// TwoFactorResetMailArgs tells one user that an administrator removed their
// second steps.
type TwoFactorResetMailArgs struct {
	UserID uuid.UUID `json:"user_id"`
}

func (TwoFactorResetMailArgs) Kind() string { return "two_factor_reset_mail" }

func (TwoFactorResetMailArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{MaxAttempts: 10}
}

type TwoFactorReminderWorker struct {
	river.WorkerDefaults[TwoFactorReminderMailArgs]
	pool     *pgxpool.Pool
	mailer   Mailer
	adminURL string
}

// NewTwoFactorReminderWorker sends reminders through mailer, with a link to
// adminURL's account security page.
func NewTwoFactorReminderWorker(pool *pgxpool.Pool, mailer Mailer, adminURL string) *TwoFactorReminderWorker {
	return &TwoFactorReminderWorker{pool: pool, mailer: mailer, adminURL: strings.TrimRight(adminURL, "/")}
}

func (w *TwoFactorReminderWorker) Work(ctx context.Context, job *river.Job[TwoFactorReminderMailArgs]) error {
	var email string
	var deadline *time.Time
	// Someone who set it up, or lost their account, since the job was queued has
	// nothing to be reminded of.
	err := w.pool.QueryRow(ctx, `SELECT u.email, `+twoFactorDeadline+`
		FROM users u LEFT JOIN two_factor_policy tp ON tp.id
		WHERE u.id = $1 AND u.deactivated_at IS NULL AND NOT `+hasSecondStep, job.Args.UserID).Scan(&email, &deadline)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return w.mailer.Send(ctx, twoFactorReminderMail(w.adminURL, email, deadline, time.Now()))
}

type TwoFactorResetWorker struct {
	river.WorkerDefaults[TwoFactorResetMailArgs]
	pool     *pgxpool.Pool
	mailer   Mailer
	adminURL string
}

// NewTwoFactorResetWorker sends the notices of ResetTwoFactor through mailer.
func NewTwoFactorResetWorker(pool *pgxpool.Pool, mailer Mailer, adminURL string) *TwoFactorResetWorker {
	return &TwoFactorResetWorker{pool: pool, mailer: mailer, adminURL: strings.TrimRight(adminURL, "/")}
}

func (w *TwoFactorResetWorker) Work(ctx context.Context, job *river.Job[TwoFactorResetMailArgs]) error {
	var email string
	err := w.pool.QueryRow(ctx, `SELECT email FROM users WHERE id = $1 AND deactivated_at IS NULL`, job.Args.UserID).Scan(&email)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return w.mailer.Send(ctx, twoFactorResetMail(w.adminURL, email))
}
