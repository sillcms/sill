package auth

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"gocms/api/internal/db"
)

const maxUserQuery = 200

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// DirectoryUser is a user as administrators see them in the user directory.
type DirectoryUser struct {
	User
	CanPublish     bool       `json:"can_publish"`
	CanEditEntries bool       `json:"can_edit_entries"`
	DeactivatedAt  *time.Time `json:"deactivated_at"`
	// LastActiveAt is the later of the newest session activity and the newest
	// successful sign-in, so signing out does not erase it.
	LastActiveAt *time.Time `json:"last_active_at"`
	// TwoFactorUnreadable means no configured key opens the user's two-step
	// verification secret, so their codes fail until it is reset.
	TwoFactorUnreadable bool `json:"two_factor_unreadable"`
	// HasSecondStep means they set up an authenticator app or a passkey that
	// counts under the site's rules. It is nil where the reader has no need to
	// know that a password alone opens the account.
	HasSecondStep *bool `json:"has_second_step,omitempty"`
	// EmailMark is why Email gets no notification mail: "returned" for mail that
	// came back for good, "spam" when its owner marked one as spam, or nil.
	EmailMark *string `json:"email_mark"`
}

// Person is the part of a user that anyone signed in to the admin may see,
// for example to pick a reviewer.
type Person struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
	Role Role      `json:"role"`
	// RoleName is what the site calls the role.
	RoleName       string `json:"role_name"`
	CanEditEntries bool   `json:"can_edit_entries"`
}

// UserFilter narrows a user listing. Status is "active", "deactivated" or ""
// for both. SecondStep is "missing" for people without a second step, or "" for
// everyone. CanEditEntries, when set, keeps only the users whose role may or may
// not edit entries.
type UserFilter struct {
	Q              string
	Role           string
	Status         string
	SecondStep     string
	CanEditEntries *bool
	Limit          int
	Offset         int
}

// UserChange holds the fields of a user to change; nil fields stay as they are.
type UserChange struct {
	Role       *Role
	CanPublish *bool
}

func (f UserFilter) validate() (pattern string, err error) {
	if f.Role != "" {
		// A role that the site no longer has matches nobody.
		if _, err := ParseRole(f.Role); err != nil {
			return "", err
		}
	}
	switch {
	case utf8.RuneCountInString(f.Q) > maxUserQuery:
		return "", ValidationError{Msg: fmt.Sprintf("q must be at most %d characters", maxUserQuery), Field: "q"}
	case !utf8.ValidString(f.Q) || strings.ContainsRune(f.Q, 0):
		return "", ValidationError{Msg: "q must be valid text", Field: "q"}
	case f.Status != "" && f.Status != "active" && f.Status != "deactivated":
		return "", ValidationError{Msg: "status must be active or deactivated", Field: "status"}
	case f.SecondStep != "" && f.SecondStep != "missing":
		return "", ValidationError{Msg: "second_step must be missing", Field: "second_step"}
	}
	if q := strings.TrimSpace(f.Q); q != "" {
		pattern = "%" + likeEscaper.Replace(q) + "%"
	}
	return pattern, nil
}

// directoryCols and directoryWhere read directoryFrom and take Store.passkeyRP
// as $1.
var directoryCols = `u.id, u.email, u.name, ` + RoleColumn("u.role") + `, u.created_at, u.updated_at, NOT u.can_publish, u.deactivated_at,
	GREATEST(
		(SELECT max(s.last_seen_at) FROM admin_sessions s WHERE s.user_id = u.id),
		(SELECT max(l.created_at) FROM login_history l WHERE l.user_id = u.id AND l.success)),
	(SELECT t.secret_ciphertext FROM user_totp t WHERE t.user_id = u.id AND t.enabled),
	` + hasSecondStep("$1") + `,
	(SELECT m.kind FROM marked_addresses m WHERE m.address = lower(u.email))`

const directoryFrom = ` FROM users u LEFT JOIN ` + oneTwoFactorPolicy + ` ON tp.id`

// canEditEntriesSQL is the role rule of CanEditEntries for the user row u. The
// four built-in roles all hold entries:edit_own; for a custom role only its
// stored capabilities say so.
const canEditEntriesSQL = `(u.role IN ('administrator', 'editor', 'author', 'contributor')
	OR EXISTS (SELECT 1 FROM roles held WHERE held.key = u.role AND 'entries:edit_own' = ANY(held.capabilities)))`

