package auth

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/mail"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"gocms/api/internal/db"
)

const (
	defaultInviteDays = 7
	maxInviteDays     = 30
	maxInviteNote     = 1000
)

// InvitePending is the state of an invite that can still be accepted.
const InvitePending = "pending"

var (
	// ErrInviteExists means the email already has a pending invite or an account.
	ErrInviteExists = db.Conflict("this email already has an account or a pending invite")
	// ErrInviteClosed means the invite was used or revoked, so it cannot be sent again.
	ErrInviteClosed = db.Conflict("this invite was used or revoked")
	// ErrInviteNotExpired means a new invite was asked for while the link still works.
	ErrInviteNotExpired = db.Conflict("this invite has not expired")
	// ErrInviteNoInviter means a new invite was asked for but the person who
	// sent the invite no longer exists, so nobody can be told.
	ErrInviteNoInviter = db.Conflict("the person who invited you is no longer here; ask another administrator for a new invite")
)

// InviteGoneError is returned for a known invite token that can no longer be
// accepted. State is expired, used or revoked.
type InviteGoneError struct{ State string }

func (e InviteGoneError) Error() string { return "this invite is " + e.State }

// Invite is an invitation as administrators see it. It never carries a token.
type Invite struct {
	ID    uuid.UUID `json:"id"`
	Email string    `json:"email"`
	// Role is empty for a used or revoked invite whose role was deleted.
	Role          Role       `json:"role"`
	CanPublish    bool       `json:"can_publish"`
	Note          string     `json:"note"`
	InvitedBy     *uuid.UUID `json:"invited_by"`
	InvitedByName string     `json:"invited_by_name"`
	Status        string     `json:"status"`
	EmailStatus   string     `json:"email_status"`
	SentAt        *time.Time `json:"sent_at"`
	ExpiresAt     time.Time  `json:"expires_at"`
	UsedAt        *time.Time `json:"used_at"`
	RevokedAt     *time.Time `json:"revoked_at"`
	CreatedAt     time.Time  `json:"created_at"`
}

// InviteDetails is what the holder of an invite link may see before accepting.
type InviteDetails struct {
	Email         string    `json:"email"`
	Role          Role      `json:"role"`
	RoleName      string    `json:"role_name"`
	CanPublish    bool      `json:"can_publish"`
	InvitedByName string    `json:"invited_by_name"`
	ExpiresAt     time.Time `json:"expires_at"`
	State         string    `json:"state"`
	// SSO says the invite can be accepted with single sign-on.
	SSO bool `json:"sso"`
}

// InviteInput is a new invite. Nil fields take their defaults: Can publish
// on, 7 days and an emailed link.
type InviteInput struct {
	Email         string
	Role          string
	CanPublish    *bool
	Note          string
	ExpiresInDays *int
	SendEmail     *bool
}

// InviteCounts are the numbers on the People and Invites tabs.
type InviteCounts struct {
	People  int64 `json:"people"`
	Invites int64 `json:"invites"`
}

// AcceptInput is what an invitee fills in to create their account.
type AcceptInput struct {
	Token    string
	Name     string
	Password string
	Language string
}

const inviteStatusSQL = `CASE WHEN i.used_at IS NOT NULL THEN 'used' WHEN i.revoked_at IS NOT NULL THEN 'revoked'
	WHEN i.expires_at <= now() THEN 'expired' ELSE 'pending' END`

var inviteCols = `i.id, i.email, ` + RoleColumn("i.role") + `, i.can_publish, i.note, i.invited_by, COALESCE(u.name, ''), ` + inviteStatusSQL + `,
	i.email_status, i.last_sent_at, i.expires_at, i.used_at, i.revoked_at, i.created_at`

const inviteFrom = ` FROM user_invites i LEFT JOIN users u ON u.id = i.invited_by`

func scanInvite(row pgx.Row) (Invite, error) {
	var inv Invite
	var invited User
	err := row.Scan(&inv.ID, &inv.Email, invited.ScanRole(), &inv.CanPublish, &inv.Note, &inv.InvitedBy, &inv.InvitedByName,
		&inv.Status, &inv.EmailStatus, &inv.SentAt, &inv.ExpiresAt, &inv.UsedAt, &inv.RevokedAt, &inv.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Invite{}, ErrNotFound
	}
	inv.Role = invited.Role
	inv.CanPublish = inv.CanPublish && invited.grant().canPublish()
	return inv, err
}

