package auth

import (
	"context"
	"crypto/subtle"
	"errors"
	"net/mail"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/db"
)

type User struct {
	ID        uuid.UUID           `json:"id"`
	Email     string              `json:"email"`
	Name      string              `json:"name"`
	Role      Role                `json:"role"`
	CreatedAt time.Time           `json:"created_at"`
	UpdatedAt time.Time           `json:"updated_at"`
	Scopes    map[Capability]bool `json:"-"`
	// custom holds the capabilities of a role that is not built in. ScanRole
	// fills it from a RoleColumn; without them the user holds nothing.
	custom map[Capability]bool
	// ReadOnly is set for a token whose access is read: it may only make
	// requests that change nothing.
	ReadOnly bool `json:"-"`
	// PublishingWithdrawn takes both publish capabilities from someone whose role
	// would otherwise grant them. An administrator always has them.
	PublishingWithdrawn bool `json:"-"`
	// Agent names the API token or OAuth app a request authenticated with; it
	// is empty for a person signed in to the admin.
	Agent string `json:"-"`
	// APITokenID is the personal API token the request authenticated with, and
	// OAuthFamilyID the OAuth grant's token family. Both are nil in a browser
	// session.
	APITokenID    *uuid.UUID `json:"-"`
	OAuthFamilyID *uuid.UUID `json:"-"`
}

type Token struct {
	ID     uuid.UUID `json:"id"`
	UserID uuid.UUID `json:"user_id"`
	Name   string    `json:"name"`
	// Prefix and Last4 let people recognise a token without its secret.
	// Last4 is empty for tokens created before it was recorded.
	Prefix     string      `json:"token_prefix"`
	Last4      string      `json:"token_last4"`
	Access     TokenAccess `json:"access"`
	Scopes     []string    `json:"scopes"`
	LastUsedAt *time.Time  `json:"last_used_at"`
	ExpiresAt  *time.Time  `json:"expires_at,omitempty"`
	CreatedAt  time.Time   `json:"created_at"`
	// ExpiresSoon is true while the token expires within TokenExpiryReminder.
	ExpiresSoon bool `json:"expires_soon"`
}

type Store struct {
	pool       *pgxpool.Pool
	totpCipher *totpCipher
	totpIssuer string
	passkeys   *passkeyCeremonies
	// oidc is nil while single sign-on is off.
	oidc *oidcSignIn
	// oidcFurther holds the further providers by key, in the configured order.
	oidcFurther map[string]*oidcSignIn
	oidcOrder   []string
	// sessionSealer encrypts rotated successor tokens in grace rows. Nil keeps rotation off.
	sessionSealer         *Sealer
	passwordBreachChecker BreachChecker
	// MaxTokenLifetime, when positive, caps the expiry of new tokens and
	// stops any token older than it from authenticating.
	MaxTokenLifetime time.Duration
	// AdminURL is the admin's address, where invite links point.
	AdminURL   string
	emailJobs  JobInserter
	signInJobs JobInserter
}

func NewStore(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool, passwordBreachChecker: NewPwnedPasswordsChecker()}
}

// SetPasswordBreachChecker replaces the breach corpus checker. Nil restores
// the Pwned Passwords checker.
func (s *Store) SetPasswordBreachChecker(checker BreachChecker) {
	if checker == nil {
		checker = NewPwnedPasswordsChecker()
	}
	s.passwordBreachChecker = checker
}

// EnableSessionRotation turns on token rotation with a key derived from secret.
// An empty secret leaves rotation off.
func (s *Store) EnableSessionRotation(secret string) error {
	if secret == "" {
		return nil
	}
	sealer, err := NewSealer(RotationKey(secret))
	if err != nil {
		return err
	}
	s.sessionSealer = sealer
	return nil
}

// maxNameBytes is the longest user name, in bytes.
const maxNameBytes = 200

var userCols = `id, email, name, ` + RoleColumn("users.role") + `, created_at, updated_at, NOT can_publish`

const tokenCols = `id, user_id, name, token_prefix, token_last4, access, scopes, last_used_at, expires_at, created_at`

