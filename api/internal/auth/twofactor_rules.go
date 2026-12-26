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
// latest of the stored times: when the role began to need one, when u got it and
// when a method that u had set up stopped counting. rp is as in hasSecondStep.
func twoFactorDeadline(rp string) string {
	return `(CASE WHEN u.role = ANY (tp.required_roles) THEN
		GREATEST((tp.required_since ->> u.role)::timestamptz, u.role_since, ` + methodOffSince(rp) + `)
		+ make_interval(secs => tp.grace_days * 86400) END)`
}

// methodOffSince is when a method that user u had set up stopped counting under
// two_factor_policy tp, or null. rp is as in hasSecondStep.
func methodOffSince(rp string) string {
	return `GREATEST(u.method_off_since,
			CASE WHEN EXISTS (SELECT 1 FROM user_totp t WHERE t.user_id = u.id AND t.enabled) THEN tp.app_off_since END,
			CASE WHEN EXISTS (SELECT 1 FROM passkey_credentials k
				WHERE k.user_id = u.id AND k.rp_id = ` + rp + ` AND NOT k.clone_warning AND k.created_at < tp.passkey_off_since) THEN tp.passkey_off_since END)`
}

// keepDays stores what twoFactorDeadline reads from the user's methods. Whatever
// deletes a method calls it first, with the user's row locked, so that the days
// to set up another one stay. rp is Store.passkeyRP.
func keepDays(ctx context.Context, tx pgx.Tx, rp string, userID uuid.UUID) error {
	_, err := tx.Exec(ctx, `UPDATE users u SET method_off_since = `+methodOffSince("$2")+`
		FROM two_factor_policy tp WHERE u.id = $1 AND tp.id AND (tp.app_off_since IS NOT NULL OR tp.passkey_off_since IS NOT NULL)`, userID, rp)
	return err
}

// The names of the methods in TwoFactorPolicy.AllowedMethods.
const (
	SecondStepApp     = "totp"
	SecondStepPasskey = "passkey"
)

// appCounts tells whether an authenticator app is a second step under
// two_factor_policy tp. rp is the query parameter that holds Store.passkeyRP. A
// server without passkeys counts it whatever the policy says, or a policy of
// passkeys only would leave nobody a way in.
func appCounts(rp string) string {
	return `(` + appOffSince(rp) + ` IS NULL)`
}

// appOffSince is when the authenticator app stopped counting, null while it
// counts. rp is as in appCounts.
func appOffSince(rp string) string {
	return `(CASE WHEN ` + rp + ` <> '' THEN tp.app_off_since END)`
}

// hasSecondStep matches a user u with a second step that counts under
// two_factor_policy tp: an authenticator app or a passkey. It is the one
// definition for sign-in, deadlines, counts and lists. rp is the query parameter
// that holds Store.passkeyRP. A passkey for another address and one marked as
// cloned open nothing, so they do not count.
func hasSecondStep(rp string) string {
	return `(` + appCounts(rp) + ` AND EXISTS (SELECT 1 FROM user_totp t WHERE t.user_id = u.id AND t.enabled)
		OR tp.passkey_off_since IS NULL AND EXISTS (SELECT 1 FROM passkey_credentials k
			WHERE k.user_id = u.id AND k.rp_id = ` + rp + ` AND NOT k.clone_warning))`
}

// passkeyRP is the relying party ID that this server accepts passkeys for, empty
// while passkeys are off.
func (s *Store) passkeyRP() string {
	if s.passkeys == nil {
		return ""
	}
	return s.passkeys.rpID
}

// CanProveSecondStep reports whether the user has an authenticator app or a
// passkey that works here, whether or not it counts as a second step.
func (s *Store) CanProveSecondStep(ctx context.Context, userID uuid.UUID) (bool, error) {
	var can bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM user_totp WHERE user_id = $1 AND enabled)
		OR EXISTS (SELECT 1 FROM passkey_credentials WHERE user_id = $1 AND rp_id = $2 AND NOT clone_warning)`, userID, s.passkeyRP()).Scan(&can)
	return can, err
}

// HasSecondStep reports whether the user has a second step that counts.
func (s *Store) HasSecondStep(ctx context.Context, userID uuid.UUID) (bool, error) {
	var has bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users u LEFT JOIN two_factor_policy tp ON tp.id
		WHERE u.id = $1 AND `+hasSecondStep("$2")+`)`, userID, s.passkeyRP()).Scan(&has)
	return has, err
}

// RoleSecondSteps counts a role's active people by whether they have a second
// step.
type RoleSecondSteps struct {
	Role    Role  `json:"role"`
	With    int64 `json:"with_second_step"`
	Without int64 `json:"without_second_step"`
}

// secondStepCounts returns every role, also one that nobody has.
func (s *Store) secondStepCounts(ctx context.Context) ([]RoleSecondSteps, error) {
	rows, err := s.pool.Query(ctx, `SELECT r.key, count(u.id) FILTER (WHERE `+hasSecondStep("$1")+`), count(u.id) FILTER (WHERE NOT `+hasSecondStep("$1")+`)
		FROM roles r
		LEFT JOIN users u ON u.role = r.key AND u.deactivated_at IS NULL
		LEFT JOIN `+oneTwoFactorPolicy+` ON tp.id
		GROUP BY r.key ORDER BY `+roleOrder, s.passkeyRP())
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
		err := tx.QueryRow(ctx, `SELECT u.deactivated_at IS NULL, `+hasSecondStep("$3")+`,
				extract(epoch FROM u.two_factor_reminded_at + make_interval(secs => $2) - now())::float8
			FROM users u LEFT JOIN two_factor_policy tp ON tp.id
			WHERE u.id = $1 FOR NO KEY UPDATE OF u`, id, twoFactorReminderInterval.Seconds(), s.passkeyRP()).Scan(&active, &has, &wait)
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
		if err := keepDays(ctx, tx, s.passkeyRP(), userID); err != nil {
			return err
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
		if err := endTrust(ctx, tx, userID); err != nil {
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
	pool      *pgxpool.Pool
	mailer    Mailer
	adminURL  string
	passkeyRP string
}

// NewTwoFactorReminderWorker sends reminders through mailer, with a link to
// adminURL's account security page. passkeyRP is the relying party ID of the
// server's passkeys, empty while they are off.
func NewTwoFactorReminderWorker(pool *pgxpool.Pool, mailer Mailer, adminURL, passkeyRP string) *TwoFactorReminderWorker {
	return &TwoFactorReminderWorker{pool: pool, mailer: mailer, adminURL: strings.TrimRight(adminURL, "/"), passkeyRP: passkeyRP}
}

func (w *TwoFactorReminderWorker) Work(ctx context.Context, job *river.Job[TwoFactorReminderMailArgs]) error {
	var email string
	var deadline *time.Time
	var app bool
	// Someone who set it up, or lost their account, since the job was queued has
	// nothing to be reminded of.
	err := w.pool.QueryRow(ctx, `SELECT u.email, `+twoFactorDeadline("$2")+`, `+appCounts("$2")+`
		FROM users u LEFT JOIN two_factor_policy tp ON tp.id
		WHERE u.id = $1 AND u.deactivated_at IS NULL AND NOT `+hasSecondStep("$2"), job.Args.UserID, w.passkeyRP).Scan(&email, &deadline, &app)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return w.mailer.Send(ctx, twoFactorReminderMail(w.adminURL, email, deadline, time.Now(), app))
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