// InviteLink is the accept page URL for token. The token sits in the fragment
// so it never reaches a server log.
func InviteLink(adminURL, token string) string {
	return strings.TrimRight(adminURL, "/") + "/accept-invite#token=" + token
}

func inviteDays(days *int) (int, error) {
	if days == nil {
		return defaultInviteDays, nil
	}
	if *days < 1 || *days > maxInviteDays {
		return 0, ValidationError{Msg: fmt.Sprintf("expires_in_days must be between 1 and %d", maxInviteDays), Field: "expires_in_days"}
	}
	return *days, nil
}

// validatePublishing checks a choice of Can publish against what role allows.
func validatePublishing(role roleGrant, canPublish *bool) error {
	switch {
	case canPublish == nil:
		return nil
	case *canPublish && role.role == RoleContributor:
		return ValidationError{Msg: "contributors cannot publish; make them an author to let them publish", Field: "can_publish"}
	case *canPublish && !role.canPublish():
		return ValidationError{Msg: "this role cannot publish; choose one that can to let them publish", Field: "can_publish"}
	case !*canPublish && role.role == RoleAdministrator:
		return ValidationError{Msg: "administrators can always publish", Field: "can_publish"}
	}
	return nil
}

// CreateInvite records an invite from inviter. With SendEmail (the default) a
// mail job issues and emails the link, and the returned link is empty;
// without it the link is issued here and returned once. It returns
// ErrInviteExists when the email has a pending invite or an account, and
// ErrEmailDeliveryUnavailable when the email cannot be sent.
func (s *Store) CreateInvite(ctx context.Context, inviter uuid.UUID, in InviteInput) (Invite, string, error) {
	email := normalizeEmail(in.Email)
	if addr, err := mail.ParseAddress(email); err != nil || addr.Address != email || len(email) > 320 {
		return Invite{}, "", ValidationError{Msg: "email must be a valid email address", Field: "email"}
	}
	role, err := ParseRole(in.Role)
	if err != nil {
		return Invite{}, "", err
	}
	canPublish := in.CanPublish == nil || *in.CanPublish
	note := strings.TrimSpace(in.Note)
	if utf8.RuneCountInString(note) > maxInviteNote {
		return Invite{}, "", ValidationError{Msg: fmt.Sprintf("note must be at most %d characters", maxInviteNote), Field: "note"}
	}
	days, err := inviteDays(in.ExpiresInDays)
	if err != nil {
		return Invite{}, "", err
	}
	send := in.SendEmail == nil || *in.SendEmail
	if send && s.emailJobs == nil {
		return Invite{}, "", ErrEmailDeliveryUnavailable
	}
	id, err := db.NewID()
	if err != nil {
		return Invite{}, "", err
	}
	var token string
	var tokenHash []byte
	status := "queued"
	if !send {
		status = "not_sent"
		if token, err = randomHex(); err != nil {
			return Invite{}, "", err
		}
		h := HashToken(token)
		tokenHash = h[:]
	}
	inv, err := db.InTx(ctx, s.pool, func(tx pgx.Tx) (Invite, error) {
		if err := holdInviter(ctx, tx, inviter); err != nil {
			return Invite{}, err
		}
		held, err := holdRole(ctx, tx, role, "role")
		if err != nil {
			return Invite{}, err
		}
		if err := validatePublishing(held, in.CanPublish); err != nil {
			return Invite{}, err
		}
		var taken bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE email = $1)`, email).Scan(&taken); err != nil {
			return Invite{}, err
		}
		if taken {
			return Invite{}, ErrInviteExists
		}
		// An expired invite still holds the open-email index; a new invite replaces it.
		if _, err := tx.Exec(ctx, `DELETE FROM user_invites
			WHERE email = $1 AND used_at IS NULL AND revoked_at IS NULL AND expires_at <= now()`, email); err != nil {
			return Invite{}, err
		}
		_, err = tx.Exec(ctx, `INSERT INTO user_invites
			(id, email, role, can_publish, note, invited_by, token_hash, expires_at, email_status)
			VALUES ($1, $2, $3, $4, $5, $6, $7, now() + make_interval(days => $8), $9)`,
			id, email, string(role), canPublish, note, inviter, tokenHash, days, status)
		if db.IsUniqueViolation(err) {
			return Invite{}, ErrInviteExists
		}
		if err != nil {
			return Invite{}, err
		}
		if send {
			if _, err := s.emailJobs.InsertTx(ctx, tx, InviteMailArgs{InviteID: id, Generation: 1}, nil); err != nil {
				return Invite{}, err
			}
		}
		return scanInvite(tx.QueryRow(ctx, `SELECT `+inviteCols+inviteFrom+` WHERE i.id = $1`, id))
	})
	if err != nil {
		return Invite{}, "", err
	}
	if token == "" {
		return inv, "", nil
	}
	return inv, InviteLink(s.AdminURL, token), nil
}

// holdInviter locks inviter's row until tx ends, or returns ErrInvalidToken
// when they are no longer an active administrator. The share lock waits out a
// deactivation, demotion or delete in flight, so a link cannot be issued after
// that revoked the inviter's invites or took away their role.
func holdInviter(ctx context.Context, tx pgx.Tx, inviter uuid.UUID) error {
	var active bool
	err := tx.QueryRow(ctx, `SELECT true FROM users WHERE id = $1 AND deactivated_at IS NULL AND role = 'administrator' FOR SHARE`, inviter).Scan(&active)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrInvalidToken
	}
	return err
}

// ListInvites returns invites of status newest first (every invite when status
// is empty), how many match in all, and the tab counts: active users and
// pending invites. Any other non-empty status is a ValidationError.
func (s *Store) ListInvites(ctx context.Context, limit, offset int, status string) ([]Invite, int64, InviteCounts, error) {
	switch status {
	case "", InvitePending, "expired", "used", "revoked":
	default:
		return nil, 0, InviteCounts{}, ValidationError{Msg: "status must be pending, expired, used or revoked", Field: "status"}
	}
	const statusFilter = `($1 = '' OR ` + inviteStatusSQL + ` = $1)`
	var total int64
	var counts InviteCounts
	if err := s.pool.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM user_invites i WHERE `+statusFilter+`),
		(SELECT count(*) FROM users WHERE deactivated_at IS NULL),
		(SELECT count(*) FROM user_invites WHERE used_at IS NULL AND revoked_at IS NULL AND expires_at > now())`, status).
		Scan(&total, &counts.People, &counts.Invites); err != nil {
		return nil, 0, InviteCounts{}, err
	}
	rows, err := s.pool.Query(ctx, `SELECT `+inviteCols+inviteFrom+`
		WHERE `+statusFilter+`
		ORDER BY i.created_at DESC, i.id LIMIT $2 OFFSET $3`, status, limit, offset)
	if err != nil {
		return nil, 0, InviteCounts{}, err
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Invite, error) { return scanInvite(row) })
	if err != nil {
		return nil, 0, InviteCounts{}, err
	}
	return list, total, counts, nil
}