func scanUser(row pgx.Row) (User, error) {
	var u User
	err := row.Scan(&u.ID, &u.Email, &u.Name, u.ScanRole(), &u.CreatedAt, &u.UpdatedAt, &u.PublishingWithdrawn)
	if errors.Is(err, pgx.ErrNoRows) {
		return u, ErrNotFound
	}
	return u, err
}

func collectUsers(rows pgx.Rows, err error) ([]User, error) {
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (User, error) { return scanUser(row) })
}

func scanToken(row pgx.Row) (Token, error) {
	var t Token
	var access string
	err := row.Scan(&t.ID, &t.UserID, &t.Name, &t.Prefix, &t.Last4, &access, &t.Scopes, &t.LastUsedAt, &t.ExpiresAt, &t.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return t, ErrNotFound
	}
	t.Access = TokenAccess(access)
	t.ExpiresSoon = expiresSoon(t.ExpiresAt, time.Now())
	return t, err
}

func collectTokens(rows pgx.Rows, err error) ([]Token, error) {
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Token, error) { return scanToken(row) })
}

func (s *Store) CreateUser(ctx context.Context, email, name string, role Role) (User, error) {
	email = normalizeEmail(email)
	name = strings.TrimSpace(name)
	if err := validateUserInput(email, name); err != nil {
		return User{}, err
	}
	id, err := db.NewID()
	if err != nil {
		return User{}, err
	}
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) (User, error) {
		if _, err := holdRole(ctx, tx, role, "role"); err != nil {
			return User{}, err
		}
		u, err := scanUser(tx.QueryRow(ctx, `INSERT INTO users (id, email, name, role)
			VALUES ($1, $2, $3, $4) RETURNING `+userCols, id, email, name, string(role)))
		return u, mapErr(err)
	})
}

func (s *Store) ListUsers(ctx context.Context, limit, offset int) ([]User, error) {
	return collectUsers(s.pool.Query(ctx, `SELECT `+userCols+` FROM users ORDER BY email
		LIMIT $1 OFFSET $2`, limit, offset))
}

// UserByEmail returns the user with email, or ErrNotFound when none exists.
func (s *Store) UserByEmail(ctx context.Context, email string) (User, error) {
	return scanUser(s.pool.QueryRow(ctx, `SELECT `+userCols+` FROM users WHERE email = $1`, normalizeEmail(email)))
}

// UpdateUserRole changes a user's role and signs out their browser sessions.
func (s *Store) UpdateUserRole(ctx context.Context, id uuid.UUID, role Role) (User, error) {
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) (User, error) {
		return updateUserTx(ctx, tx, id, UserChange{Role: &role})
	})
}

// DeleteUser removes a user and what is theirs alone, and returns their name. Like DeactivateUser it
// ends their access first and is a conflict when another write keeps them or an
// entry that names them locked. The last active administrator cannot be deleted.
func (s *Store) DeleteUser(ctx context.Context, id uuid.UUID) (name string, err error) {
	err = s.afterEndingAccess(ctx, id, func(tx pgx.Tx) error {
		work, err := lockScheduledWorkTx(ctx, tx, []uuid.UUID{id}, true)
		if err != nil {
			return err
		}
		if err := keepAnAdministrator(ctx, tx, id); err != nil {
			return err
		}
		was, err := lockUserTx(ctx, tx, id)
		if err != nil {
			return err
		}
		// Before the delete, which clears the author and who scheduled what.
		if err := work.stopTx(ctx, tx, was, nil); err != nil {
			return err
		}
		// Before the delete, which sets invited_by to NULL: a link must not
		// outlive the user who sent it.
		if _, err := tx.Exec(ctx, `UPDATE user_invites SET revoked_at = now()
			WHERE invited_by = $1 AND used_at IS NULL AND revoked_at IS NULL`, id); err != nil {
			return err
		}
		var theirs []string
		if err := tx.QueryRow(ctx, `SELECT ARRAY(SELECT email FROM users WHERE id = $1 UNION SELECT new_email FROM email_changes WHERE user_id = $1)`, id).Scan(&theirs); err != nil {
			return err
		}
		if err := dropMarksTx(ctx, tx, id, theirs...); err != nil {
			return err
		}
		err = tx.QueryRow(ctx, `DELETE FROM users WHERE id = $1 RETURNING name`, id).Scan(&name)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	})
	return name, err
}

