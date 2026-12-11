package auth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"golang.org/x/oauth2"

	"gocms/api/internal/db"
)

const (
	// OIDCStateLifetime is how long a started sign-in may wait for the
	// provider's callback.
	OIDCStateLifetime = 10 * time.Minute
	// OIDCBindingCookieName holds the secret that ties a started sign-in to
	// the browser that started it.
	OIDCBindingCookieName = "cms_oidc_binding"

	oidcHTTPTimeout = 10 * time.Second
)

var (
	// ErrOIDCDisabled means no OpenID Connect provider is configured.
	ErrOIDCDisabled = errors.New("single sign-on is not configured")
	// ErrOIDCState means the callback's state is unknown, already used,
	// expired, or was started in another browser.
	ErrOIDCState = errors.New("single sign-on state is invalid")
	// ErrOIDCToken means the provider's answer did not verify: the code
	// exchange failed, or the ID token's signature, issuer, audience, expiry
	// or nonce was wrong.
	ErrOIDCToken = errors.New("single sign-on response did not verify")
)

// OIDCRefusal is a verified provider sign-in that Sill's policy turns away.
// Reason is one of the OIDCRefused* codes and is safe to show.
type OIDCRefusal struct {
	Reason string
}

func (e *OIDCRefusal) Error() string { return "single sign-on refused: " + e.Reason }

const (
	OIDCRefusedUnverifiedEmail = "email_unverified"
	OIDCRefusedDomain          = "domain_not_allowed"
	OIDCRefusedNotInvited      = "not_invited"
	OIDCRefusedNotLinked       = "not_linked"
	OIDCRefusedTwoFactorSetup  = "two_factor_setup_required"
	OIDCRefusedAccountUnusable = "account_unavailable"
)

// OIDCConfig configures sign-in with one OpenID Connect provider.
type OIDCConfig struct {
	// Name labels the sign-in button and users.email_managed_by.
	Name         string
	IssuerURL    string
	ClientID     string
	ClientSecret string
	// CallbackURL is the redirect URI registered with the provider.
	CallbackURL string
	// AdminURL is the admin app's base URL: relative return paths resolve
	// against it, and its origin may always be returned to.
	AdminURL string
	// ReturnOrigins are further origins an absolute return URL may use.
	ReturnOrigins []string
	// HTTPClient makes the discovery, key and token requests. Nil uses a
	// client with a 10 second timeout.
	HTTPClient *http.Client
}

type oidcSignIn struct {
	cfg     OIDCConfig
	origins []string
	sealer  *Sealer

	// Discovery runs on first use rather than at startup, so a provider
	// outage does not stop the API from starting; a failure is retried on
	// the next sign-in.
	mu       sync.Mutex
	provider *oidc.Provider
}

// ConfigureOIDC turns on sign-in with an OpenID Connect provider. The state
// sealing key is derived from the client secret, so rotating the secret only
// fails sign-ins started before the rotation.
func (s *Store) ConfigureOIDC(cfg OIDCConfig) error {
	if cfg.IssuerURL == "" || cfg.ClientID == "" || cfg.ClientSecret == "" || cfg.CallbackURL == "" || cfg.AdminURL == "" {
		return errors.New("oidc: issuer, client id, client secret, callback URL and admin URL are required")
	}
	admin, err := url.Parse(cfg.AdminURL)
	if err != nil || (admin.Scheme != "http" && admin.Scheme != "https") || admin.Host == "" {
		return errors.New("oidc: admin URL must be an absolute http(s) URL")
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{Timeout: oidcHTTPTimeout}
	}
	cfg.AdminURL = strings.TrimSuffix(cfg.AdminURL, "/")
	key := sha256.Sum256([]byte("sill/oidc-state/v1\x00" + cfg.ClientSecret))
	sealer, err := NewSealer(key[:])
	if err != nil {
		return err
	}
	origins := []string{admin.Scheme + "://" + admin.Host}
	for _, o := range cfg.ReturnOrigins {
		origins = append(origins, strings.TrimSuffix(o, "/"))
	}
	s.oidc = &oidcSignIn{cfg: cfg, origins: origins, sealer: sealer}
	return nil
}

// OIDCProviderName returns the configured provider's name, or "" when single
// sign-on is off.
func (s *Store) OIDCProviderName() string {
	if s.oidc == nil {
		return ""
	}
	return s.oidc.cfg.Name
}

// OIDCLoginURL returns the admin's sign-in page, where callback failures are
// sent with a reason. It is "" when single sign-on is off.
func (s *Store) OIDCLoginURL() string {
	if s.oidc == nil {
		return ""
	}
	return s.oidc.cfg.AdminURL + "/login"
}

