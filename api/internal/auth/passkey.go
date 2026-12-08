package auth

import (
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
		RPDisplayName: "Go CMS",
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

// BeginPasskeyRegistration starts a passkey registration bound to the user and browser session.
func (s *Store) BeginPasskeyRegistration(ctx context.Context, userID, sessionID uuid.UUID) (*protocol.CredentialCreation, error) {
	svc, err := s.passkeyService()
	if err != nil {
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

// FinishPasskeyRegistration verifies and stores a passkey attestation.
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
		return nil, fmt.Errorf("%w: %v", ErrPasskeyVerification, err)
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
		return nil, fmt.Errorf("%w: %v", ErrPasskeyVerification, err)
	}
	if !cred.Flags.UserVerified {
		return nil, ErrPasskeyVerification
	}
	transports := make([]string, 0, len(cred.Transport))
	for _, transport := range cred.Transport {
		transports = append(transports, string(transport))
	}
	p := Passkey{Name: name, BackupEligible: cred.Flags.BackupEligible, BackupState: cred.Flags.BackupState, Transports: transports}
	err = s.pool.QueryRow(ctx, `INSERT INTO passkey_credentials (id, user_id, rp_id, credential_id, public_key,
		attestation_type, attestation_format, transports, aaguid, attachment, sign_count, flags,
		backup_eligible, backup_state, name)
		SELECT $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15
		WHERE (SELECT count(*) FROM passkey_credentials WHERE user_id = $2 AND rp_id = $3) < $16
		ON CONFLICT (rp_id, credential_id) DO NOTHING
		RETURNING id, created_at`,
		uuid.New(), userID, svc.rpID, cred.ID, cred.PublicKey, cred.AttestationType, cred.AttestationFormat,
		transports, cred.Authenticator.AAGUID, string(cred.Authenticator.Attachment), int64(cred.Authenticator.SignCount),
		int16(cred.Flags.ProtocolValue()), cred.Flags.BackupEligible, cred.Flags.BackupState, name, MaxPasskeysPerUser).
		Scan(&p.ID, &p.CreatedAt)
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
