package auth

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"gocms/api/internal/db"
)

const (
	SessionCookieName  = "cms_session"
	ResetTokenLifetime = time.Hour

	// SessionRotationInterval is the maximum age of one session token.
	SessionRotationInterval = 15 * time.Minute
	// SessionRotationGrace lets requests already in flight finish after a rotation.
	SessionRotationGrace = 2 * time.Minute

	// KeepSignedInIdle and KeepSignedInLifetime are the idle limit and the
	// absolute end of a session whose sign-in asked to be kept. A site policy
	// that allows more wins, so asking never shortens a session.
	KeepSignedInIdle     = 30 * 24 * time.Hour
	KeepSignedInLifetime = 90 * 24 * time.Hour
)

var (
	ErrInvalidCredentials = errors.New("invalid email or password")
	// ErrAccountLocked means the password policy's lockout is holding back
	// sign-ins for the email. Unknown emails lock the same way, so it does
	// not reveal whether an account exists.
	ErrAccountLocked     = errors.New("too many failed sign-ins")
	ErrInvalidResetToken = errors.New("invalid or expired reset token")
)

// Session is the database state of one signed-in browser session. RefreshedToken
// is set when ResolveSession rotated the token or recovered its successor and
// the caller must send it back in the session cookie.
type Session struct {
	ID             uuid.UUID
	UserID         uuid.UUID
	CreatedAt      time.Time
	LastSeenAt     time.Time
	ExpiresAt      time.Time
	IPAddress      string
	UserAgent      string
	RefreshedToken string

	SecondFactorState string
	// Method is how the session was signed in, with the login history's names,
	// or empty for a session older than the record.
	Method string
	// Impersonation is set while an administrator views the admin as another
	// user through this session; the resolved user is then that user.
	Impersonation   *Impersonation
	impersonationID *uuid.UUID
	// idlePastPolicy is true when the session had been idle for longer than the
	// site policy allows and only keep_signed_in still holds it open.
	idlePastPolicy bool
	tokenHash      [32]byte
	grace          bool
}

// LoginMetadata is request metadata recorded on a session or login attempt.
type LoginMetadata struct {
	IPAddress string
	// ClientKey groups addresses one client controls (sitecache.ClientKey: the
	// IPv6 /64). The password lockout counts failures per email and ClientKey.
	// Empty means IPAddress.
	ClientKey string
	UserAgent string
	// KeepSignedIn asks for the KeepSignedIn limits, and is ignored while the
	// session policy does not allow them. Starting a session reads it; a two-step
	// sign-in keeps what its first step asked for unless KeepSignedInChoice is set.
	KeepSignedIn bool
	// KeepSignedInChoice, when set, replaces the first step's choice when the
	// second step completes the sign-in.
	KeepSignedInChoice *bool
	// TrustedBrowser is the token of TrustedBrowserCookieName. Only a password
	// sign-in reads it, once the password was right.
	TrustedBrowser string
	// TrustBrowser asks to skip the second step on this browser from now on. Only
	// the step that gives a second one reads it, and it is ignored while the site
	// does not allow it.
	TrustBrowser bool
	// WaitingSession is the sign-in that a passkey finishes as the second step.
	// Only CompletePasskeyLogin reads it.
	WaitingSession uuid.UUID
	// oidcProviderKey and oidcProviderName identify the provider an OpenID
	// Connect sign-in used. The name is copied because the configured provider
	// behind a key can change.
	oidcProviderKey  string
	oidcProviderName string
	// keepOffs is the policy's switch-off count when a single sign-on stored
	// the choice. A later switch-off cancels it.
	keepOffs *int64
	// secondStepBy, when set, ends the session at that time whatever its limits
	// (see secondFactorState).
	secondStepBy *time.Time
}

// LoginResult is the outcome of a correct email/password sign-in. A pending
// two-factor result carries a session token that cannot authenticate API
// requests until CompleteTwoFactorLogin verifies it.
type LoginResult struct {
	SessionToken string
	User         User
	ExpiresAt    time.Time
	SecondFactor string
	// SecondFactorMethod is the method to verify or to set up, SecondStepApp or
	// SecondStepPasskey, and empty when SecondFactor is.
	SecondFactorMethod string
	// CanTrustBrowser is true when a verification may ask for TrustBrowser.
	CanTrustBrowser bool
	// CanUseRecoveryCode is true when a verification may use a recovery code. An
	// app that no longer counts still takes its own code, but not one of these.
	CanUseRecoveryCode bool
	// TrustedBrowserToken is set when the sign-in made this browser a trusted one,
	// until TrustedBrowserExpires. Only the cookie holds it.
	TrustedBrowserToken   string
	TrustedBrowserExpires time.Time
}