func (o *oidcSignIn) discover(ctx context.Context) (*oidc.Provider, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.provider != nil {
		return o.provider, nil
	}
	p, err := oidc.NewProvider(oidc.ClientContext(ctx, o.cfg.HTTPClient), o.cfg.IssuerURL)
	if err != nil {
		return nil, fmt.Errorf("oidc discovery: %w", err)
	}
	o.provider = p
	return p, nil
}

func (o *oidcSignIn) oauth(p *oidc.Provider) *oauth2.Config {
	return &oauth2.Config{
		ClientID:     o.cfg.ClientID,
		ClientSecret: o.cfg.ClientSecret,
		Endpoint:     p.Endpoint(),
		RedirectURL:  o.cfg.CallbackURL,
		Scopes:       []string{oidc.ScopeOpenID, "email", "profile"},
	}
}

// returnURL resolves a requested return target to an absolute URL, or
// returns false when the target is unsafe. A relative target must start with
// "/" and not "//"; browsers read a backslash as a slash, so none may appear.
// An absolute target must be http(s) on an allowed origin.
func (o *oidcSignIn) returnURL(target string) (string, bool) {
	if target == "" {
		target = "/"
	}
	if strings.ContainsFunc(target, func(r rune) bool { return r == '\\' || r < 0x20 || r == 0x7f }) {
		return "", false
	}
	if strings.HasPrefix(target, "/") {
		if strings.HasPrefix(target, "//") {
			return "", false
		}
		return o.cfg.AdminURL + target, true
	}
	u, err := url.Parse(target)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return "", false
	}
	if !slices.Contains(o.origins, u.Scheme+"://"+u.Host) {
		return "", false
	}
	return u.String(), true
}

// OIDCStart is a started sign-in: send the browser to URL and keep Binding in
// the OIDCBindingCookieName cookie until the callback.
type OIDCStart struct {
	URL     string
	Binding string
}

// StartOIDCSignIn records a single-use sign-in state and returns the
// provider's authorization URL, with PKCE and a nonce. returnTo is where the
// browser goes after signing in; an unsafe target is a ValidationError.
func (s *Store) StartOIDCSignIn(ctx context.Context, returnTo string) (OIDCStart, error) {
	o := s.oidc
	if o == nil {
		return OIDCStart{}, ErrOIDCDisabled
	}
	target, ok := o.returnURL(returnTo)
	if !ok {
		return OIDCStart{}, ValidationError{Msg: "redirect must be a path on this site or an allowed origin", Field: "redirect"}
	}
	p, err := o.discover(ctx)
	if err != nil {
		return OIDCStart{}, err
	}
	state, err := randomHex()
	if err != nil {
		return OIDCStart{}, err
	}
	binding, err := randomHex()
	if err != nil {
		return OIDCStart{}, err
	}
	nonce, err := randomHex()
	if err != nil {
		return OIDCStart{}, err
	}
	verifier := oauth2.GenerateVerifier()
	stateHash := HashToken(state)
	bindingHash := HashToken(binding)
	sealed, err := o.sealer.Seal(verifier+" "+nonce, stateHash)
	if err != nil {
		return OIDCStart{}, err
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM oidc_sign_in_states WHERE expires_at <= now()`); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO oidc_sign_in_states (state_hash, binding_hash, sealed, redirect_to, expires_at)
			VALUES ($1, $2, $3, $4, now() + make_interval(secs => $5))`,
			stateHash[:], bindingHash[:], sealed, target, OIDCStateLifetime.Seconds())
		return err
	})
	if err != nil {
		return OIDCStart{}, fmt.Errorf("save oidc state: %w", err)
	}
	authURL := o.oauth(p).AuthCodeURL(state, oauth2.S256ChallengeOption(verifier), oidc.Nonce(nonce))
	return OIDCStart{URL: authURL, Binding: binding}, nil
}

// OIDCResult is a finished provider sign-in. ReturnTo is the absolute URL
// checked when the sign-in started.
type OIDCResult struct {
	LoginResult
	ReturnTo string
}

type oidcClaims struct {
	Email         string `json:"email"`
	EmailVerified any    `json:"email_verified"`
	Name          string `json:"name"`
}

// emailVerified accepts the claim as a JSON boolean or as the string "true",
// which some providers send.
func (c oidcClaims) emailVerified() bool {
	switch v := c.EmailVerified.(type) {
	case bool:
		return v
	case string:
		return v == "true"
	}
	return false
}