// keepAnAdministrator refuses a change that would take away the last active
// administrator. Locking every administrator row makes concurrent demotions
// wait for each other, so two of them cannot both see a second admin. It locks
// the leaving user in the same statement, so that every change takes the rows in
// id order whether or not that user is an administrator.
func keepAnAdministrator(ctx context.Context, tx pgx.Tx, leaving uuid.UUID) error {
	rows, err := tx.Query(ctx, `SELECT id, role = 'administrator' AND deactivated_at IS NULL FROM users
		WHERE role = 'administrator' OR id = $1 ORDER BY id FOR NO KEY UPDATE`, leaving)
	if err != nil {
		return err
	}
	defer rows.Close()
	others, isAdmin := 0, false
	for rows.Next() {
		var id uuid.UUID
		var activeAdmin bool
		if err := rows.Scan(&id, &activeAdmin); err != nil {
			return err
		}
		switch {
		case !activeAdmin:
		case id == leaving:
			isAdmin = true
		default:
			others++
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if isAdmin && others == 0 {
		return ValidationError{Msg: "at least one active administrator must remain"}
	}
	return nil
}

// CreateToken returns the plaintext token once plus its stored metadata. The
// token can read and write with the owner's full role.
func (s *Store) CreateToken(ctx context.Context, userID uuid.UUID, name string, expiresAt *time.Time) (string, Token, error) {
	return s.IssueToken(ctx, userID, Credential{}, NewToken{Name: name, ExpiresAt: expiresAt})
}

func (s *Store) ListTokens(ctx context.Context, userID uuid.UUID) ([]Token, error) {
	return collectTokens(s.pool.Query(ctx, `SELECT `+tokenCols+` FROM api_tokens
		WHERE user_id = $1 ORDER BY created_at DESC`, userID))
}

func (s *Store) RevokeToken(ctx context.Context, userID, tokenID uuid.UUID) (Token, error) {
	return scanToken(s.pool.QueryRow(ctx, `DELETE FROM api_tokens WHERE id = $1 AND user_id = $2
		RETURNING `+tokenCols, tokenID, userID))
}

// RevokeAllTokens deletes every token the user holds and every unused app
// sign-in code. It locks the user's row first, as revokeSignIns does and for the
// same reason.
func (s *Store) RevokeAllTokens(ctx context.Context, userID uuid.UUID) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `SELECT 1 FROM users WHERE id = $1 FOR NO KEY UPDATE`, userID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		// In the order of CleanupWorker, which takes no lock on the user.
		for _, table := range []string{"oauth_authorization_codes", "oauth_access_tokens", "oauth_refresh_tokens", "api_tokens"} {
			if _, err := tx.Exec(ctx, `DELETE FROM `+table+` WHERE user_id = $1`, userID); err != nil {
				return err
			}
		}
		return nil
	})
}

// TokenNamePassive reads a valid cms_ token's name without advancing
// last_used_at, for a security log on a request the token itself may not use.
func (s *Store) TokenNamePassive(ctx context.Context, plaintext string) (string, error) {
	if !validTokenFormat(plaintext) {
		return "", ErrInvalidToken
	}
	hash := HashToken(plaintext)
	var name string
	err := s.pool.QueryRow(ctx, `SELECT t.name
		FROM api_tokens t JOIN users u ON u.id = t.user_id
		WHERE t.token_hash = $1 AND u.deactivated_at IS NULL
			AND (t.expires_at IS NULL OR t.expires_at > now())
			AND ($2::bigint = 0 OR t.created_at > now() - $2::bigint * interval '1 microsecond')`,
		hash[:], s.MaxTokenLifetime.Microseconds()).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrInvalidToken
	}
	return name, err
}