var directoryWhere = `($2 = '' OR u.name ILIKE $2 OR u.email ILIKE $2)
	AND ($3 = '' OR u.role = $3)
	AND ($4 = '' OR ($4 = 'active') = (u.deactivated_at IS NULL))
	AND ($5 = '' OR NOT ` + hasSecondStep("$1") + `)
	AND ($6::boolean IS NULL OR ` + canEditEntriesSQL + ` = $6)`

// directoryUser reads one user inside tx.
func (s *Store) directoryUser(ctx context.Context, tx pgx.Tx, id uuid.UUID) (DirectoryUser, error) {
	return s.scanDirectoryUser(tx.QueryRow(ctx, `SELECT `+directoryCols+directoryFrom+` WHERE u.id = $2`, s.passkeyRP(), id))
}

func (s *Store) scanDirectoryUser(row pgx.Row) (DirectoryUser, error) {
	var d DirectoryUser
	var sealed *string
	err := row.Scan(&d.ID, &d.Email, &d.Name, d.ScanRole(), &d.CreatedAt, &d.UpdatedAt, &d.PublishingWithdrawn,
		&d.DeactivatedAt, &d.LastActiveAt, &sealed, &d.HasSecondStep, &d.EmailMark)
	if errors.Is(err, pgx.ErrNoRows) {
		return DirectoryUser{}, ErrNotFound
	}
	d.CanPublish = d.Has(CapEntriesPublishOwn)
	d.CanEditEntries = d.Has(CapEntriesEditOwn)
	d.TwoFactorUnreadable = sealed != nil && s.totpCipher != nil && !s.totpCipher.opens(*sealed)
	return d, err
}

// ListDirectory returns the users matching f, ordered by email, and how many
// match in all. q matches name or email.
func (s *Store) ListDirectory(ctx context.Context, f UserFilter) ([]DirectoryUser, int64, error) {
	pattern, err := f.validate()
	if err != nil {
		return nil, 0, err
	}
	var total int64
	if err := s.pool.QueryRow(ctx, `SELECT count(*)`+directoryFrom+` WHERE `+directoryWhere,
		s.passkeyRP(), pattern, f.Role, f.Status, f.SecondStep, f.CanEditEntries).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.pool.Query(ctx, `SELECT `+directoryCols+directoryFrom+` WHERE `+directoryWhere+`
		ORDER BY u.email LIMIT $7 OFFSET $8`, s.passkeyRP(), pattern, f.Role, f.Status, f.SecondStep, f.CanEditEntries, f.Limit, f.Offset)
	if err != nil {
		return nil, 0, err
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (DirectoryUser, error) { return s.scanDirectoryUser(row) })
	if err != nil {
		return nil, 0, err
	}
	return list, total, nil
}