// FinishOIDCSignIn completes the provider callback and starts a session under
// the same rules as a password sign-in: the lockout, two-step verification
// and session policy all apply.
//
// The state row is spent only when binding matches the browser that started
// the sign-in, so someone who learns a state value cannot use it up. Errors:
// ErrOIDCDisabled, ErrOIDCState, ErrOIDCToken, *OIDCRefusal and
// ErrAccountLocked.
func (s *Store) FinishOIDCSignIn(ctx context.Context, state, binding, code string, meta LoginMetadata) (OIDCResult, error) {
	o := s.oidc
	if o == nil {
		return OIDCResult{}, ErrOIDCDisabled
	}
	if state == "" || binding == "" || code == "" {
		return OIDCResult{}, ErrOIDCState
	}
	stateHash := HashToken(state)
	bindingHash := HashToken(binding)
	var sealed, returnTo string
	var live bool
	err := s.pool.QueryRow(ctx, `DELETE FROM oidc_sign_in_states
		WHERE state_hash = $1 AND binding_hash = $2
		RETURNING sealed, redirect_to, expires_at > now()`, stateHash[:], bindingHash[:]).Scan(&sealed, &returnTo, &live)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && !live {
		return OIDCResult{}, ErrOIDCState
	}
	if err != nil {
		return OIDCResult{}, fmt.Errorf("spend oidc state: %w", err)
	}
	opened, err := o.sealer.Open(sealed, stateHash)
	if err != nil {
		return OIDCResult{}, ErrOIDCState
	}
	verifier, nonce, ok := strings.Cut(opened, " ")
	if !ok {
		return OIDCResult{}, ErrOIDCState
	}

	p, err := o.discover(ctx)
	if err != nil {
		return OIDCResult{}, err
	}
	httpCtx := oidc.ClientContext(ctx, o.cfg.HTTPClient)
	tok, err := o.oauth(p).Exchange(httpCtx, code, oauth2.VerifierOption(verifier))
	if err != nil {
		return OIDCResult{}, fmt.Errorf("%w: code exchange: %w", ErrOIDCToken, err)
	}
	raw, _ := tok.Extra("id_token").(string)
	if raw == "" {
		return OIDCResult{}, fmt.Errorf("%w: no id_token in the token response", ErrOIDCToken)
	}
	idToken, err := p.Verifier(&oidc.Config{ClientID: o.cfg.ClientID}).Verify(httpCtx, raw)
	if err != nil {
		return OIDCResult{}, fmt.Errorf("%w: %w", ErrOIDCToken, err)
	}
	if subtle.ConstantTimeCompare([]byte(idToken.Nonce), []byte(nonce)) != 1 {
		return OIDCResult{}, fmt.Errorf("%w: nonce mismatch", ErrOIDCToken)
	}
	var claims oidcClaims
	if err := idToken.Claims(&claims); err != nil {
		return OIDCResult{}, fmt.Errorf("%w: claims: %w", ErrOIDCToken, err)
	}

	meta = cleanLoginMetadata(meta)
	email := normalizeEmail(claims.Email)
	res, err := s.signInWithOIDC(ctx, o, idToken.Issuer, idToken.Subject, email, claims, meta)
	if refusal, ok := errors.AsType[*OIDCRefusal](err); ok && email != "" {
		if err := s.recordLogin(ctx, nil, email, false, "oidc", meta); err != nil {
			return OIDCResult{}, err
		}
		return OIDCResult{}, refusal
	}
	if err != nil {
		return OIDCResult{}, err
	}
	return OIDCResult{LoginResult: res, ReturnTo: returnTo}, nil
}