// ResendInvite replaces the invite's link with one the mail job emails, and
// gives it a new expiry of days (7 when nil). The previous link stops working
// at once, and renewer becomes the inviter. It returns ErrInviteClosed for a
// used or revoked invite.
func (s *Store) ResendInvite(ctx context.Context, renewer, id uuid.UUID, days *int) (Invite, error) {
	n, err := inviteDays(days)
	if err != nil {
		return Invite{}, err
	}
	if s.emailJobs == nil {
		return Invite{}, ErrEmailDeliveryUnavailable
	}
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) (Invite, error) {
		gen, err := reopenInvite(ctx, tx, renewer, id, nil, n, "queued")
		if err != nil {
			return Invite{}, err
		}
		if _, err := s.emailJobs.InsertTx(ctx, tx, InviteMailArgs{InviteID: id, Generation: gen}, nil); err != nil {
			return Invite{}, err
		}
		return scanInvite(tx.QueryRow(ctx, `SELECT `+inviteCols+inviteFrom+` WHERE i.id = $1`, id))
	})
}

// NewInviteLink replaces the invite's link with a new one that is returned
// instead of emailed, with a new expiry of days (7 when nil). The previous
// link stops working, a resend still waiting in the queue sends nothing, and
// renewer becomes the inviter.
func (s *Store) NewInviteLink(ctx context.Context, renewer, id uuid.UUID, days *int) (Invite, string, error) {
	n, err := inviteDays(days)
	if err != nil {
		return Invite{}, "", err
	}
	token, err := randomHex()
	if err != nil {
		return Invite{}, "", err
	}
	hash := HashToken(token)
	inv, err := db.InTx(ctx, s.pool, func(tx pgx.Tx) (Invite, error) {
		if _, err := reopenInvite(ctx, tx, renewer, id, hash[:], n, "not_sent"); err != nil {
			return Invite{}, err
		}
		return scanInvite(tx.QueryRow(ctx, `SELECT `+inviteCols+inviteFrom+` WHERE i.id = $1`, id))
	})
	if err != nil {
		return Invite{}, "", err
	}
	return inv, InviteLink(s.AdminURL, token), nil
}