// SessionInfo is the safe API view of a session.
type SessionInfo struct {
	ID         uuid.UUID `json:"id"`
	Current    bool      `json:"current"`
	Device     string    `json:"device"`
	IPAddress  string    `json:"ip_address,omitempty"`
	UserAgent  string    `json:"user_agent,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
	LastSeenAt time.Time `json:"last_seen_at"`
	ExpiresAt  time.Time `json:"expires_at"`
	// Method is how the session was signed in, with the login history's names,
	// or empty for a session older than the record.
	Method       string `json:"method,omitempty"`
	KeepSignedIn bool   `json:"keep_signed_in"`
}

// SessionPolicy holds the administrator-configured session lifetimes in seconds
// and whether a sign-in may ask for the longer KeepSignedIn limits.
type SessionPolicy struct {
	IdleTimeoutSeconds      int       `json:"idle_timeout_seconds"`
	AbsoluteLifetimeSeconds int       `json:"absolute_lifetime_seconds"`
	AllowKeepSignedIn       bool      `json:"allow_keep_signed_in"`
	UpdatedAt               time.Time `json:"updated_at"`
}

// SecondStepProofLifetime is how long one proof on a trusted-browser session
// covers a lasting-access change.
const SecondStepProofLifetime = 10 * time.Minute

const (
	DefaultSessionIdleSeconds     = 7200
	DefaultSessionAbsoluteSeconds = 86400
	minSessionIdleSeconds         = 60
	minSessionAbsoluteSeconds     = 300
	maxSessionLifetimeSeconds     = 31536000
)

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

func cleanLoginMetadata(in LoginMetadata) LoginMetadata {
	// The database refuses invalid UTF-8 and NUL, and an attempt it cannot
	// store is neither counted nor shown.
	clean := func(s string) string {
		return strings.TrimSpace(strings.ReplaceAll(strings.ToValidUTF8(s, "\uFFFD"), "\x00", "\uFFFD"))
	}
	in.IPAddress = clean(in.IPAddress)
	in.ClientKey = clean(in.ClientKey)
	in.UserAgent = clean(in.UserAgent)
	if utf8.RuneCountInString(in.IPAddress) > 100 {
		in.IPAddress = string([]rune(in.IPAddress)[:100])
	}
	if in.ClientKey == "" {
		in.ClientKey = in.IPAddress
	}
	if utf8.RuneCountInString(in.ClientKey) > 100 {
		in.ClientKey = string([]rune(in.ClientKey)[:100])
	}
	if utf8.RuneCountInString(in.UserAgent) > 512 {
		in.UserAgent = string([]rune(in.UserAgent)[:512])
	}
	return in
}

// Login checks the email and password and either starts a verified session
// or, when the user needs two-step verification, a pending session in the same
// session store. It returns the session's plaintext token, which only the
// cookie holds; the table stores its hash.
func (s *Store) Login(ctx context.Context, email, password string, meta LoginMetadata) (LoginResult, error) {
	res, err := s.login(ctx, email, password, meta)
	if errors.Is(err, errPasswordHashChanged) {
		// Another login with the same password may have upgraded the legacy hash
		// first, so the password is checked again against the stored hash.
		res, err = s.login(ctx, email, password, meta)
	}
	if errors.Is(err, errPasswordHashChanged) {
		return LoginResult{}, ErrInvalidCredentials
	}
	return res, err
}

var errPasswordHashChanged = errors.New("password hash changed during login")

func (s *Store) login(ctx context.Context, email, password string, meta LoginMetadata) (LoginResult, error) {
	email = normalizeEmail(email)
	meta = cleanLoginMetadata(meta)
	var hash *string
	var u User
	err := s.pool.QueryRow(ctx, `SELECT `+userCols+`, password_hash FROM users WHERE email = $1`,
		email).Scan(&u.ID, &u.Email, &u.Name, u.ScanRole(), &u.CreatedAt, &u.UpdatedAt, &u.PublishingWithdrawn, &hash)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return LoginResult{}, err
	}
	locked, err := lockedOut(ctx, s.pool, email, meta.ClientKey)
	if err != nil {
		return LoginResult{}, err
	}
	if locked {
		return LoginResult{}, ErrAccountLocked
	}
	if !verifyLoginPassword(password, hash) {
		var userID *uuid.UUID
		if hash != nil {
			userID = &u.ID
		}
		if err := s.recordLogin(ctx, userID, email, false, "password", meta); err != nil {
			return LoginResult{}, err
		}
		return LoginResult{}, ErrInvalidCredentials
	}

	var upgradedHash string
	if passwordNeedsRehash(*hash) {
		upgradedHash, err = hashPassword(password)
		if err != nil {
			return LoginResult{}, err
		}
	}
	plaintext, err := randomHex()
	if err != nil {
		return LoginResult{}, err
	}
	tokenHash := HashToken(plaintext)
	res, err := db.InTx(ctx, s.pool, func(tx pgx.Tx) (LoginResult, error) {
		if upgradedHash != "" {
			// A concurrent reset may already have replaced the legacy hash; the
			// predicate keeps this login from overwriting the newer one.
			tag, err := tx.Exec(ctx, `UPDATE users SET password_hash = $2, updated_at = now()
				WHERE id = $1 AND password_hash = $3`, u.ID, upgradedHash, *hash)
			if err != nil {
				return LoginResult{}, err
			}
			if tag.RowsAffected() == 0 {
				return LoginResult{}, errPasswordHashChanged
			}
		}
		step, err := s.secondFactorState(ctx, tx, u.ID, "password")
		if err != nil {
			return LoginResult{}, err
		}
		method := "password"
		if step.canTrust {
			trusted, err := s.useTrustedBrowser(ctx, tx, u.ID, meta.TrustedBrowser)
			if err != nil {
				return LoginResult{}, err
			}
			if trusted {
				method, step = "trusted_browser", secondStep{state: "verified"}
			}
		}
		meta.secondStepBy = step.by
		proof := signInProof{passwordHash: *hash}
		if upgradedHash != "" {
			proof.passwordHash = upgradedHash
		}
		expiresAt, err := s.insertLoginSession(ctx, tx, u.ID, proof, tokenHash, method, meta, step.state)
		if err != nil {
			return LoginResult{}, err
		}
		if step.state == "verified" {
			if err := s.recordLoginTx(ctx, tx, &u.ID, email, true, method, meta); err != nil {
				return LoginResult{}, err
			}
		}
		return step.result(plaintext, u, expiresAt), nil
	})
	if err != nil {
		return LoginResult{}, err
	}
	return res, nil
}

// secondStep is what a sign-in still needs after its first step.
type secondStep struct {
	// state is the session's second_factor_state.
	state string
	// needs is SecondFactorVerification, SecondFactorEnrollment or empty, and
	// method is what to verify or set up, SecondStepApp or SecondStepPasskey.
	needs, method string
	canTrust      bool
	canRecover    bool
	// by, when set, is the end of the time to set up a second step. The session
	// must not outlive it: the site's own limits can be longer.
	by *time.Time
}

func (step secondStep) result(token string, u User, expiresAt time.Time) LoginResult {
	return LoginResult{SessionToken: token, User: u, ExpiresAt: expiresAt,
		SecondFactor: step.needs, SecondFactorMethod: step.method, CanTrustBrowser: step.canTrust, CanUseRecoveryCode: step.canRecover}
}

// secondFactorState returns what a sign-in for the user whose first step was
// first, a session method, still needs. A passkey is both steps while passkeys
// count and otherwise as good as a password. Someone with a second step that
// counts verifies it when they turned two-step verification on with an
// authenticator app, which also gave them recovery codes, or once their role
// requires it. A passkey alone is no wish to be asked after a password. Someone
// without one sets it up when their role requires it and their time to do so is
// over.
func (s *Store) secondFactorState(ctx context.Context, tx pgx.Tx, userID uuid.UUID, first string) (secondStep, error) {
	if s.totpCipher == nil {
		return secondStep{state: "verified"}, nil
	}
	// The share lock waits for a role change in flight, whose role and time the
	// next statement then reads. It is the first lock insertLoginSession takes.
	if _, err := tx.Exec(ctx, `SELECT 1 FROM users WHERE id = $1 FOR SHARE`, userID); err != nil {
		return secondStep{}, err
	}
	// The role may have changed after this transaction, and so now(), began.
	var appOn, has, app, passkey, due, canTrust bool
	var by *time.Time
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM user_totp t WHERE t.user_id = u.id AND t.enabled), `+hasSecondStep("$2")+`,
			`+appCounts("$2")+`, tp.passkey_off_since IS NULL, COALESCE(tp.allow_trusted_browsers, false),
			d.at, COALESCE(d.at <= clock_timestamp(), false)
		FROM users u LEFT JOIN two_factor_policy tp ON tp.id
		CROSS JOIN LATERAL (SELECT `+twoFactorDeadline("$2")+` AS at) d
		WHERE u.id = $1`, userID, s.passkeyRP()).Scan(&appOn, &has, &app, &passkey, &canTrust, &by, &due)
	verify, setUp := SecondStepPasskey, SecondStepPasskey
	if app && appOn {
		verify = SecondStepApp
	}
	if app {
		setUp = SecondStepApp
	}
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return secondStep{}, ErrInvalidCredentials
	case err != nil:
		return secondStep{}, err
	case first == "passkey" && passkey:
		return secondStep{state: "verified"}, nil
	case has && (appOn || due):
		return secondStep{state: "pending_verification", needs: SecondFactorVerification, method: verify, canTrust: canTrust, canRecover: true}, nil
	case appOn && !app && !has && by != nil:
		return secondStep{state: "pending_verification", needs: SecondFactorVerification, method: SecondStepApp}, nil
	case due:
		return secondStep{state: "pending_enrollment", needs: SecondFactorEnrollment, method: setUp}, nil
	}
	return secondStep{state: "verified", by: by}, nil
}

