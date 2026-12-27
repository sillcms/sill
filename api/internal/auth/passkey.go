package auth

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/db"
)

const (
	PasskeyChallengeTTL  = 5 * time.Minute
	MaxPasskeysPerUser   = 10
	MaxPasskeyNameLength = 64
	DefaultPasskeyName   = "Passkey"

	passkeyHandleLength = 64
)

var (
	ErrPasskeysUnavailable = errors.New("passkeys are unavailable")
	ErrPasskeyChallenge    = errors.New("passkey challenge invalid, used or expired")
	ErrPasskeyVerification = errors.New("passkey verification failed")
	ErrPasskeyLimit        = errors.New("passkey limit reached")
	ErrPasskeyDuplicate    = errors.New("passkey already registered")
	ErrPasskeyNotFound     = db.NotFound("passkey not found")
	ErrPasskeyCloned       = errors.New("passkey refused: possible cloned authenticator")
	// ErrPasskeyNeedsPassword refuses a passkey on its own that a password change
	// or reset kept (see revokeSignIns).
	ErrPasskeyNeedsPassword = errors.New("passkey needs the new password first")
	ErrPasskeyLoginLimited  = errors.New("too many passkey attempts")
)

type passkeyCeremonies struct {
	wa   *webauthn.WebAuthn
	rpID string
}

// ConfigurePasskeys installs the relying party passkeys are bound to.
func (s *Store) ConfigurePasskeys(rpID string, origins []string) error {
	timeout := webauthn.TimeoutConfig{Enforce: true, Timeout: PasskeyChallengeTTL, TimeoutUVD: PasskeyChallengeTTL}
	wa, err := webauthn.New(&webauthn.Config{
		RPID:          rpID,
		RPDisplayName: "Sill",
		RPOrigins:     origins,
		AuthenticatorSelection: protocol.AuthenticatorSelection{
			ResidentKey:      protocol.ResidentKeyRequirementRequired,
			UserVerification: protocol.VerificationRequired,
		},
		Timeouts: webauthn.TimeoutsConfig{Login: timeout, Registration: timeout},
	})
	if err != nil {
		return fmt.Errorf("passkey config: %w", err)
	}
	s.passkeys = &passkeyCeremonies{wa: wa, rpID: rpID}
	return nil
}

func (s *Store) passkeyService() (*passkeyCeremonies, error) {
	if s.passkeys == nil {
		return nil, ErrPasskeysUnavailable
	}
	return s.passkeys, nil
}

// Passkey is the safe API view of one credential.
type Passkey struct {
	ID             uuid.UUID  `json:"id"`
	Name           string     `json:"name"`
	CreatedAt      time.Time  `json:"created_at"`
	LastUsedAt     *time.Time `json:"last_used_at"`
	BackupEligible bool       `json:"backup_eligible"`
	BackupState    bool       `json:"backup_state"`
	Transports     []string   `json:"transports"`
}

type storedPasskeyCredential struct {
	rowID uuid.UUID
	cred  webauthn.Credential
}

type passkeyAccount struct {
	userID      uuid.UUID
	email       string
	handle      []byte
	name        string
	displayName string
	creds       []storedPasskeyCredential
}

func (a *passkeyAccount) WebAuthnID() []byte          { return a.handle }
func (a *passkeyAccount) WebAuthnName() string        { return a.name }
func (a *passkeyAccount) WebAuthnDisplayName() string { return a.displayName }
func (a *passkeyAccount) WebAuthnCredentials() []webauthn.Credential {
	out := make([]webauthn.Credential, 0, len(a.creds))
	for _, c := range a.creds {
		out = append(out, c.cred)
	}
	return out
}

func normalizePasskeyName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return DefaultPasskeyName, nil
	}
	if !utf8.ValidString(name) || utf8.RuneCountInString(name) > MaxPasskeyNameLength {
		return "", ValidationError{Msg: "passkey name must be at most 64 characters", Field: "name"}
	}
	for _, r := range name {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return "", ValidationError{Msg: "passkey name must not contain control characters", Field: "name"}
		}
	}
	return name, nil
}

