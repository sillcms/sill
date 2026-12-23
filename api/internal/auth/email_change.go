package auth

import (
	"context"
	"errors"
	"fmt"
	"net/mail"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/db"
)

// EmailChangeLifetime is how long a confirmation link stays valid after it is
// requested or resent.
const EmailChangeLifetime = 24 * time.Hour

var (
	ErrEmailManaged            = errors.New("email is managed by an external identity provider")
	ErrEmailTaken              = db.Conflict("that email address is already in use")
	ErrInvalidEmailChangeToken = errors.New("invalid email change link")
	ErrExpiredEmailChangeToken = errors.New("expired email change link")
	// ErrEmailDeliveryUnavailable means no mailer is configured, so a
	// confirmation link could not reach the new address.
	ErrEmailDeliveryUnavailable = errors.New("email delivery is not configured")
)

// EmailChange is a pending change of the user's sign-in address.
type EmailChange struct {
	NewEmail  string    `json:"new_email"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

// JobInserter queues River jobs in the caller's transaction; *river.Client[pgx.Tx] is one.
type JobInserter interface {
	InsertTx(ctx context.Context, tx pgx.Tx, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error)
}

// SetEmailJobs sets the queue that email change requests, password reset
// emails and invitations send their mail through. Set it only when an
// EmailChangeWorker, a PasswordResetWorker and an InviteWorker with a mailer
// work that queue; until then those requests return
// ErrEmailDeliveryUnavailable.
func (s *Store) SetEmailJobs(jobs JobInserter) {
	s.emailJobs = jobs
}

// EmailChangeAvailable reports why the user cannot change their email at all:
// ErrEmailManaged when an identity provider owns it, then
// ErrEmailDeliveryUnavailable when no mail can be sent. Callers check it
// before asking for the password, so a refused request spends no attempt.
func (s *Store) EmailChangeAvailable(ctx context.Context, userID uuid.UUID) error {
	_, err := s.emailChangeSource(ctx, userID)
	return err
}

func (s *Store) emailChangeSource(ctx context.Context, userID uuid.UUID) (string, error) {
	var current string
	var managedBy *string
	err := s.pool.QueryRow(ctx, `SELECT email, email_managed_by FROM users WHERE id = $1`, userID).Scan(&current, &managedBy)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	if managedBy != nil {
		return "", ErrEmailManaged
	}
	if s.emailJobs == nil {
		return "", ErrEmailDeliveryUnavailable
	}
	return current, nil
}

// RequestEmailChange replaces any pending change with one to newEmail. It
// queues the confirmation link to the new address and a notice to the old
// one. The caller must already have verified the current password. It returns
// ErrInvalidToken when via, the credential that asked, was revoked meanwhile, so
// a request that overlaps a password reset leaves no change behind.
func (s *Store) RequestEmailChange(ctx context.Context, userID uuid.UUID, via Credential, newEmail string) (EmailChange, error) {
	newEmail = normalizeEmail(newEmail)
	if addr, err := mail.ParseAddress(newEmail); err != nil || addr.Address != newEmail || len(newEmail) > 320 {
		return EmailChange{}, ValidationError{Msg: "new_email must be a valid email address", Field: "new_email"}
	}
	current, err := s.emailChangeSource(ctx, userID)
	if err != nil {
		return EmailChange{}, err
	}
	if newEmail == current {
		return EmailChange{}, ValidationError{Msg: "new_email is already your email address", Field: "new_email"}
	}
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) (EmailChange, error) {
		if err := holdSignIns(ctx, tx, userID, via); err != nil {
			return EmailChange{}, err
		}
		var taken bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE email = $1)`, newEmail).Scan(&taken); err != nil {
			return EmailChange{}, err
		}
		if taken {
			return EmailChange{}, ErrEmailTaken
		}
		var out EmailChange
		err := tx.QueryRow(ctx, `INSERT INTO email_changes (user_id, new_email, expires_at)
			VALUES ($1, $2, now() + make_interval(secs => $3))
			ON CONFLICT (user_id) DO UPDATE SET new_email = EXCLUDED.new_email, token_hash = NULL,
				expires_at = EXCLUDED.expires_at, created_at = now()
			RETURNING new_email, created_at, expires_at`, userID, newEmail, EmailChangeLifetime.Seconds()).
			Scan(&out.NewEmail, &out.CreatedAt, &out.ExpiresAt)
		if err != nil {
			return EmailChange{}, err
		}
		if _, err := s.emailJobs.InsertTx(ctx, tx, EmailChangeMailArgs{UserID: userID}, nil); err != nil {
			return EmailChange{}, err
		}
		if _, err := s.emailJobs.InsertTx(ctx, tx, EmailChangeMailArgs{UserID: userID, NoticeTo: current, NewEmail: newEmail}, nil); err != nil {
			return EmailChange{}, err
		}
		return out, nil
	})
}