// passkeyIsAskedFor reports whether a password sign-in of the user would wait for
// a passkey that they have.
func (s *Store) passkeyIsAskedFor(ctx context.Context, tx pgx.Tx, userID uuid.UUID) (bool, error) {
	step, err := s.secondFactorState(ctx, tx, userID, "password")
	return step.needs == SecondFactorVerification && step.method == SecondStepPasskey, err
}

// oneSessionPolicy and oneTwoFactorPolicy are session_policy p and
// two_factor_policy tp for a query that reads them for each session or user.
// Autovacuum never analyzes a table of one row, so PostgreSQL plans for hundreds,
// each with the subqueries below, and compiles for longer than the query runs.
// LIMIT tells it that there is one.
const (
	oneSessionPolicy   = `(SELECT * FROM session_policy LIMIT 1) p`
	oneTwoFactorPolicy = `(SELECT * FROM two_factor_policy LIMIT 1) tp`
)

// usedSecondStep matches a session s whose sign-in used a second step that counts
// under two_factor_policy tp. A recovery code used after the authenticator app
// stopped counting went with a passkey; a transitional app code is the only totp
// one while the app does not count, so it counts again when the app does. Nothing
// records which method a browser was trusted with, so a method that stops counting
// takes every earlier session of one. rp is as in hasSecondStep.
func usedSecondStep(rp string) string {
	return `(CASE WHEN s.method = 'passkey' THEN tp.passkey_off_since IS NULL
		WHEN s.method = 'totp' THEN ` + appCounts(rp) + `
		WHEN s.method = 'recovery_code' THEN COALESCE(s.created_at >= ` + appOffSince(rp) + `, true)
		WHEN s.method = 'trusted_browser' THEN COALESCE(s.created_at >= GREATEST(` + appOffSince(rp) + `, tp.passkey_off_since), true)
		ELSE false END)`
}

// keptSession matches a session s that gets the KeepSignedIn limits under
// session_policy p. It falls back to the site policy as soon as p stops allowing
// them. So does one that used no second step that counts, once the user's role
// requires two-step verification and their time to set it up is over: a session
// kept from before does not put it off for months. rp is as in hasSecondStep.
func keptSession(rp string) string {
	return `(s.keep_signed_in AND p.allow_keep_signed_in AND NOT EXISTS (
		SELECT 1 FROM ` + oneTwoFactorPolicy + ` CROSS JOIN users u
		WHERE tp.id AND u.id = s.user_id AND NOT ` + usedSecondStep(rp) + ` AND ` + twoFactorDeadline(rp) + ` <= now()))`
}

// sessionIdle and sessionAbsolute are the limits of session s under
// session_policy p, as SQL intervals. rp is as in hasSecondStep.
func sessionIdle(rp string) string { return sessionLimit(rp, "p.idle_seconds", KeepSignedInIdle) }

func sessionAbsolute(rp string) string {
	return sessionLimit(rp, "p.absolute_seconds", KeepSignedInLifetime)
}

func sessionLimit(rp, policySeconds string, kept time.Duration) string {
	return fmt.Sprintf(`make_interval(secs => CASE WHEN %s THEN GREATEST(%s, %d) ELSE %s END)`,
		keptSession(rp), policySeconds, int(kept.Seconds()), policySeconds)
}

// expiredSessionWhere matches a session s whose own times are up. To decide
// whether a session is open, use expiredSession. rp is as in hasSecondStep.
func expiredSessionWhere(rp string) string {
	return `(s.expires_at <= now()
			OR s.last_seen_at <= now() - ` + sessionIdle(rp) + `
			OR s.created_at + ` + sessionAbsolute(rp) + ` <= now())`
}

// secondStepEnd is when a session s that used no second step ends under the rule
// in force: expires_at holds the deadline of its sign-in, and fewer days bring it
// forward. It is null for a session from before the role was required, and for
// one that a passkey or an app signed in while it counted. rp is as in hasSecondStep.
func secondStepEnd(rp string) string {
	return `(SELECT ` + twoFactorDeadline(rp) + ` FROM ` + oneTwoFactorPolicy + ` CROSS JOIN users u
			WHERE tp.id AND u.id = s.user_id AND s.second_factor_state = 'verified'
				AND (s.method IN ('password', 'oidc') OR s.method = 'passkey' AND s.created_at >= tp.passkey_off_since
					OR s.method = 'totp' AND s.created_at >= ` + appOffSince(rp) + `)
				AND s.created_at >= (tp.required_since ->> u.role)::timestamptz)`
}

// expiredSession matches a session s that has ended. While two-step sign-in is
// off, sign-ins need no second step, so no deadline ends their sessions. rp is as
// in hasSecondStep.
func (s *Store) expiredSession(rp string) string {
	if s.totpCipher == nil {
		return expiredSessionWhere(rp)
	}
	return `(` + expiredSessionWhere(rp) + ` OR COALESCE(` + secondStepEnd(rp) + ` <= now(), false))`
}