func (s *Store) passkeyHandle(ctx context.Context, userID uuid.UUID, create bool) ([]byte, error) {
	svc, err := s.passkeyService()
	if err != nil {
		return nil, err
	}
	if create {
		h := make([]byte, passkeyHandleLength)
		if _, err := rand.Read(h); err != nil {
			return nil, err
		}
		if _, err := s.pool.Exec(ctx, `INSERT INTO passkey_handles (user_id, rp_id, handle) VALUES ($1, $2, $3)
			ON CONFLICT (user_id, rp_id) DO NOTHING`, userID, svc.rpID, h); err != nil {
			return nil, err
		}
	}
	var h []byte
	err = s.pool.QueryRow(ctx, `SELECT handle FROM passkey_handles WHERE user_id = $1 AND rp_id = $2`, userID, svc.rpID).Scan(&h)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return h, err
}

func (s *Store) passkeyCredentials(ctx context.Context, userID uuid.UUID) ([]storedPasskeyCredential, error) {
	svc, err := s.passkeyService()
	if err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `SELECT id, credential_id, public_key, attestation_type, attestation_format,
		transports, aaguid, attachment, sign_count, clone_warning, flags
		FROM passkey_credentials WHERE user_id = $1 AND rp_id = $2 ORDER BY created_at`, userID, svc.rpID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []storedPasskeyCredential
	for rows.Next() {
		var (
			stored     storedPasskeyCredential
			transports []string
			attachment string
			signCount  int64
			flags      int16
		)
		c := &stored.cred
		if err := rows.Scan(&stored.rowID, &c.ID, &c.PublicKey, &c.AttestationType, &c.AttestationFormat,
			&transports, &c.Authenticator.AAGUID, &attachment, &signCount, &c.Authenticator.CloneWarning, &flags); err != nil {
			return nil, err
		}
		for _, transport := range transports {
			c.Transport = append(c.Transport, protocol.AuthenticatorTransport(transport))
		}
		c.Authenticator.Attachment = protocol.AuthenticatorAttachment(attachment)
		c.Authenticator.SignCount = uint32(signCount)
		c.Flags = webauthn.NewCredentialFlags(protocol.AuthenticatorFlags(flags))
		out = append(out, stored)
	}
	return out, rows.Err()
}

func (s *Store) savePasskeyChallenge(ctx context.Context, ceremony string, userID, sessionID *uuid.UUID, sd *webauthn.SessionData) error {
	data, err := json.Marshal(sd)
	if err != nil {
		return err
	}
	if _, err := s.pool.Exec(ctx, `DELETE FROM passkey_challenges WHERE expires_at <= now()`); err != nil {
		return err
	}
	_, err = s.pool.Exec(ctx, `INSERT INTO passkey_challenges (challenge, ceremony, user_id, session_id, data, expires_at)
		VALUES ($1, $2, $3, $4, $5, now() + make_interval(secs => $6))`,
		sd.Challenge, ceremony, userID, sessionID, data, PasskeyChallengeTTL.Seconds())
	return err
}

func (s *Store) consumePasskeyChallenge(ctx context.Context, ceremony, challenge string, userID, sessionID *uuid.UUID) (*webauthn.SessionData, error) {
	if challenge == "" {
		return nil, ErrPasskeyChallenge
	}
	var data []byte
	err := s.pool.QueryRow(ctx, `DELETE FROM passkey_challenges
		WHERE challenge = $1 AND ceremony = $2 AND expires_at > now()
			AND ($3::uuid IS NULL OR user_id = $3)
			AND ($4::uuid IS NULL OR session_id = $4)
		RETURNING data`, challenge, ceremony, userID, sessionID).Scan(&data)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrPasskeyChallenge
	}
	if err != nil {
		return nil, err
	}
	var sd webauthn.SessionData
	if err := json.Unmarshal(data, &sd); err != nil {
		return nil, err
	}
	return &sd, nil
}

const (
	passkeyCeremonyRegister = "register"
	passkeyCeremonyLogin    = "login"
)