// SearchPeople returns active users matching f, ordered by name, and how many
// match in all. q matches the name only, so the search cannot be used to
// probe for email addresses; f.Status and f.SecondStep are ignored.
func (s *Store) SearchPeople(ctx context.Context, f UserFilter) ([]Person, int64, error) {
	f.Status, f.SecondStep = "", ""
	pattern, err := f.validate()
	if err != nil {
		return nil, 0, err
	}
	const where = `u.deactivated_at IS NULL AND ($1 = '' OR u.name ILIKE $1) AND ($2 = '' OR u.role = $2)
		AND ($3::boolean IS NULL OR ` + canEditEntriesSQL + ` = $3)`
	var total int64
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM users u WHERE `+where, pattern, f.Role, f.CanEditEntries).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.pool.Query(ctx, `SELECT u.id, u.name, `+RoleColumn("u.role")+`, r.label FROM users u JOIN roles r ON r.key = u.role WHERE `+where+`
		ORDER BY u.name, u.id LIMIT $4 OFFSET $5`, pattern, f.Role, f.CanEditEntries, f.Limit, f.Offset)
	if err != nil {
		return nil, 0, err
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Person, error) {
		var p Person
		var u User
		err := row.Scan(&p.ID, &p.Name, u.ScanRole(), &p.RoleName)
		p.Role, p.CanEditEntries = u.Role, u.Has(CapEntriesEditOwn)
		return p, err
	})
	if err != nil {
		return nil, 0, err
	}
	return list, total, nil
}

// UpdateUser changes a user's role, publishing permission or both in one
// transaction.
func (s *Store) UpdateUser(ctx context.Context, id uuid.UUID, in UserChange) (DirectoryUser, error) {
	if in.Role == nil && in.CanPublish == nil {
		return DirectoryUser{}, ValidationError{Msg: "give role, can_publish or both"}
	}
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) (DirectoryUser, error) {
		if _, err := updateUserTx(ctx, tx, id, in); err != nil {
			return DirectoryUser{}, err
		}
		return s.directoryUser(ctx, tx, id)
	})
}

// updateUserTx applies in. A role change signs the user out of the admin, and
// a role without a capability of the previous one also ends their OAuth grants.
func updateUserTx(ctx context.Context, tx pgx.Tx, id uuid.UUID, in UserChange) (User, error) {
	if in.Role != nil && *in.Role == RoleAdministrator {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(`+promotionLockKey+`)`, id); err != nil {
			return User{}, err
		}
	}
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock_shared(`+roleMembersLockKey+`)`); err != nil {
		return User{}, err
	}
	work, err := lockScheduledWorkTx(ctx, tx, []uuid.UUID{id}, false)
	if err != nil {
		return User{}, err
	}
	if in.Role != nil && *in.Role != RoleAdministrator {
		if err := keepAnAdministrator(ctx, tx, id); err != nil {
			return User{}, err
		}
	}
	was, err := lockUserTx(ctx, tx, id)
	if err != nil {
		return User{}, err
	}
	var before User
	if err := tx.QueryRow(ctx, `SELECT `+RoleColumn("users.role")+` FROM users WHERE id = $1`, id).Scan(before.ScanRole()); errors.Is(err, pgx.ErrNoRows) {
		return User{}, ErrNotFound
	} else if err != nil {
		return User{}, err
	}
	previous := before.grant()
	next := previous
	if in.Role != nil {
		if next, err = holdRole(ctx, tx, *in.Role, "role"); err != nil {
			return User{}, err
		}
	}
	if err := validatePublishing(next, in.CanPublish); err != nil {
		return User{}, err
	}
	u, err := scanUser(tx.QueryRow(ctx, `UPDATE users SET role = $2, can_publish = COALESCE($3, can_publish), updated_at = now(),
			role_since = CASE WHEN role = $2 THEN role_since ELSE now() END
		WHERE id = $1 RETURNING `+userCols, id, string(next.role), in.CanPublish))
	if err != nil {
		return User{}, err
	}
	if in.Role != nil {
		if _, err := tx.Exec(ctx, `DELETE FROM admin_sessions WHERE user_id = $1`, id); err != nil {
			return User{}, err
		}
		if err := endTrust(ctx, tx, id); err != nil {
			return User{}, err
		}
	}
	if err := work.stopTx(ctx, tx, was, &u); err != nil {
		return User{}, err
	}
	if previous.role == RoleAdministrator && next.role != RoleAdministrator {
		// Only administrators send invites, so a link must not outlive the role.
		if _, err := tx.Exec(ctx, `UPDATE user_invites SET revoked_at = now()
			WHERE invited_by = $1 AND used_at IS NULL AND revoked_at IS NULL`, id); err != nil {
			return User{}, err
		}
	}
	if !previous.within(next) {
		if err := endAppGrantsTx(ctx, tx, []uuid.UUID{id}); err != nil {
			return User{}, err
		}
	}
	return u, nil
}

// endAppGrantsTx ends every app grant of users. The caller holds their rows
// locked, so that no grant is issued meanwhile.
func endAppGrantsTx(ctx context.Context, tx pgx.Tx, users []uuid.UUID) error {
	for _, table := range []string{"oauth_authorization_codes", "oauth_access_tokens", "oauth_refresh_tokens"} {
		if _, err := tx.Exec(ctx, `DELETE FROM `+table+` WHERE user_id = ANY($1)`, users); err != nil {
			return err
		}
	}
	return nil
}

// promotionLockKey is the advisory lock on becoming an administrator, for user
// $1. afterEndingAccess holds it over both transactions, so the user has one
// answer to "administrator?" in both. It is taken before any row lock.
const promotionLockKey = `hashtextextended('user_promotion:' || $1::text, 0)`

// leaveLockTimeout bounds how long DeactivateUser and DeleteUser wait for each lock.
// A variable so that tests can shorten it.
var leaveLockTimeout = 5 * time.Second

// errUserBusy reports a deactivation or deletion that did not get its locks.
var errUserBusy = db.Conflict("the user is still active because their account or an entry of theirs is being changed; try again in a few seconds")

// errUserBusyAccessEnded is errUserBusy once endAccess has committed.
var errUserBusyAccessEnded = db.Conflict("the user is still active because their account or an entry of theirs is being changed; their sessions and tokens have already ended, so try again in a few seconds")

func limitLeaveWaitTx(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `SELECT set_config('lock_timeout', $1, true)`, leaveLockTimeout.String())
	return err
}

// DeactivateUser stops a user from signing in and ends every session, API
// token and OAuth grant they hold and any pending email change. It is a
// conflict, with the user still active, when another write keeps their account,
// a session or token of theirs, or their scheduled work locked. Their entries, media
// and other work stay; what they scheduled, or wrote and could publish, no longer
// goes live by itself, as when a user loses publishing. The last active administrator cannot be deactivated.
func (s *Store) DeactivateUser(ctx context.Context, id uuid.UUID) (DirectoryUser, error) {
	var u DirectoryUser
	err := s.afterEndingAccess(ctx, id, func(tx pgx.Tx) error {
		work, err := lockScheduledWorkTx(ctx, tx, []uuid.UUID{id}, false)
		if err != nil {
			return err
		}
		if err := keepAnAdministrator(ctx, tx, id); err != nil {
			return err
		}
		// The lock conflicts with the share lock a sign-in takes before it
		// inserts a session (insertLoginSession), so no session can appear after
		// the deletes below.
		was, err := lockUserTx(ctx, tx, id)
		if err != nil {
			return err
		}
		var exists bool
		err = tx.QueryRow(ctx, `SELECT true FROM users WHERE id = $1`, id).Scan(&exists)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		// In the order of endAccess.
		if _, err := tx.Exec(ctx, `DELETE FROM admin_sessions WHERE user_id = $1`, id); err != nil {
			return err
		}
		if err := endAppGrantsTx(ctx, tx, []uuid.UUID{id}); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `WITH api AS (DELETE FROM api_tokens WHERE user_id = $1),
			resets AS (DELETE FROM password_reset_tokens WHERE user_id = $1),
			email AS (DELETE FROM email_changes WHERE user_id = $1),
			invites AS (UPDATE user_invites SET revoked_at = now()
				WHERE invited_by = $1 AND used_at IS NULL AND revoked_at IS NULL)
			UPDATE users SET deactivated_at = COALESCE(deactivated_at, now()), updated_at = now()
			WHERE id = $1`, id); err != nil {
			return err
		}
		if err := endTrust(ctx, tx, id); err != nil {
			return err
		}
		if err := work.stopTx(ctx, tx, was, nil); err != nil {
			return err
		}
		u, err = s.directoryUser(ctx, tx, id)
		return err
	})
	if err != nil {
		return DirectoryUser{}, err
	}
	return u, nil
}

// afterEndingAccess runs endAccess for user id and then fn, which deactivates or
// deletes them, in a second transaction on the same session. It is errUserBusy
// when either waits too long for a lock or PostgreSQL ends it to break a deadlock.
func (s *Store) afterEndingAccess(ctx context.Context, id uuid.UUID, fn func(pgx.Tx) error) error {
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	// The end of the session drops the lock that endAccess leaves held.
	defer db.CloseSession(conn)
	accessEnded, err := endAccess(ctx, conn, id)
	if err == nil {
		err = pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
			if err := limitLeaveWaitTx(ctx, tx); err != nil {
				return err
			}
			return fn(tx)
		})
	}
	if db.IsLockTimeout(err) || db.IsDeadlock(err) {
		if accessEnded {
			return errUserBusyAccessEnded
		}
		return errUserBusy
	}
	return err
}

// endAccess ends the sessions and tokens of a user about to be deactivated or
// deleted, in a transaction of its own that waits for no user lock. Requests that
// keep the user's row locked then stop, so the change that follows gets its turn. It
// leaves administrators alone: which of them may go is decided under the lock of
// keepAnAdministrator, and their access ends in the transaction that holds it.
// conn keeps the lock of promotionLockKey after endAccess returns. Its result
// is true only when ending a non-administrator's access committed.
func endAccess(ctx context.Context, conn *pgxpool.Conn, id uuid.UUID) (bool, error) {
	accessEnded := false
	err := pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		if err := limitLeaveWaitTx(ctx, tx); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_lock(`+promotionLockKey+`)`, id); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE id = $1 AND role <> 'administrator')`, id).Scan(&accessEnded); err != nil {
			return err
		}
		if !accessEnded {
			return nil
		}
		// One statement each, sessions first: the order of the deletes in one
		// statement is not set, and another order than everyone else's can deadlock.
		if _, err := tx.Exec(ctx, `DELETE FROM admin_sessions WHERE user_id = $1`, id); err != nil {
			return err
		}
		if err := endAppGrantsTx(ctx, tx, []uuid.UUID{id}); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM api_tokens WHERE user_id = $1`, id)
		return err
	})
	return err == nil && accessEnded, err
}