func (s *Store) deleteExpiredSessions(ctx context.Context, tx pgx.Tx, userID uuid.UUID) error {
	_, err := tx.Exec(ctx, `DELETE FROM admin_sessions s USING `+oneSessionPolicy+`
		WHERE s.user_id = $1 AND `+expiredSessionWhere("$2"), userID, s.passkeyRP())
	return err
}

// endExpiredSessions deletes every session that has ended. A change to a rule
// that expiredSession reads calls it before the new rule applies, or a looser one
// would open sessions that have ended. It locks the policy row first, so a save
// that waited for another one deletes under that one's rules.
func (s *Store) endExpiredSessions(ctx context.Context, tx pgx.Tx) error {
	if _, err := tx.Exec(ctx, `SELECT 1 FROM session_policy WHERE id FOR UPDATE`); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `DELETE FROM admin_sessions s USING `+oneSessionPolicy+` WHERE `+s.expiredSession("$1"), s.passkeyRP())
	return err
}

// signInProof is what a sign-in verified before its transaction began: the
// password hash the password matched, or the passkey that signed the assertion.
// At most one is set; neither is set for a single sign-on, which the identity
// provider vouched for.
type signInProof struct {
	passwordHash string
	passkeyID    uuid.UUID
}

// insertLoginSession must run before a sign-in's transaction takes any other
// lock, apart from one on the same user row (a password hash upgrade,
// secondFactorState, or single sign-on finding or linking the account) and those
// of Store.useTrustedBrowser. It takes a share lock on the user's row, which waits out
// a password change, reset or deactivation in flight (see revokeSignIns and
// DeactivateUser). A later statement then checks, against what that change
// committed, that the user is still active and that proof still holds, so a
// sign-in verified with the old password or a revoked passkey cannot leave a
// session behind the change's deletes.
func (s *Store) insertLoginSession(ctx context.Context, tx pgx.Tx, userID uuid.UUID, proof signInProof, tokenHash [32]byte, method string, meta LoginMetadata, state string) (time.Time, error) {
	if _, err := tx.Exec(ctx, `SELECT 1 FROM users WHERE id = $1 FOR SHARE`, userID); err != nil {
		return time.Time{}, err
	}
	var valid bool
	err := tx.QueryRow(ctx, `SELECT deactivated_at IS NULL
			AND ($2 = '' OR password_hash = $2)
			AND ($3 = '00000000-0000-0000-0000-000000000000'::uuid OR EXISTS (
				SELECT 1 FROM passkey_credentials WHERE id = $3 AND user_id = $1))
		FROM users WHERE id = $1`, userID, proof.passwordHash, proof.passkeyID).Scan(&valid)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && !valid {
		return time.Time{}, ErrInvalidCredentials
	}
	if err != nil {
		return time.Time{}, err
	}
	id, err := db.NewID()
	if err != nil {
		return time.Time{}, err
	}
	// The share lock on the policy, taken before any session row as in
	// PutSessionPolicy, makes a sign-in and the switch being turned off run one
	// after the other, so no kept session slips in behind the switch.
	// created_at is not now(), the start of the transaction: secondStepEnd would then
	// take the session for one from before a two-step rule saved while it waited.
	var expiresAt time.Time
	err = tx.QueryRow(ctx, `INSERT INTO admin_sessions (created_at, id, user_id, token_hash, expires_at, ip_address, user_agent, second_factor_state, method, keep_signed_in)
		SELECT clock_timestamp(), $1, $2, $3,
			CASE WHEN $6 = 'verified' THEN LEAST($12, now() + make_interval(secs => CASE WHEN k.keep THEN GREATEST(p.absolute_seconds, $10) ELSE p.absolute_seconds END))
				ELSE now() + make_interval(secs => $7) END,
			$4, $5, $6, $8, k.keep
		FROM session_policy p
		CROSS JOIN LATERAL (SELECT $9 AND p.allow_keep_signed_in
			AND p.keep_signed_in_offs = COALESCE($11, p.keep_signed_in_offs) AS keep) k
		FOR SHARE OF p
		RETURNING expires_at`, id, userID, tokenHash[:], meta.IPAddress, meta.UserAgent, state,
		secondFactorPendingLifetime.Seconds(), method, meta.KeepSignedIn, KeepSignedInLifetime.Seconds(), meta.keepOffs, meta.secondStepBy).Scan(&expiresAt)
	if err != nil {
		return time.Time{}, err
	}
	return expiresAt, s.deleteExpiredSessions(ctx, tx, userID)
}

func (s *Store) recordLogin(ctx context.Context, userID *uuid.UUID, email string, success bool, method string, meta LoginMetadata) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		return s.recordLoginTx(ctx, tx, userID, email, success, method, meta)
	})
}

// recordLoginTx adds a login history row and queues the check for a suspicious
// run of failures. The check is a job, queued for an email without an account
// too, so a sign-in does the same work and takes the same time whether or not
// the account exists.
func (s *Store) recordLoginTx(ctx context.Context, tx pgx.Tx, userID *uuid.UUID, email string, success bool, method string, meta LoginMetadata) error {
	id, err := db.NewID()
	if err != nil {
		return err
	}
	providerKey, providerName := "", ""
	if method == "oidc" {
		providerKey = meta.oidcProviderKey
		providerName = meta.oidcProviderName
	}
	if _, err := tx.Exec(ctx, `INSERT INTO login_history (id, user_id, email, success, ip_address, client_key, user_agent, method, provider_key, provider_name)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`, id, userID, email, success, meta.IPAddress, meta.ClientKey, meta.UserAgent, method, providerKey, providerName); err != nil {
		return err
	}
	if s.signInJobs == nil {
		return nil
	}
	_, err = s.signInJobs.InsertTx(ctx, tx, SignInAlertArgs{LoginID: id}, nil)
	return err
}

// activeSession matches an open session s. From the pre-restore backup until
// the restore's fence is lifted no session counts as open: everyone was signed
// out before it, and the rows a restore brings in belong to the backup. Those
// are older than the restore and never count, so a pg_restore that commits
// after its fence was lifted brings no session back. rp is as in hasSecondStep.
func (s *Store) activeSession(rp string) string {
	return `
		NOT ` + s.expiredSession(rp) + `
		AND ` + notRestored("s.created_at")
}

// notRestored matches a row created at createdAt that no restore from the admin
// can have brought in, as activeSession explains.
func notRestored(createdAt string) string {
	return `NOT EXISTS (SELECT 1 FROM restore_drills r
			WHERE r.pre_restore_backup IS NOT NULL AND (r.fenced OR r.started_at >= ` + createdAt + `))`
}