// reopenInvite replaces the token hash, expiry and email status of an invite
// that is neither used nor revoked, makes renewer its inviter so the link ends
// with the person who holds it, and returns its new email generation. A
// nil hash leaves the invite without a live link until the mail job issues
// one. The new generation retires every mail job queued before it, so a slow
// old job can neither send nor mark the invite failed.
func reopenInvite(ctx context.Context, tx pgx.Tx, renewer, id uuid.UUID, hash []byte, days int, emailStatus string) (int64, error) {
	if err := holdInviter(ctx, tx, renewer); err != nil {
		return 0, err
	}
	var gen int64
	err := tx.QueryRow(ctx, `UPDATE user_invites SET token_hash = $2, expires_at = now() + make_interval(days => $3),
		email_status = $4, invited_by = $5, email_generation = email_generation + 1, renewal_requested_at = NULL
		WHERE id = $1 AND used_at IS NULL AND revoked_at IS NULL RETURNING email_generation`, id, hash, days, emailStatus, renewer).Scan(&gen)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, closedOrMissing(ctx, tx, id)
	}
	return gen, err
}

func closedOrMissing(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	var exists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM user_invites WHERE id = $1)`, id).Scan(&exists); err != nil {
		return err
	}
	if exists {
		return ErrInviteClosed
	}
	return ErrNotFound
}

// RevokeInvite stops the invite's link from working. It returns
// ErrInviteClosed when the invite was already used or revoked.
func (s *Store) RevokeInvite(ctx context.Context, id uuid.UUID) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE user_invites SET revoked_at = now()
			WHERE id = $1 AND used_at IS NULL AND revoked_at IS NULL`, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 1 {
			return nil
		}
		return closedOrMissing(ctx, tx, id)
	})
}

// LookupInvite returns the invite a link's token belongs to. It returns
// ErrNotFound for an unknown or replaced token and InviteGoneError for an
// invite that is expired, used or revoked.
func (s *Store) LookupInvite(ctx context.Context, token string) (InviteDetails, error) {
	_, d, err := s.lookupInvite(ctx, token)
	if err != nil {
		return InviteDetails{}, err
	}
	if d.State != InvitePending {
		return InviteDetails{}, InviteGoneError{State: d.State}
	}
	d.SSO = s.oidc != nil
	return d, nil
}

// lookupInvite returns the id and details of the invite a link's token
// belongs to, in any state. It returns ErrNotFound for an unknown or replaced
// token.
func (s *Store) lookupInvite(ctx context.Context, token string) (uuid.UUID, InviteDetails, error) {
	if !validHex64(token) {
		return uuid.Nil, InviteDetails{}, ErrNotFound
	}
	hash := HashToken(token)
	var id uuid.UUID
	var d InviteDetails
	var stored []byte
	var invited User
	err := s.pool.QueryRow(ctx, `SELECT i.token_hash, i.id, i.email, `+RoleColumn("i.role")+`,
			COALESCE((SELECT label FROM roles WHERE key = i.role), ''), i.can_publish, COALESCE(u.name, ''), i.expires_at, `+inviteStatusSQL+
		inviteFrom+` WHERE i.token_hash = $1`, hash[:]).
		Scan(&stored, &id, &d.Email, invited.ScanRole(), &d.RoleName, &d.CanPublish, &d.InvitedByName, &d.ExpiresAt, &d.State)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, InviteDetails{}, ErrNotFound
	}
	if err != nil {
		return uuid.Nil, InviteDetails{}, err
	}
	// The index finds the row; the token is accepted only by a constant-time
	// comparison, as in ResolveToken.
	if constantTimeCompare(stored, hash[:]) != 1 {
		return uuid.Nil, InviteDetails{}, ErrNotFound
	}
	d.Role = invited.Role
	d.CanPublish = d.CanPublish && invited.grant().canPublish()
	return id, d, nil
}