// ReactivateUser lets a deactivated user sign in again. Their old sessions
// and tokens stay revoked.
func (s *Store) ReactivateUser(ctx context.Context, id uuid.UUID) (DirectoryUser, error) {
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) (DirectoryUser, error) {
		if _, err := tx.Exec(ctx, `UPDATE users SET deactivated_at = NULL, updated_at = now()
			WHERE id = $1 AND deactivated_at IS NOT NULL`, id); err != nil {
			return DirectoryUser{}, err
		}
		return s.directoryUser(ctx, tx, id)
	})
}

// SendPasswordReset queues an email with a password reset link to an active
// user. It returns ErrEmailDeliveryUnavailable when no mailer is configured.
func (s *Store) SendPasswordReset(ctx context.Context, id uuid.UUID) error {
	if s.emailJobs == nil {
		return ErrEmailDeliveryUnavailable
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var active bool
		err := tx.QueryRow(ctx, `SELECT deactivated_at IS NULL FROM users WHERE id = $1`, id).Scan(&active)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if !active {
			return ValidationError{Msg: "reactivate the user before sending a password reset"}
		}
		_, err = s.emailJobs.InsertTx(ctx, tx, PasswordResetMailArgs{UserID: id}, nil)
		return err
	})
}

// PasswordResetMailArgs is a password reset link for one user: one an
// administrator sent by UserID, or one the user asked for by Email.
type PasswordResetMailArgs struct {
	UserID uuid.UUID `json:"user_id"`
	Email  string    `json:"email,omitempty"`
}