// PendingEmailChange returns the user's pending change, expired or not.
func (s *Store) PendingEmailChange(ctx context.Context, userID uuid.UUID) (EmailChange, error) {
	var out EmailChange
	err := s.pool.QueryRow(ctx, `SELECT new_email, created_at, expires_at FROM email_changes WHERE user_id = $1`, userID).
		Scan(&out.NewEmail, &out.CreatedAt, &out.ExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return EmailChange{}, ErrNotFound
	}
	return out, err
}

// ResendEmailChange restarts the pending change's lifetime and queues a new
// confirmation link, which replaces the one sent before.
func (s *Store) ResendEmailChange(ctx context.Context, userID uuid.UUID) (EmailChange, error) {
	if s.emailJobs == nil {
		return EmailChange{}, ErrEmailDeliveryUnavailable
	}
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) (EmailChange, error) {
		var out EmailChange
		err := tx.QueryRow(ctx, `UPDATE email_changes SET token_hash = NULL,
				expires_at = now() + make_interval(secs => $2)
			WHERE user_id = $1
			RETURNING new_email, created_at, expires_at`, userID, EmailChangeLifetime.Seconds()).
			Scan(&out.NewEmail, &out.CreatedAt, &out.ExpiresAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return EmailChange{}, ErrNotFound
		}
		if err != nil {
			return EmailChange{}, err
		}
		if _, err := s.emailJobs.InsertTx(ctx, tx, EmailChangeMailArgs{UserID: userID}, nil); err != nil {
			return EmailChange{}, err
		}
		return out, nil
	})
}

// CancelEmailChange drops the pending change, so its link stops working.
func (s *Store) CancelEmailChange(ctx context.Context, userID uuid.UUID) error {
	res, err := s.pool.Exec(ctx, `DELETE FROM email_changes WHERE user_id = $1`, userID)
	if err != nil {
		return err
	}
	if res.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ConfirmEmailChange spends a confirmation link and moves the user to the new
// address. Reset links already mailed to the old address stop working.
func (s *Store) ConfirmEmailChange(ctx context.Context, token string) (User, error) {
	if !validHex64(token) {
		return User{}, ErrInvalidEmailChangeToken
	}
	tokenHash := HashToken(token)
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) (User, error) {
		// The user's row is locked before the change's, the order revokeSignIns
		// takes them in, so a confirmation racing a password reset cannot
		// deadlock and then sees that the reset removed the change.
		var userID uuid.UUID
		err := tx.QueryRow(ctx, `SELECT u.id FROM email_changes c JOIN users u ON u.id = c.user_id
			WHERE c.token_hash = $1 FOR UPDATE OF u`, tokenHash[:]).Scan(&userID)
		if errors.Is(err, pgx.ErrNoRows) {
			return User{}, ErrInvalidEmailChangeToken
		}
		if err != nil {
			return User{}, err
		}
		var newEmail string
		var expired bool
		err = tx.QueryRow(ctx, `SELECT new_email, expires_at <= now() FROM email_changes
			WHERE token_hash = $1 AND user_id = $2 FOR UPDATE`, tokenHash[:], userID).Scan(&newEmail, &expired)
		if errors.Is(err, pgx.ErrNoRows) {
			return User{}, ErrInvalidEmailChangeToken
		}
		if err != nil {
			return User{}, err
		}
		if expired {
			return User{}, ErrExpiredEmailChangeToken
		}
		u, err := scanUser(tx.QueryRow(ctx, `UPDATE users SET email = $2, updated_at = now()
			WHERE id = $1 AND email_managed_by IS NULL RETURNING `+userCols, userID, newEmail))
		if db.IsUniqueViolation(err) {
			return User{}, ErrEmailTaken
		}
		if errors.Is(err, ErrNotFound) {
			return User{}, ErrEmailManaged
		}
		if err != nil {
			return User{}, err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM email_changes WHERE user_id = $1`, userID); err != nil {
			return User{}, err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM password_reset_tokens WHERE user_id = $1`, userID); err != nil {
			return User{}, err
		}
		return u, nil
	})
}