var sessionUserCols = `s.id, s.user_id, s.created_at, s.last_seen_at, s.expires_at,
		s.ip_address, s.user_agent, s.token_created_at, s.token_hash, COALESCE(s.method, ''),
		u.id, u.email, u.name, ` + RoleColumn("u.role") + `, u.created_at, u.updated_at, NOT u.can_publish,
		(SELECT i.id FROM impersonations i WHERE i.session_id = s.id AND i.ended_at IS NULL),
		s.last_seen_at <= now() - make_interval(secs => p.idle_seconds)`

func scanSessionUser(row pgx.Row) (Session, User, time.Time, error) {
	var sess Session
	var u User
	var tokenCreatedAt time.Time
	var tokenHash []byte
	err := row.Scan(&sess.ID, &sess.UserID, &sess.CreatedAt, &sess.LastSeenAt, &sess.ExpiresAt,
		&sess.IPAddress, &sess.UserAgent, &tokenCreatedAt, &tokenHash, &sess.Method,
		&u.ID, &u.Email, &u.Name, u.ScanRole(), &u.CreatedAt, &u.UpdatedAt, &u.PublishingWithdrawn, &sess.impersonationID, &sess.idlePastPolicy)
	copy(sess.tokenHash[:], tokenHash)
	return sess, u, tokenCreatedAt, err
}

// MarkSecondStepProof stamps the proof on the session it was made through.
func (s *Store) MarkSecondStepProof(ctx context.Context, sessionID, userID uuid.UUID) error {
	tag, err := s.pool.Exec(ctx, `UPDATE admin_sessions SET second_step_at = clock_timestamp()
		WHERE id = $1 AND user_id = $2 AND second_factor_state = 'verified'`, sessionID, userID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrInvalidToken
	}
	return nil
}

// HasSecondStepProof reports whether this session itself proved its second
// step within SecondStepProofLifetime. A trusted browser that expired after
// the proof ends it before the cleanup deletes the browser row; deleting the
// row itself clears the proof, so an expired one cannot make it valid again.
func (s *Store) HasSecondStepProof(ctx context.Context, sessionID, userID uuid.UUID) (bool, error) {
	var fresh bool
	err := s.pool.QueryRow(ctx, `SELECT COALESCE(second_step_at > now() - make_interval(secs => $3)
			AND NOT EXISTS (SELECT 1 FROM trusted_browsers b
				WHERE b.user_id = s.user_id AND b.expires_at <= now() AND s.second_step_at < b.expires_at), false)
		FROM admin_sessions s WHERE s.id = $1 AND s.user_id = $2 AND s.method = 'trusted_browser'`, sessionID, userID, SecondStepProofLifetime.Seconds()).Scan(&fresh)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return fresh, err
}

// SessionUserNamePassive reads the name behind a session cookie without
// advancing last_seen_at or rotating its token, for a security log on a
// request the session itself may not use.
func (s *Store) SessionUserNamePassive(ctx context.Context, plaintext string) (string, error) {
	if !validHex64(plaintext) {
		return "", ErrInvalidToken
	}
	hash := HashToken(plaintext)
	var name string
	err := s.pool.QueryRow(ctx, `SELECT u.name
		FROM admin_sessions s JOIN users u ON u.id = s.user_id CROSS JOIN `+oneSessionPolicy+`
		WHERE s.token_hash = $1 AND s.second_factor_state = 'verified' AND`+s.activeSession("$2"), hash[:], s.passkeyRP()).Scan(&name)
	if err == nil {
		return name, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}
	var sealed string
	var currentHash []byte
	err = s.pool.QueryRow(ctx, `SELECT u.name, g.successor, s.token_hash
		FROM session_token_grace g
		JOIN admin_sessions s ON s.id = g.session_id
		JOIN users u ON u.id = s.user_id
		CROSS JOIN `+oneSessionPolicy+`
		WHERE g.token_hash = $1 AND g.expires_at > now() AND s.second_factor_state = 'verified' AND`+s.activeSession("$2"), hash[:], s.passkeyRP()).Scan(&name, &sealed, &currentHash)
	if errors.Is(err, pgx.ErrNoRows) || s.sessionSealer == nil {
		return "", ErrInvalidToken
	}
	if err != nil {
		return "", err
	}
	next, err := s.sessionSealer.Open(sealed, hash)
	if err != nil || HashToken(next) != ([32]byte)(currentHash) {
		return "", ErrInvalidToken
	}
	return name, nil
}

// ResolveSession returns the user behind a session cookie. A session ends at
// its absolute expiry or after the configured idle timeout; last_seen_at moves
// forward at most once per minute. When the token is old enough and rotation is
// configured, ResolveSession rotates it and sets Session.RefreshedToken.
func (s *Store) ResolveSession(ctx context.Context, plaintext string) (*User, *Session, error) {
	return s.resolveSession(ctx, plaintext, true)
}

// ResolveSessionPassive validates a session cookie and rotates its token when
// due without advancing last_seen_at, so background streams do not keep an idle
// session alive past the idle timeout.
func (s *Store) ResolveSessionPassive(ctx context.Context, plaintext string) (*User, *Session, error) {
	return s.resolveSession(ctx, plaintext, false)
}

// ActiveSessionUser returns the current user for an open session without
// advancing last_seen_at or rotating tokens, or ErrInvalidToken once the
// session has expired, gone idle or been revoked.
func (s *Store) ActiveSessionUser(ctx context.Context, sessionID uuid.UUID) (*User, error) {
	sess, u, _, err := scanSessionUser(s.pool.QueryRow(ctx, `SELECT `+sessionUserCols+`
		FROM admin_sessions s JOIN users u ON u.id = s.user_id CROSS JOIN `+oneSessionPolicy+`
		WHERE s.id = $1 AND s.second_factor_state = 'verified' AND`+s.activeSession("$2"), sessionID, s.passkeyRP()))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrInvalidToken
	}
	if err != nil {
		return nil, err
	}
	return s.resolveImpersonation(ctx, &u, &sess)
}