// BeginPasskeyRegistration starts a passkey registration bound to the user and
// browser session. For the session of a sign-in that has to set up a second step
// it returns ErrInvalidToken or ErrSecondStepNotCounted as
// FinishPasskeyRegistration does.
func (s *Store) BeginPasskeyRegistration(ctx context.Context, userID, sessionID uuid.UUID) (*protocol.CredentialCreation, error) {
	svc, err := s.passkeyService()
	if err != nil {
		return nil, err
	}
	if err := s.checkSetUp(ctx, s.pool, userID, sessionID, SecondStepPasskey); err != nil {
		return nil, err
	}
	creds, err := s.passkeyCredentials(ctx, userID)
	if err != nil {
		return nil, err
	}
	if len(creds) >= MaxPasskeysPerUser {
		return nil, ErrPasskeyLimit
	}
	u, err := scanUser(s.pool.QueryRow(ctx, `SELECT `+userCols+` FROM users WHERE id = $1`, userID))
	if err != nil {
		return nil, err
	}
	h, err := s.passkeyHandle(ctx, userID, true)
	if err != nil {
		return nil, err
	}
	displayName := u.Name
	if displayName == "" {
		displayName = u.Email
	}
	acct := &passkeyAccount{handle: h, name: u.Email, displayName: displayName, creds: creds}
	creation, sd, err := svc.wa.BeginRegistration(acct,
		webauthn.WithResidentKeyRequirement(protocol.ResidentKeyRequirementRequired),
		webauthn.WithExclusions(webauthn.Credentials(acct.WebAuthnCredentials()).CredentialDescriptors()),
	)
	if err != nil {
		return nil, err
	}
	if err := s.savePasskeyChallenge(ctx, passkeyCeremonyRegister, &userID, &sessionID, sd); err != nil {
		return nil, err
	}
	return creation, nil
}