// InviteRenewalNotifier tells inviter, inside tx, that the invitee at email
// asked for a new invite.
type InviteRenewalNotifier func(ctx context.Context, tx pgx.Tx, inviter uuid.UUID, email string) error

// RequestNewInvite lets the holder of an expired invite link ask the inviter
// for a new invite. notify runs once per expiry, in the transaction that
// records the request; asking again does nothing more. It returns
// ErrNotFound for an unknown token, ErrInviteNotExpired for a link that still
// works, ErrInviteNoInviter when the inviter was deleted and
// InviteGoneError for a used or revoked invite.
func (s *Store) RequestNewInvite(ctx context.Context, token string, notify InviteRenewalNotifier) error {
	id, d, err := s.lookupInvite(ctx, token)
	if err != nil {
		return err
	}
	switch d.State {
	case "expired":
	case InvitePending:
		return ErrInviteNotExpired
	default:
		return InviteGoneError{State: d.State}
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var inviter *uuid.UUID
		var email string
		// Without an inviter nobody would be told, so the request is not
		// recorded and the holder is told to ask someone else.
		err := tx.QueryRow(ctx, `UPDATE user_invites SET renewal_requested_at = now()
			WHERE id = $1 AND renewal_requested_at IS NULL AND invited_by IS NOT NULL
				AND used_at IS NULL AND revoked_at IS NULL AND expires_at <= now()
			RETURNING invited_by, email`, id).Scan(&inviter, &email)
		if errors.Is(err, pgx.ErrNoRows) {
			var noInviter bool
			if err := tx.QueryRow(ctx, `SELECT invited_by IS NULL FROM user_invites WHERE id = $1 AND renewal_requested_at IS NULL
				AND used_at IS NULL AND revoked_at IS NULL`, id).Scan(&noInviter); err == nil && noInviter {
				return ErrInviteNoInviter
			}
			// Asked before, or the invite changed since the lookup.
			return nil
		}
		if err != nil {
			return err
		}
		return notify(ctx, tx, *inviter, email)
	})
}