func (s *Store) resolveSession(ctx context.Context, plaintext string, touch bool) (*User, *Session, error) {
	if !validHex64(plaintext) {
		return nil, nil, ErrInvalidToken
	}
	hash := HashToken(plaintext)
	sess, u, tokenCreatedAt, err := scanSessionUser(s.pool.QueryRow(ctx, `SELECT `+sessionUserCols+`
		FROM admin_sessions s JOIN users u ON u.id = s.user_id CROSS JOIN `+oneSessionPolicy+`
		WHERE s.token_hash = $1 AND s.second_factor_state = 'verified' AND`+s.activeSession("$2"), hash[:], s.passkeyRP()))
	if errors.Is(err, pgx.ErrNoRows) {
		return s.resolveGraceToken(ctx, plaintext, hash, touch)
	}
	if err != nil {
		return nil, nil, err
	}
	// Before last_seen_at moves, or a request in parallel would no longer see
	// that an impersonation had been idle for too long.
	acting, err := s.resolveImpersonation(ctx, &u, &sess)
	if err != nil {
		return nil, nil, err
	}
	if touch {
		if _, err := s.pool.Exec(ctx, `UPDATE admin_sessions SET last_seen_at = now()
			WHERE id = $1 AND last_seen_at < now() - interval '1 minute'`, sess.ID); err != nil {
			return nil, nil, err
		}
	}
	if s.sessionSealer != nil && time.Since(tokenCreatedAt) >= SessionRotationInterval {
		rotated, err := s.rotateSession(ctx, &sess, touch)
		if err != nil {
			return nil, nil, err
		}
		if rotated != "" {
			sess.RefreshedToken = rotated
		}
	}
	return acting, &sess, nil
}

func (s *Store) resolveGraceToken(ctx context.Context, plaintext string, oldHash [32]byte, touch bool) (*User, *Session, error) {
	var sealed string
	row := s.pool.QueryRow(ctx, `SELECT `+sessionUserCols+`, g.successor
		FROM session_token_grace g
		JOIN admin_sessions s ON s.id = g.session_id
		JOIN users u ON u.id = s.user_id
		CROSS JOIN `+oneSessionPolicy+`
		WHERE g.token_hash = $1 AND g.expires_at > now() AND s.second_factor_state = 'verified' AND`+s.activeSession("$2"), oldHash[:], s.passkeyRP())
	var sess Session
	var u User
	var tokenCreatedAt time.Time
	var tokenHash []byte
	err := row.Scan(&sess.ID, &sess.UserID, &sess.CreatedAt, &sess.LastSeenAt, &sess.ExpiresAt,
		&sess.IPAddress, &sess.UserAgent, &tokenCreatedAt, &tokenHash, &sess.Method,
		&u.ID, &u.Email, &u.Name, u.ScanRole(), &u.CreatedAt, &u.UpdatedAt, &u.PublishingWithdrawn, &sess.impersonationID, &sess.idlePastPolicy, &sealed)
	copy(sess.tokenHash[:], tokenHash)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, ErrInvalidToken
	}
	if err != nil {
		return nil, nil, err
	}
	sess.grace = true
	if s.sessionSealer == nil {
		return nil, nil, ErrInvalidToken
	}
	next, err := s.sessionSealer.Open(sealed, oldHash)
	if err != nil || HashToken(next) != sess.tokenHash {
		return nil, nil, ErrInvalidToken
	}
	sess.RefreshedToken = next
	acting, err := s.resolveImpersonation(ctx, &u, &sess)
	if err != nil {
		return nil, nil, err
	}
	if touch {
		if _, err := s.pool.Exec(ctx, `UPDATE admin_sessions SET last_seen_at = now()
			WHERE id = $1 AND last_seen_at < now() - interval '1 minute'`, sess.ID); err != nil {
			return nil, nil, err
		}
	}
	return acting, &sess, nil
}

// rotateSession replaces the token hash and stores the old hash's sealed
// successor for a short grace period. The one statement rechecks the session's
// idle and absolute lifetimes, so a concurrent revocation cannot be undone.
// last_seen_at moves only when touch is set, so a passive caller that rotates
// the token still lets the session reach its idle timeout.
func (s *Store) rotateSession(ctx context.Context, sess *Session, touch bool) (string, error) {
	if sess == nil || sess.grace || s.sessionSealer == nil {
		return "", nil
	}
	raw, err := randomHex()
	if err != nil {
		return "", fmt.Errorf("rotate session: generate token: %w", err)
	}
	sealed, err := s.sessionSealer.Seal(raw, sess.tokenHash)
	if err != nil {
		return "", fmt.Errorf("rotate session: seal: %w", err)
	}
	newHash := HashToken(raw)
	res, err := s.pool.Exec(ctx, `
		WITH rotated AS (
			UPDATE admin_sessions s SET token_hash = $3, token_created_at = now(),
				last_seen_at = CASE WHEN $7 THEN now() ELSE s.last_seen_at END
			FROM `+oneSessionPolicy+`
			WHERE s.id = $1 AND s.token_hash = $2
				AND NOT `+s.expiredSession("$8")+`
				AND s.token_created_at <= now() - make_interval(secs => $6)
			RETURNING s.id
		), pruned AS (
			DELETE FROM session_token_grace WHERE token_hash IN (
				SELECT token_hash FROM session_token_grace WHERE expires_at <= now()
				LIMIT 500 FOR UPDATE SKIP LOCKED)
		)
		INSERT INTO session_token_grace (token_hash, session_id, successor, expires_at)
		SELECT $2, id, $4, now() + make_interval(secs => $5) FROM rotated
		ON CONFLICT (token_hash) DO UPDATE
		SET session_id = EXCLUDED.session_id, successor = EXCLUDED.successor, expires_at = EXCLUDED.expires_at`,
		sess.ID, sess.tokenHash[:], newHash[:], sealed, SessionRotationGrace.Seconds(), SessionRotationInterval.Seconds(), touch, s.passkeyRP())
	if err != nil {
		return "", fmt.Errorf("rotate session: %w", err)
	}
	if res.RowsAffected() != 1 {
		return "", nil
	}
	sess.tokenHash = newHash
	return raw, nil
}

// sessionEnds is when a session s ends without further activity: the earliest
// of the times that expiredSession compares. LEAST skips a null secondStepEnd.
// rp is as in hasSecondStep.
func (s *Store) sessionEnds(rp string) string {
	ends := `s.expires_at, s.last_seen_at + ` + sessionIdle(rp) + `, s.created_at + ` + sessionAbsolute(rp)
	if s.totpCipher != nil {
		ends += `, ` + secondStepEnd(rp)
	}
	return `LEAST(` + ends + `)`
}

// ExtendSession counts now as activity on an open session and returns when it
// ends. Unlike ResolveSession it moves last_seen_at even within the minute, so
// "Stay signed in" always buys the full idle time.
func (s *Store) ExtendSession(ctx context.Context, id uuid.UUID) (time.Time, error) {
	return s.sessionEnd(ctx, `UPDATE admin_sessions s SET last_seen_at = now()
		FROM `+oneSessionPolicy+`
		WHERE s.id = $1 AND s.second_factor_state = 'verified' AND`+s.activeSession("$2")+`
		RETURNING `+s.sessionEnds("$2"), id)
}