// ResolveToken authenticates a plaintext cms_ token. The stored and computed
// hashes are compared in constant time. The lookup and the last_used_at touch
// share one statement; the touch writes at most once per minute per token.
func (s *Store) ResolveToken(ctx context.Context, plaintext string) (*User, *Token, error) {
	if !validTokenFormat(plaintext) {
		return nil, nil, ErrInvalidToken
	}
	hash := HashToken(plaintext)
	row := s.pool.QueryRow(ctx, `WITH t AS (
		SELECT t.token_hash,
			t.id, t.user_id, t.name, t.token_prefix, t.token_last4, t.access, t.scopes, t.last_used_at, t.expires_at, t.created_at,
			u.id AS uid, u.email, u.name AS uname, `+RoleColumn("u.role")+` AS role, u.created_at AS ucreated, u.updated_at AS uupdated,
			NOT u.can_publish AS withdrawn
		FROM api_tokens t JOIN users u ON u.id = t.user_id
		WHERE t.token_hash = $1 AND u.deactivated_at IS NULL
			AND (t.expires_at IS NULL OR t.expires_at > now())
			AND ($2::bigint = 0 OR t.created_at > now() - $2::bigint * interval '1 microsecond')
	), touched AS (
		UPDATE api_tokens SET last_used_at = now()
		WHERE id = (SELECT id FROM t)
			AND (last_used_at IS NULL OR last_used_at < now() - interval '1 minute')
	)
	SELECT token_hash, id, user_id, name, token_prefix, token_last4, access, scopes, last_used_at, expires_at, created_at,
		uid, email, uname, role, ucreated, uupdated, withdrawn FROM t`, hash[:], s.MaxTokenLifetime.Microseconds())

	var storedHash []byte
	var tok Token
	var u User
	var access string
	err := row.Scan(&storedHash,
		&tok.ID, &tok.UserID, &tok.Name, &tok.Prefix, &tok.Last4, &access, &tok.Scopes, &tok.LastUsedAt, &tok.ExpiresAt, &tok.CreatedAt,
		&u.ID, &u.Email, &u.Name, u.ScanRole(), &u.CreatedAt, &u.UpdatedAt, &u.PublishingWithdrawn)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, ErrInvalidToken
	}
	if err != nil {
		return nil, nil, err
	}
	if subtle.ConstantTimeCompare(storedHash, hash[:]) != 1 {
		return nil, nil, ErrInvalidToken
	}
	tok.Access = TokenAccess(access)
	tok.ExpiresSoon = expiresSoon(tok.ExpiresAt, time.Now())
	u.ReadOnly = tok.Access != AccessReadWrite
	u.Agent = tokenAgent(tok)
	u.Scopes = StoredScopes(tok.Scopes)
	tokenID := tok.ID
	u.APITokenID = &tokenID
	return &u, &tok, nil
}

// StoredScopes is the User.Scopes for scope names read from the database: nil,
// which narrows nothing, for nil names. A name no role has grants nothing in
// User.Has, so names are not checked.
func StoredScopes(names []string) map[Capability]bool {
	if names == nil {
		return nil
	}
	scopes := make(map[Capability]bool, len(names))
	for _, name := range names {
		scopes[Capability(name)] = true
	}
	return scopes
}

func tokenAgent(tok Token) string {
	if name := strings.TrimSpace(tok.Name); name != "" {
		return name
	}
	if tok.Last4 != "" {
		return "API token ending " + tok.Last4
	}
	return "API token " + tok.ID.String()
}

func normalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

func validateUserInput(email, name string) error {
	addr, err := mail.ParseAddress(email)
	switch {
	case err != nil || addr.Address != email || len(email) > 320:
		return ValidationError{Msg: "email must be a valid email address", Field: "email"}
	case name == "" || len(name) > maxNameBytes:
		return ValidationError{Msg: "name is required (at most 200 characters)", Field: "name"}
	}
	return nil
}

func mapErr(err error) error {
	if db.IsUniqueViolation(err) {
		return ErrConflict
	}
	return err
}

// dropMarksTx removes the marks on addresses that the user gives up. A mark belongs
// to an address, so it stays while somebody else has the address or an open request
// to move to it.
func dropMarksTx(ctx context.Context, tx pgx.Tx, userID uuid.UUID, addresses ...string) error {
	_, err := tx.Exec(ctx, `DELETE FROM marked_addresses m
		WHERE m.address IN (SELECT lower(a) FROM unnest($2::text[]) a)
			AND NOT EXISTS (SELECT 1 FROM users u WHERE u.id <> $1 AND lower(u.email) = m.address)
			AND NOT EXISTS (SELECT 1 FROM email_changes c WHERE c.user_id <> $1 AND c.expires_at > now() AND lower(c.new_email) = m.address)`, userID, addresses)
	return err
}