// FinishPasskeyRegistration verifies and stores a passkey attestation. It returns
// ErrInvalidToken when the session ended or, while its sign-in still needs a
// second step, when the user has one already.
func (s *Store) FinishPasskeyRegistration(ctx context.Context, userID, sessionID uuid.UUID, name string, body []byte) (*Passkey, error) {
	svc, err := s.passkeyService()
	if err != nil {
		return nil, err
	}
	name, err = normalizePasskeyName(name)
	if err != nil {
		return nil, err
	}
	parsed, err := protocol.ParseCredentialCreationResponseBytes(body)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrPasskeyVerification, err)
	}
	sd, err := s.consumePasskeyChallenge(ctx, passkeyCeremonyRegister, parsed.Response.CollectedClientData.Challenge, &userID, &sessionID)
	if err != nil {
		return nil, err
	}
	h, err := s.passkeyHandle(ctx, userID, false)
	if err != nil {
		return nil, err
	}
	if h == nil {
		return nil, ErrPasskeyChallenge
	}
	cred, err := svc.wa.CreateCredential(&passkeyAccount{handle: h}, *sd, parsed)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrPasskeyVerification, err)
	}
	if !cred.Flags.UserVerified {
		return nil, ErrPasskeyVerification
	}
	transports := make([]string, 0, len(cred.Transport))
	for _, transport := range cred.Transport {
		transports = append(transports, string(transport))
	}
	p := Passkey{Name: name, BackupEligible: cred.Flags.BackupEligible, BackupState: cred.Flags.BackupState, Transports: transports}
	id, err := db.NewID()
	if err != nil {
		return nil, err
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.lockSetUp(ctx, tx, userID, sessionID, SecondStepPasskey); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `INSERT INTO passkey_credentials (id, user_id, rp_id, credential_id, public_key,
		attestation_type, attestation_format, transports, aaguid, attachment, sign_count, flags,
		backup_eligible, backup_state, name)
		SELECT $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15
		WHERE (SELECT count(*) FROM passkey_credentials WHERE user_id = $2 AND rp_id = $3) < $16
		ON CONFLICT (rp_id, credential_id) DO NOTHING
		RETURNING id, created_at`,
			id, userID, svc.rpID, cred.ID, cred.PublicKey, cred.AttestationType, cred.AttestationFormat,
			transports, cred.Authenticator.AAGUID, string(cred.Authenticator.Attachment), int64(cred.Authenticator.SignCount),
			int16(cred.Flags.ProtocolValue()), cred.Flags.BackupEligible, cred.Flags.BackupState, name, MaxPasskeysPerUser).
			Scan(&p.ID, &p.CreatedAt); err != nil {
			return err
		}
		return s.endWaitingSignIns(ctx, tx, userID, sessionID)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		var duplicate bool
		if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM passkey_credentials WHERE rp_id = $1 AND credential_id = $2)`,
			svc.rpID, cred.ID).Scan(&duplicate); err != nil {
			return nil, err
		}
		if duplicate {
			return nil, ErrPasskeyDuplicate
		}
		return nil, ErrPasskeyLimit
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

// BeginPasskeyLogin starts a discoverable, usernameless passkey sign-in.
func (s *Store) BeginPasskeyLogin(ctx context.Context) (*protocol.CredentialAssertion, error) {
	svc, err := s.passkeyService()
	if err != nil {
		return nil, err
	}
	assertion, sd, err := svc.wa.BeginDiscoverableLogin()
	if err != nil {
		return nil, err
	}
	if err := s.savePasskeyChallenge(ctx, passkeyCeremonyLogin, nil, nil, sd); err != nil {
		return nil, err
	}
	return assertion, nil
}

func (s *Store) passkeyAccountByHandle(ctx context.Context, userHandle []byte) (*passkeyAccount, error) {
	svc, err := s.passkeyService()
	if err != nil {
		return nil, err
	}
	var acct passkeyAccount
	err = s.pool.QueryRow(ctx, `SELECT u.id, u.email, u.name
		FROM passkey_handles h JOIN users u ON u.id = h.user_id
		WHERE h.rp_id = $1 AND h.handle = $2`, svc.rpID, userHandle).
		Scan(&acct.userID, &acct.email, &acct.displayName)
	if err != nil {
		return nil, err
	}
	acct.handle = userHandle
	acct.name = acct.email
	creds, err := s.passkeyCredentials(ctx, acct.userID)
	if err != nil {
		return nil, err
	}
	acct.creds = creds
	return &acct, nil
}

func hasPasskeyCredential(acct *passkeyAccount, id []byte) bool {
	if acct == nil {
		return false
	}
	for _, cred := range acct.creds {
		if bytes.Equal(cred.cred.ID, id) {
			return true
		}
	}
	return false
}

// recordRegisteredPasskeyFailure records a failure only while the credential is
// still one of the account's passkeys. One that was removed does not count
// against the account that had it.
func (s *Store) recordRegisteredPasskeyFailure(ctx context.Context, acct *passkeyAccount, id []byte, meta LoginMetadata) error {
	if !hasPasskeyCredential(acct, id) {
		return nil
	}
	return s.recordPasskeyFailure(ctx, acct, meta)
}

func (s *Store) recordPasskeyFailure(ctx context.Context, acct *passkeyAccount, meta LoginMetadata) error {
	if acct == nil || acct.userID == uuid.Nil {
		return nil
	}
	return s.recordLogin(ctx, &acct.userID, acct.email, false, "passkey", cleanLoginMetadata(meta))
}

// RecordRefusedPasskey records a passkey that verified but cannot complete the
// waiting sign-in as a failure of the person whose sign-in waits.
func (s *Store) RecordRefusedPasskey(ctx context.Context, userID uuid.UUID, meta LoginMetadata) error {
	return s.recordReauthenticationFailure(ctx, userID, "passkey", meta)
}

// FinishPasskeyLogin verifies a discoverable assertion and returns its owner and
// the passkey's row ID, which CompletePasskeyLogin checks again. A
// non-nil user ID with an error means the failure belongs to that user's
// per-user attempt limit.
func (s *Store) FinishPasskeyLogin(ctx context.Context, body []byte, meta LoginMetadata) (userID, passkeyID uuid.UUID, err error) {
	svc, err := s.passkeyService()
	if err != nil {
		return uuid.Nil, uuid.Nil, err
	}
	parsed, err := protocol.ParseCredentialRequestResponseBytes(body)
	if err != nil {
		return uuid.Nil, uuid.Nil, fmt.Errorf("%w: %w", ErrPasskeyVerification, err)
	}
	sd, err := s.consumePasskeyChallenge(ctx, passkeyCeremonyLogin, parsed.Response.CollectedClientData.Challenge, nil, nil)
	if err != nil {
		return uuid.Nil, uuid.Nil, err
	}
	var found *passkeyAccount
	var lookupErr error
	lookup := func(_, userHandle []byte) (webauthn.User, error) {
		acct, err := s.passkeyAccountByHandle(ctx, userHandle)
		if err != nil {
			if !errors.Is(err, pgx.ErrNoRows) {
				lookupErr = err
			}
			return nil, ErrPasskeyVerification
		}
		failures, err := s.CountFailedTwoFactorAttempts(ctx, acct.userID, 15*time.Minute)
		if err != nil {
			lookupErr = err
			return nil, ErrPasskeyVerification
		}
		if failures >= 10 {
			lookupErr = ErrPasskeyLoginLimited
			found = acct
			return nil, ErrPasskeyVerification
		}
		found = acct
		return acct, nil
	}
	_, cred, err := svc.wa.ValidatePasskeyLogin(lookup, *sd, parsed)
	if lookupErr != nil {
		if errors.Is(lookupErr, ErrPasskeyLoginLimited) {
			return found.userID, uuid.Nil, lookupErr
		}
		return uuid.Nil, uuid.Nil, lookupErr
	}
	if err != nil || found == nil {
		if recErr := s.recordRegisteredPasskeyFailure(ctx, found, parsed.RawID, meta); recErr != nil {
			return foundUserID(found), uuid.Nil, recErr
		}
		return foundUserID(found), uuid.Nil, fmt.Errorf("%w: %w", ErrPasskeyVerification, err)
	}
	if !parsed.Response.AuthenticatorData.Flags.HasUserVerified() {
		if recErr := s.recordRegisteredPasskeyFailure(ctx, found, parsed.RawID, meta); recErr != nil {
			return found.userID, uuid.Nil, recErr
		}
		return found.userID, uuid.Nil, ErrPasskeyVerification
	}
	var stored *storedPasskeyCredential
	for i := range found.creds {
		if bytes.Equal(found.creds[i].cred.ID, cred.ID) {
			stored = &found.creds[i]
		}
	}
	if stored == nil {
		if recErr := s.recordRegisteredPasskeyFailure(ctx, found, parsed.RawID, meta); recErr != nil {
			return found.userID, uuid.Nil, recErr
		}
		return found.userID, uuid.Nil, ErrPasskeyVerification
	}
	if stored.cred.Authenticator.CloneWarning {
		if recErr := s.recordPasskeyFailure(ctx, found, meta); recErr != nil {
			return found.userID, uuid.Nil, recErr
		}
		return found.userID, uuid.Nil, ErrPasskeyCloned
	}
	if cred.Authenticator.CloneWarning {
		if _, err := s.pool.Exec(ctx, `UPDATE passkey_credentials SET clone_warning = true WHERE id = $1`, stored.rowID); err != nil {
			return found.userID, uuid.Nil, err
		}
		if recErr := s.recordPasskeyFailure(ctx, found, meta); recErr != nil {
			return found.userID, uuid.Nil, recErr
		}
		return found.userID, uuid.Nil, ErrPasskeyCloned
	}
	// Compare-and-set on the counter: two sign-ins racing with one counter value can't both pass.
	res, err := s.pool.Exec(ctx, `UPDATE passkey_credentials
		SET sign_count = $2, flags = $3, backup_state = $4, last_used_at = now()
		WHERE id = $1 AND sign_count = $5 AND NOT clone_warning`,
		stored.rowID, int64(cred.Authenticator.SignCount), int16(cred.Flags.ProtocolValue()), cred.Flags.BackupState,
		int64(stored.cred.Authenticator.SignCount))
	if err != nil {
		return found.userID, uuid.Nil, err
	}
	if res.RowsAffected() != 1 {
		if recErr := s.recordPasskeyFailure(ctx, found, meta); recErr != nil {
			return found.userID, uuid.Nil, recErr
		}
		return found.userID, uuid.Nil, ErrPasskeyVerification
	}
	return found.userID, stored.rowID, nil
}

func foundUserID(acct *passkeyAccount) uuid.UUID {
	if acct == nil {
		return uuid.Nil
	}
	return acct.userID
}

const passkeyViewCols = `id, name, created_at, last_used_at, backup_eligible, backup_state, transports`

func scanPasskey(row pgx.Row) (*Passkey, error) {
	var p Passkey
	err := row.Scan(&p.ID, &p.Name, &p.CreatedAt, &p.LastUsedAt, &p.BackupEligible, &p.BackupState, &p.Transports)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrPasskeyNotFound
	}
	return &p, err
}

// ListPasskeys returns the user's passkeys for this relying party, oldest first.
func (s *Store) ListPasskeys(ctx context.Context, userID uuid.UUID) ([]Passkey, error) {
	svc, err := s.passkeyService()
	if err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `SELECT `+passkeyViewCols+` FROM passkey_credentials
		WHERE user_id = $1 AND rp_id = $2 ORDER BY created_at, id`, userID, svc.rpID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Passkey, error) {
		p, err := scanPasskey(row)
		if err != nil {
			return Passkey{}, err
		}
		return *p, nil
	})
}

// RenamePasskey changes the display name of one of the user's passkeys.
func (s *Store) RenamePasskey(ctx context.Context, userID, passkeyID uuid.UUID, name string) (*Passkey, error) {
	svc, err := s.passkeyService()
	if err != nil {
		return nil, err
	}
	name, err = normalizePasskeyName(name)
	if err != nil {
		return nil, err
	}
	return scanPasskey(s.pool.QueryRow(ctx, `UPDATE passkey_credentials SET name = $4
		WHERE id = $1 AND user_id = $2 AND rp_id = $3
		RETURNING `+passkeyViewCols, passkeyID, userID, svc.rpID, name))
}

// DeletePasskey removes one of the user's passkeys and ends the sessions a
// passkey signed in, except keepSessionID.
func (s *Store) DeletePasskey(ctx context.Context, userID, passkeyID, keepSessionID uuid.UUID) error {
	svc, err := s.passkeyService()
	if err != nil {
		return err
	}
	// A session does not record which passkey signed it in.
	removed, err := s.removeSignInMethod(ctx, userID, keepSessionID, true, []string{"passkey"},
		`DELETE FROM passkey_credentials WHERE user_id = $1 AND id = $2 AND rp_id = $3`, passkeyID, svc.rpID)
	if err != nil {
		return err
	}
	if !removed {
		return ErrPasskeyNotFound
	}
	return nil
}

// CompletePasskeyLogin creates the same browser session a password sign-in uses.
// A user-verified passkey is itself the second factor, so nothing is missing
// while passkeys count as one, and then it trusts the browser when meta asks for
// it. It returns ErrInvalidCredentials when passkeyID was deleted since
// FinishPasskeyLogin, for example by a password reset, and
// ErrPasskeyNeedsPassword when one kept it and meta names no sign-in that waits.
func (s *Store) CompletePasskeyLogin(ctx context.Context, userID, passkeyID uuid.UUID, meta LoginMetadata) (LoginResult, error) {
	meta = cleanLoginMetadata(meta)
	u, err := scanUser(s.pool.QueryRow(ctx, `SELECT `+userCols+` FROM users WHERE id = $1`, userID))
	if err != nil {
		return LoginResult{}, err
	}
	plaintext, err := randomHex()
	if err != nil {
		return LoginResult{}, err
	}
	tokenHash := HashToken(plaintext)
	res, err := db.InTx(ctx, s.pool, func(tx pgx.Tx) (LoginResult, error) {
		step, err := s.secondFactorState(ctx, tx, u.ID, "passkey")
		if err != nil {
			return LoginResult{}, err
		}
		meta.secondStepBy = step.by
		expiresAt, err := s.insertLoginSession(ctx, tx, u.ID, signInProof{passkeyID: passkeyID}, tokenHash, "passkey", meta, step.state)
		if err != nil {
			return LoginResult{}, err
		}
		// The reset deleted every sign-in that waited, so one that exists by now
		// began after it, with the new password or with single sign-on. Only a
		// finished sign-in with the password lets the passkey sign in alone again.
		tag, err := tx.Exec(ctx, `UPDATE passkey_credentials k SET needs_password = k.needs_password AND NOT ($4 AND w.method = 'password')
			FROM (SELECT (SELECT method FROM admin_sessions
				WHERE id = $2 AND user_id = $3 AND second_factor_state = 'pending_verification') AS method) w
			WHERE k.id = $1 AND (NOT k.needs_password OR w.method IS NOT NULL)`, passkeyID, meta.WaitingSession, u.ID, step.state == "verified")
		if err != nil {
			return LoginResult{}, err
		}
		if tag.RowsAffected() == 0 {
			return LoginResult{}, ErrPasskeyNeedsPassword
		}
		res := step.result(plaintext, u, expiresAt)
		if step.state != "verified" {
			return res, nil
		}
		if err := s.recordLoginTx(ctx, tx, &u.ID, u.Email, true, "passkey", meta); err != nil {
			return LoginResult{}, err
		}
		if meta.TrustBrowser {
			// The rules may have changed until insertLoginSession locked them.
			var counts bool
			err := tx.QueryRow(ctx, `SELECT NOT EXISTS (SELECT 1 FROM two_factor_policy WHERE passkey_off_since IS NOT NULL)`).Scan(&counts)
			if err != nil || !counts {
				return res, err
			}
			err = trustBrowser(ctx, tx, u.ID, meta, &res)
			return res, err
		}
		return res, nil
	})
	if errors.Is(err, ErrPasskeyNeedsPassword) {
		// Recorded here because the refusal rolled the transaction back. It can be
		// the person the password was changed against.
		if recErr := s.recordLogin(ctx, &u.ID, u.Email, false, "passkey", meta); recErr != nil {
			return LoginResult{}, recErr
		}
	}
	return res, err
}