// SessionEndsAt returns when an open session ends without counting the call
// as activity.
func (s *Store) SessionEndsAt(ctx context.Context, id uuid.UUID) (time.Time, error) {
	return s.sessionEnd(ctx, `SELECT `+s.sessionEnds("$2")+`
		FROM admin_sessions s CROSS JOIN `+oneSessionPolicy+`
		WHERE s.id = $1 AND s.second_factor_state = 'verified' AND`+s.activeSession("$2"), id)
}

// sessionEnd runs query with the session's id as $1 and passkeyRP as $2.
func (s *Store) sessionEnd(ctx context.Context, query string, id uuid.UUID) (time.Time, error) {
	var ends time.Time
	err := s.pool.QueryRow(ctx, query, id, s.passkeyRP()).Scan(&ends)
	if errors.Is(err, pgx.ErrNoRows) {
		return time.Time{}, ErrInvalidToken
	}
	return ends, err
}

// DeleteSession signs the session out, ending an impersonation it holds in
// the same transaction.
func (s *Store) DeleteSession(ctx context.Context, id uuid.UUID) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		_, err := endImpersonation(ctx, tx, `i.session_id = $1`, id, ImpersonationEndSignOut)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		_, err = tx.Exec(ctx, `DELETE FROM admin_sessions WHERE id = $1`, id)
		return err
	})
}

// ListSessions returns the user's live sessions, current first.
func (s *Store) ListSessions(ctx context.Context, userID, currentID uuid.UUID, limit, offset int) ([]SessionInfo, error) {
	rows, err := s.pool.Query(ctx, `SELECT s.id, s.created_at, s.last_seen_at, s.expires_at, s.ip_address, s.user_agent, s.method, `+keptSession("$5")+`
		FROM admin_sessions s CROSS JOIN `+oneSessionPolicy+`
		WHERE s.user_id = $1 AND s.second_factor_state = 'verified' AND`+s.activeSession("$5")+`
		ORDER BY (s.id = $2) DESC, s.last_seen_at DESC
		LIMIT $3 OFFSET $4`, userID, currentID, limit, offset, s.passkeyRP())
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (SessionInfo, error) {
		var out SessionInfo
		err := row.Scan(&out.ID, &out.CreatedAt, &out.LastSeenAt, &out.ExpiresAt, &out.IPAddress, &out.UserAgent, &out.Method, &out.KeepSignedIn)
		out.Current = out.ID == currentID
		out.Device = DeviceLabel(out.UserAgent)
		return out, err
	})
}