// Mail is one plain-text message.
type Mail struct {
	To      string
	Subject string
	Text    string
}

// Mailer delivers mail. Send returns an error when River should retry.
type Mailer interface {
	Send(ctx context.Context, m Mail) error
}

// EmailChangeMailArgs is the confirmation link to the pending address, or,
// when NoticeTo is set, the notice to the old address.
type EmailChangeMailArgs struct {
	UserID   uuid.UUID `json:"user_id"`
	NoticeTo string    `json:"notice_to,omitempty"`
	NewEmail string    `json:"new_email,omitempty"`
}

func (EmailChangeMailArgs) Kind() string { return "email_change_mail" }

func (EmailChangeMailArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{MaxAttempts: 10}
}

type EmailChangeWorker struct {
	river.WorkerDefaults[EmailChangeMailArgs]
	pool     *pgxpool.Pool
	mailer   Mailer
	adminURL string
}

// NewEmailChangeWorker sends email change mail through mailer. Links point at
// adminURL's confirm-email page.
func NewEmailChangeWorker(pool *pgxpool.Pool, mailer Mailer, adminURL string) *EmailChangeWorker {
	return &EmailChangeWorker{pool: pool, mailer: mailer, adminURL: strings.TrimRight(adminURL, "/")}
}

func (w *EmailChangeWorker) Work(ctx context.Context, job *river.Job[EmailChangeMailArgs]) error {
	if job.Args.NoticeTo != "" {
		return w.mailer.Send(ctx, Mail{
			To:      job.Args.NoticeTo,
			Subject: "Your sign-in email is about to change",
			Text: fmt.Sprintf("Someone signed in to your account asked to change its email address to %s.\n\n"+
				"Nothing changes until the new address is confirmed. If this was not you, "+
				"sign in, cancel the change and change your password.\n", job.Args.NewEmail),
		})
	}
	// The token is issued here rather than at request time so its plaintext
	// is never stored; a retry replaces the link an earlier attempt sent.
	token, err := randomHex()
	if err != nil {
		return err
	}
	tokenHash := HashToken(token)
	var newEmail string
	err = w.pool.QueryRow(ctx, `UPDATE email_changes SET token_hash = $2
		WHERE user_id = $1 AND expires_at > now() RETURNING new_email`, job.Args.UserID, tokenHash[:]).Scan(&newEmail)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return w.mailer.Send(ctx, Mail{
		To:      newEmail,
		Subject: "Confirm your new sign-in email",
		Text: fmt.Sprintf("Open this link to make %s your sign-in email:\n\n%s/confirm-email#token=%s\n\n"+
			"The link works once and expires in %d hours.\n", newEmail, w.adminURL, token, int(EmailChangeLifetime.Hours())),
	})
}