func (PasswordResetMailArgs) Kind() string { return "password_reset_mail" }

func (PasswordResetMailArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{MaxAttempts: 10}
}

type PasswordResetWorker struct {
	river.WorkerDefaults[PasswordResetMailArgs]
	pool     *pgxpool.Pool
	mailer   Mailer
	adminURL string
}

// NewPasswordResetWorker sends password reset links through mailer. Links
// point at adminURL's reset-password page.
func NewPasswordResetWorker(pool *pgxpool.Pool, mailer Mailer, adminURL string) *PasswordResetWorker {
	return &PasswordResetWorker{pool: pool, mailer: mailer, adminURL: strings.TrimRight(adminURL, "/")}
}

func (w *PasswordResetWorker) Work(ctx context.Context, job *river.Job[PasswordResetMailArgs]) error {
	userID, email := job.Args.UserID, job.Args.Email
	requested := email != ""
	var err error
	if requested {
		// A request names an address that may have no account; then nothing is sent.
		err = w.pool.QueryRow(ctx, `SELECT id FROM users WHERE email = $1 AND deactivated_at IS NULL`, email).Scan(&userID)
	} else {
		err = w.pool.QueryRow(ctx, `SELECT email FROM users WHERE id = $1 AND deactivated_at IS NULL`, userID).Scan(&email)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	// The token is issued here rather than when the job is queued so its
	// plaintext is never stored; a retry replaces the link an earlier attempt sent
	// and reads the address again if it changed in between.
	token, err := issueResetToken(ctx, w.pool, userID, email)
	if err != nil {
		return err
	}
	return w.mailer.Send(ctx, passwordResetMail(w.adminURL, email, token, requested))
}