// RevokeSession deletes one of the user's sessions. Scoping the delete to the
// caller makes another user's id indistinguishable from one that does not exist.
func (s *Store) RevokeSession(ctx context.Context, userID, sessionID uuid.UUID) error {
	res, err := s.pool.Exec(ctx, `DELETE FROM admin_sessions WHERE id = $1 AND user_id = $2`, sessionID, userID)
	if err != nil {
		return err
	}
	if res.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// RevokeOtherSessions deletes every session of the user except currentID, and
// ends the trust of all their browsers, also of the one behind currentID.
func (s *Store) RevokeOtherSessions(ctx context.Context, userID, currentID uuid.UUID) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// The lock waits out a sign-in in flight (see insertLoginSession), so its
		// session is there to delete.
		if _, err := tx.Exec(ctx, `SELECT 1 FROM users WHERE id = $1 FOR NO KEY UPDATE`, userID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM admin_sessions WHERE user_id = $1 AND id <> $2`, userID, currentID); err != nil {
			return err
		}
		return endTrust(ctx, tx, userID)
	})
}

// DeviceLabel summarizes a user agent for a session list without storing a second parsed value.
func DeviceLabel(userAgent string) string {
	ua := strings.ToLower(userAgent)
	if ua == "" {
		return "Unknown device"
	}
	// Command-line and API clients are not browsers; name them directly so a
	// sessions list does not claim they are one.
	switch {
	case strings.Contains(ua, "curl/"):
		return "curl"
	case strings.Contains(ua, "wget/"):
		return "Wget"
	case strings.HasPrefix(ua, "bun/"):
		return "Bun"
	case strings.Contains(ua, "undici") || strings.HasPrefix(ua, "node"):
		return "Node.js"
	case strings.Contains(ua, "python-requests"):
		return "Python requests"
	case strings.Contains(ua, "go-http-client"):
		return "Go HTTP client"
	case strings.Contains(ua, "postmanruntime"):
		return "Postman"
	case strings.Contains(ua, "insomnia"):
		return "Insomnia"
	}
	browser := "Browser"
	switch {
	case strings.Contains(ua, "edg/"):
		browser = "Edge"
	case strings.Contains(ua, "firefox/"):
		browser = "Firefox"
	case strings.Contains(ua, "chrome/") || strings.Contains(ua, "chromium/"):
		browser = "Chrome"
	case strings.Contains(ua, "safari/"):
		browser = "Safari"
	}
	system := "unknown system"
	switch {
	case strings.Contains(ua, "iphone") || strings.Contains(ua, "ipad"):
		system = "iOS"
	case strings.Contains(ua, "windows"):
		system = "Windows"
	case strings.Contains(ua, "mac os x") || strings.Contains(ua, "macintosh"):
		system = "macOS"
	case strings.Contains(ua, "android"):
		system = "Android"
	case strings.Contains(ua, "linux"):
		system = "Linux"
	}
	return browser + " on " + system
}

// GetSessionPolicy reads the configured policy, or the defaults when the
// singleton row has not been inserted yet.
func (s *Store) GetSessionPolicy(ctx context.Context) (SessionPolicy, error) {
	var p SessionPolicy
	err := s.pool.QueryRow(ctx, `SELECT idle_seconds, absolute_seconds, allow_keep_signed_in, updated_at FROM session_policy WHERE id = true`).
		Scan(&p.IdleTimeoutSeconds, &p.AbsoluteLifetimeSeconds, &p.AllowKeepSignedIn, &p.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return SessionPolicy{IdleTimeoutSeconds: DefaultSessionIdleSeconds, AbsoluteLifetimeSeconds: DefaultSessionAbsoluteSeconds, AllowKeepSignedIn: true}, nil
	}
	return p, err
}

func validateSessionPolicy(idleSeconds, absoluteSeconds int) error {
	if idleSeconds < minSessionIdleSeconds || idleSeconds > maxSessionLifetimeSeconds {
		return ValidationError{Msg: "idle_timeout_seconds must be between 60 and 31536000", Field: "idle_timeout_seconds"}
	}
	if absoluteSeconds < minSessionAbsoluteSeconds || absoluteSeconds > maxSessionLifetimeSeconds {
		return ValidationError{Msg: "absolute_lifetime_seconds must be between 300 and 31536000", Field: "absolute_lifetime_seconds"}
	}
	if idleSeconds > absoluteSeconds {
		return ValidationError{Msg: "idle_timeout_seconds must not exceed absolute_lifetime_seconds", Field: "idle_timeout_seconds"}
	}
	return nil
}

// PutSessionPolicy replaces the idle and absolute lifetimes. A nil
// allowKeepSignedIn leaves that switch as it is. While the switch is off, every
// earlier choice to be kept is forgotten, so turning it on again reopens nothing.
// Neither do longer times: a session that has ended stays ended.
func (s *Store) PutSessionPolicy(ctx context.Context, idleSeconds, absoluteSeconds int, allowKeepSignedIn *bool) (SessionPolicy, error) {
	if err := validateSessionPolicy(idleSeconds, absoluteSeconds); err != nil {
		return SessionPolicy{}, err
	}
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) (SessionPolicy, error) {
		if err := s.endExpiredSessions(ctx, tx); err != nil {
			return SessionPolicy{}, err
		}
		var p SessionPolicy
		err := tx.QueryRow(ctx, `INSERT INTO session_policy AS p (id, idle_seconds, absolute_seconds, allow_keep_signed_in)
			VALUES (true, $1, $2, COALESCE($3, true))
			ON CONFLICT (id) DO UPDATE SET idle_seconds = EXCLUDED.idle_seconds,
				absolute_seconds = EXCLUDED.absolute_seconds,
				allow_keep_signed_in = COALESCE($3, p.allow_keep_signed_in), updated_at = now(),
				keep_signed_in_offs = p.keep_signed_in_offs + (NOT COALESCE($3, p.allow_keep_signed_in))::int
			RETURNING idle_seconds, absolute_seconds, allow_keep_signed_in, updated_at`, idleSeconds, absoluteSeconds, allowKeepSignedIn).
			Scan(&p.IdleTimeoutSeconds, &p.AbsoluteLifetimeSeconds, &p.AllowKeepSignedIn, &p.UpdatedAt)
		if err != nil || p.AllowKeepSignedIn {
			return p, err
		}
		// The stored end comes down too, so longer times set later do not
		// lengthen a session that is still open.
		_, err = tx.Exec(ctx, `UPDATE admin_sessions
			SET keep_signed_in = false, expires_at = LEAST(expires_at, created_at + make_interval(secs => $1))
			WHERE keep_signed_in`, p.AbsoluteLifetimeSeconds)
		return p, err
	})
}

// CreateResetToken issues a one-time password reset token for the user and
// replaces any earlier unused one. Only the token's hash is stored.
func (s *Store) CreateResetToken(ctx context.Context, email string) (string, User, error) {
	u, err := scanUser(s.pool.QueryRow(ctx, `SELECT `+userCols+` FROM users WHERE email = $1`, normalizeEmail(email)))
	if err != nil {
		return "", User{}, err
	}
	plaintext, err := issueResetToken(ctx, s.pool, u.ID, u.Email)
	if err != nil {
		return "", User{}, err
	}
	return plaintext, u, nil
}

// issueResetToken stores a new reset token for the user and returns it. The
// caller read email before the lock and will mail the link there, so it returns
// ErrNotFound when an email change has replaced that address since.
func issueResetToken(ctx context.Context, pool *pgxpool.Pool, userID uuid.UUID, email string) (string, error) {
	plaintext, err := randomHex()
	if err != nil {
		return "", err
	}
	hash := HashToken(plaintext)
	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		// A reset link is a way in, so it is issued under the same lock as the
		// others: a password change or reset in flight removes it (revokeSignIns).
		if err := holdSignIns(ctx, tx, userID, Credential{}); err != nil {
			return err
		}
		var current bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE id = $1 AND email = $2)`, userID, email).Scan(&current); err != nil {
			return err
		}
		if !current {
			return ErrNotFound
		}
		if _, err := tx.Exec(ctx, `DELETE FROM password_reset_tokens WHERE user_id = $1`, userID); err != nil {
			return err
		}
		id, err := db.NewID()
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO password_reset_tokens (id, user_id, token_hash, expires_at)
			VALUES ($1, $2, $3, now() + make_interval(secs => $4))`, id, userID, hash[:], ResetTokenLifetime.Seconds())
		return err
	})
	if err != nil {
		return "", err
	}
	return plaintext, nil
}

// ResetPassword spends a reset token, sets the new password and revokes every
// session of the user and every other way in (see revokeSignIns).
func (s *Store) ResetPassword(ctx context.Context, token, password string) error {
	if !validHex64(token) {
		return ErrInvalidResetToken
	}
	tokenHash := HashToken(token)
	var owner PasswordOwner
	err := s.pool.QueryRow(ctx, `SELECT u.name, u.email FROM password_reset_tokens t JOIN users u ON u.id = t.user_id
		WHERE t.token_hash = $1 AND t.used_at IS NULL AND t.expires_at > now()`, tokenHash[:]).Scan(&owner.Name, &owner.Email)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrInvalidResetToken
	}
	if err != nil {
		return err
	}
	if err := s.validateNewPassword(ctx, password, owner); err != nil {
		return err
	}
	hashed, err := hashPassword(password)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// The user's row is locked before the token's, the order issueResetToken
		// takes them in, so a reset racing a new link cannot deadlock.
		var userID uuid.UUID
		err := tx.QueryRow(ctx, `SELECT u.id FROM password_reset_tokens t JOIN users u ON u.id = t.user_id
			WHERE t.token_hash = $1 FOR NO KEY UPDATE OF u`, tokenHash[:]).Scan(&userID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrInvalidResetToken
		}
		if err != nil {
			return err
		}
		err = tx.QueryRow(ctx, `UPDATE password_reset_tokens SET used_at = now()
			WHERE token_hash = $1 AND user_id = $2 AND used_at IS NULL AND expires_at > now()
			RETURNING user_id`, tokenHash[:], userID).Scan(&userID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrInvalidResetToken
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE users SET password_hash = $2, password_changed_at = now(), updated_at = now() WHERE id = $1`, userID, hashed); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM admin_sessions WHERE user_id = $1`, userID); err != nil {
			return err
		}
		// Someone who briefly knew the old password could have added a passkey,
		// an API token or an OAuth grant.
		return s.revokeSignIns(ctx, tx, userID)
	})
}