func (s *Store) signInWithOIDC(ctx context.Context, o *oidcSignIn, issuer, subject, email string, claims oidcClaims, meta LoginMetadata) (LoginResult, error) {
	if email == "" || !claims.emailVerified() {
		return LoginResult{}, &OIDCRefusal{Reason: OIDCRefusedUnverifiedEmail}
	}
	policy, err := s.GetOIDCPolicy(ctx)
	if err != nil {
		return LoginResult{}, err
	}
	_, domain, _ := strings.Cut(email, "@")
	if len(policy.AllowedDomains) > 0 && !slices.Contains(policy.AllowedDomains, domain) {
		return LoginResult{}, &OIDCRefusal{Reason: OIDCRefusedDomain}
	}
	locked, err := s.lockedOut(ctx, email, meta.ClientKey)
	if err != nil {
		return LoginResult{}, err
	}
	if locked {
		return LoginResult{}, ErrAccountLocked
	}
	userID, err := s.oidcUser(ctx, o.cfg.Name, issuer, subject, email, claims.Name, policy)
	if err != nil {
		return LoginResult{}, err
	}
	u, err := scanUser(s.pool.QueryRow(ctx, `SELECT `+userCols+` FROM users WHERE id = $1`, userID))
	if err != nil {
		return LoginResult{}, err
	}

	plaintext, err := randomHex()
	if err != nil {
		return LoginResult{}, err
	}
	tokenHash := HashToken(plaintext)
	type outcome struct {
		expiresAt    time.Time
		secondFactor string
	}
	out, err := db.InTx(ctx, s.pool, func(tx pgx.Tx) (outcome, error) {
		state, secondFactor, err := s.secondFactorState(ctx, tx, u)
		if err != nil {
			return outcome{}, err
		}
		// Setting up two-step verification asks for the account password,
		// which a provider-only account does not have.
		if secondFactor == SecondFactorEnrollment {
			return outcome{}, &OIDCRefusal{Reason: OIDCRefusedTwoFactorSetup}
		}
		expiresAt, err := insertLoginSession(ctx, tx, u.ID, signInProof{}, tokenHash, meta, state)
		if errors.Is(err, ErrInvalidCredentials) {
			return outcome{}, &OIDCRefusal{Reason: OIDCRefusedAccountUnusable}
		}
		if err != nil {
			return outcome{}, err
		}
		if state == "verified" {
			if err := recordLogin(ctx, tx, &u.ID, u.Email, true, "oidc", meta); err != nil {
				return outcome{}, err
			}
		}
		return outcome{expiresAt: expiresAt, secondFactor: secondFactor}, nil
	})
	if err != nil {
		return LoginResult{}, err
	}
	return LoginResult{SessionToken: plaintext, User: u, ExpiresAt: out.expiresAt, SecondFactor: out.secondFactor}, nil
}

// oidcUser finds the account a provider identity signs in to. A known
// identity signs in to its account. Otherwise an account with the same email
// is linked only when the policy trusts the provider's verified emails, since
// a provider that does not own the mailbox could otherwise take the account
// over. Without an account, one is created unless the policy is invite-only.
func (s *Store) oidcUser(ctx context.Context, provider, issuer, subject, email, name string, policy OIDCPolicy) (uuid.UUID, error) {
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) (uuid.UUID, error) {
		var userID uuid.UUID
		err := tx.QueryRow(ctx, `UPDATE user_identities SET email = $3, last_sign_in_at = now()
			WHERE issuer = $1 AND subject = $2 RETURNING user_id`, issuer, subject, email).Scan(&userID)
		if err == nil {
			return userID, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return uuid.Nil, err
		}
		err = tx.QueryRow(ctx, `SELECT id FROM users WHERE email = $1`, email).Scan(&userID)
		switch {
		case err == nil:
			if !policy.LinkVerifiedEmail {
				return uuid.Nil, &OIDCRefusal{Reason: OIDCRefusedNotLinked}
			}
			if _, err := tx.Exec(ctx, `UPDATE users SET email_managed_by = $2, updated_at = now() WHERE id = $1`,
				userID, provider); err != nil {
				return uuid.Nil, err
			}
		case errors.Is(err, pgx.ErrNoRows):
			if policy.InviteOnly {
				return uuid.Nil, &OIDCRefusal{Reason: OIDCRefusedNotInvited}
			}
			name = oidcDisplayName(name, email)
			if err := validateUserInput(email, name, policy.DefaultRole); err != nil {
				return uuid.Nil, &OIDCRefusal{Reason: OIDCRefusedAccountUnusable}
			}
			userID = uuid.New()
			if _, err := tx.Exec(ctx, `INSERT INTO users (id, email, name, role, email_managed_by)
				VALUES ($1, $2, $3, $4, $5)`, userID, email, name, string(policy.DefaultRole), provider); err != nil {
				return uuid.Nil, mapErr(err)
			}
		default:
			return uuid.Nil, err
		}
		_, err = tx.Exec(ctx, `INSERT INTO user_identities (id, user_id, issuer, subject, email)
			VALUES ($1, $2, $3, $4, $5)`, uuid.New(), userID, issuer, subject, email)
		return userID, mapErr(err)
	})
}

func oidcDisplayName(name, email string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		name, _, _ = strings.Cut(email, "@")
	}
	if utf8.RuneCountInString(name) > 200 {
		name = string([]rune(name)[:200])
	}
	return name
}