// AcceptInvite creates the invitee's account with the invite's email, role
// and Can publish, and marks the invite used, in one transaction. The
// password must meet the password policy, breach check included. Errors are
// those of LookupInvite, a ValidationError, or ErrConflict when an account
// with the email appeared since the invite was sent.
func (s *Store) AcceptInvite(ctx context.Context, in AcceptInput) (User, error) {
	inv, err := s.LookupInvite(ctx, in.Token)
	if err != nil {
		return User{}, err
	}
	name := strings.TrimSpace(in.Name)
	if name == "" || len(name) > maxNameBytes {
		return User{}, ValidationError{Msg: "name is required (at most 200 characters)", Field: "name"}
	}
	lang := strings.TrimSpace(in.Language)
	if lang != "" && (len(lang) > 35 || !adminLocaleRe.MatchString(lang)) {
		return User{}, ValidationError{Msg: "language must be a language tag such as en or he", Field: "language"}
	}
	if err := s.validateNewPassword(ctx, in.Password, PasswordOwner{Name: name, Email: inv.Email}); err != nil {
		return User{}, err
	}
	hashed, err := hashPassword(in.Password)
	if err != nil {
		return User{}, err
	}
	hash := HashToken(in.Token)
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) (User, error) {
		var inviteID uuid.UUID
		var email, role, state string
		var canPublish bool
		var stored []byte
		err := tx.QueryRow(ctx, `SELECT i.token_hash, i.id, i.email, COALESCE(i.role, ''), i.can_publish, `+inviteStatusSQL+`
			FROM user_invites i WHERE i.token_hash = $1 FOR UPDATE`, hash[:]).Scan(&stored, &inviteID, &email, &role, &canPublish, &state)
		if errors.Is(err, pgx.ErrNoRows) {
			return User{}, ErrNotFound
		}
		if err != nil {
			return User{}, err
		}
		if constantTimeCompare(stored, hash[:]) != 1 {
			return User{}, ErrNotFound
		}
		if state != InvitePending {
			return User{}, InviteGoneError{State: state}
		}
		id, err := db.NewID()
		if err != nil {
			return User{}, err
		}
		u, err := scanUser(tx.QueryRow(ctx, `INSERT INTO users (id, email, name, role, can_publish, password_hash, password_changed_at)
			VALUES ($1, $2, $3, $4, $5, $6, now()) RETURNING `+userCols, id, email, name, role, canPublish, hashed))
		if err != nil {
			return User{}, mapErr(err)
		}
		if lang != "" {
			if _, err := tx.Exec(ctx, `INSERT INTO user_preferences (user_id, admin_locale) VALUES ($1, $2)`, id, lang); err != nil {
				return User{}, err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE user_invites SET used_at = now(), used_by = $2 WHERE id = $1`, inviteID, id); err != nil {
			return User{}, err
		}
		return u, nil
	})
}

// InviteMailArgs emails a new link for one invite. It holds no token: the
// worker issues one when it sends. Generation is the invite's
// email_generation when the job was queued; once a resend or a copied link
// moves the invite on, the job does nothing.
type InviteMailArgs struct {
	InviteID   uuid.UUID `json:"invite_id"`
	Generation int64     `json:"generation"`
}

func (InviteMailArgs) Kind() string { return "invite_mail" }

// Five attempts span about six minutes of River's backoff, so a failed
// invitation shows as failed while the administrator is still on the page.
func (InviteMailArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{MaxAttempts: 5}
}

type InviteWorker struct {
	river.WorkerDefaults[InviteMailArgs]
	pool     *pgxpool.Pool
	mailer   Mailer
	adminURL string
}

// NewInviteWorker sends invitations through mailer, with links to adminURL's
// accept-invite page.
func NewInviteWorker(pool *pgxpool.Pool, mailer Mailer, adminURL string) *InviteWorker {
	return &InviteWorker{pool: pool, mailer: mailer, adminURL: adminURL}
}

func (w *InviteWorker) Work(ctx context.Context, job *river.Job[InviteMailArgs]) error {
	err := w.send(ctx, job.Args)
	if err == nil || job.Attempt < job.MaxAttempts {
		return err
	}
	if _, uerr := w.pool.Exec(ctx, `UPDATE user_invites SET email_status = 'failed'
		WHERE id = $1 AND email_generation = $2 AND email_status = 'queued'`, job.Args.InviteID, job.Args.Generation); uerr != nil {
		slog.ErrorContext(ctx, "record invite email failure", "event", "auth.invite_mail_status_failed",
			"invite_id", job.Args.InviteID, "err", uerr)
	}
	return err
}

func (w *InviteWorker) send(ctx context.Context, args InviteMailArgs) error {
	id := args.InviteID
	token, err := randomHex()
	if err != nil {
		return err
	}
	hash := HashToken(token)
	var email, role, roleName, note, inviter string
	var expiresAt time.Time
	// Each attempt issues a fresh token, so the plaintext is never stored and
	// a retry replaces the link an earlier attempt may have sent. Only a
	// queued invite of this job's generation is sent: a resend or a link
	// issued by hand since then, a revoke or a use leaves nothing to send.
	err = w.pool.QueryRow(ctx, `UPDATE user_invites i SET token_hash = $2
		WHERE i.id = $1 AND i.email_generation = $3 AND i.email_status = 'queued'
			AND i.used_at IS NULL AND i.revoked_at IS NULL AND i.expires_at > now()
		RETURNING i.email, i.role, (SELECT label FROM roles WHERE key = i.role), i.note,
			COALESCE((SELECT u.name FROM users u WHERE u.id = i.invited_by), ''), i.expires_at`, id, hash[:], args.Generation).
		Scan(&email, &role, &roleName, &note, &inviter, &expiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	m := inviteMail(w.adminURL, email, token, inviter, Role(role), roleName, note, expiresAt)
	if err := w.mailer.Send(ctx, m); err != nil {
		return err
	}
	_, err = w.pool.Exec(ctx, `UPDATE user_invites SET email_status = 'sent', last_sent_at = now()
		WHERE id = $1 AND token_hash = $2`, id, hash[:])
	return err
}
