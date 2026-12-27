package auth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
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

	"gocms/api/internal/config"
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

	googleIssuer     = "https://accounts.google.com"
	googleIssuerHost = "accounts.google.com"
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

// OIDCMainProviderKey is the key of the provider OIDC_ISSUER_URL configures.
const OIDCMainProviderKey = "main"

const (
	OIDCRefusedUnverifiedEmail = "email_unverified"
	OIDCRefusedDomain          = "domain_not_allowed"
	OIDCRefusedNotInvited      = "not_invited"
	OIDCRefusedNotLinked       = "not_linked"
	OIDCRefusedTwoFactorSetup  = "two_factor_setup_required"
	OIDCRefusedAccountUnusable = "account_unavailable"
	// OIDCRefusedAlreadyConnected means the provider account belongs to another
	// user. The reason never names that user.
	OIDCRefusedAlreadyConnected = "already_connected"
	// OIDCRefusedProviderConnected means the user already has an account of this
	// provider.
	OIDCRefusedProviderConnected = "provider_already_connected"
	// OIDCRefusedConnectSession means the browser session that started the
	// connect is no longer the valid, current session of the same user.
	OIDCRefusedConnectSession = "connect_session_invalid"
	// OIDCRefusedInviteEmail means the provider's verified email is not the
	// email the invite was sent to.
	OIDCRefusedInviteEmail = "invite_email_mismatch"
	// OIDCRefusedInviteClosed means the invite was used, revoked or expired
	// while the sign-in was at the provider.
	OIDCRefusedInviteClosed = "invite_unavailable"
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
	// OmitSelectAccount leaves prompt=select_account out of connect requests, for
	// a provider that refuses the value. The negative form keeps the zero value
	// the default.
	OmitSelectAccount bool
	// HTTPClient makes the discovery, key and token requests. Nil uses a
	// client with a 10 second timeout. Its CheckRedirect still decides on
	// redirects, except those checkOIDCRedirect refuses.
	HTTPClient *http.Client
}

type oidcSignIn struct {
	key     string
	cfg     OIDCConfig
	origins []string
	sealer  *Sealer
	github  *githubSignIn

	// Discovery runs on first use rather than at startup, so a provider
	// outage does not stop the API from starting; a failure is retried on
	// the next sign-in.
	mu       sync.Mutex
	provider *oidc.Provider
}

// OIDCProviderConfig configures one further provider. Key names it in
// OIDC_PROVIDERS and in its callback path.
type OIDCProviderConfig struct {
	Key    string
	Config OIDCConfig
}

// ConfigureOIDC turns on sign-in with an OpenID Connect provider. The state
// sealing key is derived from the client secret, so rotating the secret only
// fails sign-ins started before the rotation.
func (s *Store) ConfigureOIDC(cfg OIDCConfig) error {
	return s.ConfigureOIDCProviders(cfg, nil)
}

// ConfigureOIDCProviders turns on the main provider and the further providers
// in order. A further provider's key has lower-case letters, digits and
// hyphens; there are at most five, and no two providers share an issuer.
func (s *Store) ConfigureOIDCProviders(cfg OIDCConfig, providers []OIDCProviderConfig) error {
	main, err := configureOIDCProvider(OIDCMainProviderKey, cfg)
	if err != nil {
		return err
	}
	if len(providers) > 5 {
		return errors.New("oidc: at most 5 further providers")
	}
	further := make(map[string]*oidcSignIn, len(providers))
	order := make([]string, 0, len(providers))
	for _, provider := range providers {
		key := provider.Key
		if !validOIDCProviderKey(key) {
			return fmt.Errorf("oidc: provider key %q must have 1 to 30 lower-case letters, digits and hyphens", key)
		}
		if key == OIDCMainProviderKey {
			return fmt.Errorf("oidc: provider key %q is reserved", key)
		}
		if key == GitHubProviderKey {
			if github := s.oidcFurther[GitHubProviderKey]; github != nil && github.isGitHub() {
				return errors.New(`oidc: provider key "github" is used by GitHub sign-in; rename the OIDC_PROVIDERS key`)
			}
		}
		if further[key] != nil {
			return fmt.Errorf("oidc: provider key %q is configured twice", key)
		}
		o, err := configureOIDCProvider(key, provider.Config)
		if err != nil {
			return err
		}
		if config.OIDCSameIssuer(o.cfg.IssuerURL, main.cfg.IssuerURL) {
			return fmt.Errorf("oidc: provider key %q uses the main provider's issuer", key)
		}
		for _, other := range further {
			if config.OIDCSameIssuer(o.cfg.IssuerURL, other.cfg.IssuerURL) {
				return fmt.Errorf("oidc: provider key %q uses another provider's issuer", key)
			}
		}
		further[key] = o
		order = append(order, key)
	}
	if github := s.oidcFurther[GitHubProviderKey]; github != nil && github.isGitHub() {
		if config.OIDCSameIssuer(main.cfg.IssuerURL, githubIssuer) {
			return errors.New("oidc: the main provider uses GitHub's issuer")
		}
		for key, other := range further {
			if config.OIDCSameIssuer(other.cfg.IssuerURL, githubIssuer) {
				return fmt.Errorf("oidc: provider key %q uses GitHub's issuer", key)
			}
		}
		further[GitHubProviderKey] = github
		order = append(order, GitHubProviderKey)
	}
	s.oidc = main
	s.oidcFurther = further
	s.oidcOrder = order
	return nil
}

func configureOIDCProvider(key string, cfg OIDCConfig) (*oidcSignIn, error) {
	if cfg.Name == "" || cfg.IssuerURL == "" || cfg.ClientID == "" || cfg.ClientSecret == "" || cfg.CallbackURL == "" || cfg.AdminURL == "" {
		return nil, errors.New("oidc: name, issuer, client id, client secret, callback URL and admin URL are required")
	}
	admin, err := url.Parse(cfg.AdminURL)
	if err != nil || (admin.Scheme != "http" && admin.Scheme != "https") || admin.Host == "" {
		return nil, errors.New("oidc: admin URL must be an absolute http(s) URL")
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{Timeout: oidcHTTPTimeout}
	}
	issuer, err := url.Parse(cfg.IssuerURL)
	if err != nil {
		return nil, fmt.Errorf("oidc: issuer URL: %w", err)
	}
	client := *cfg.HTTPClient
	client.CheckRedirect = checkOIDCRedirect(issuer, client.CheckRedirect)
	cfg.HTTPClient = &client
	cfg.AdminURL = strings.TrimSuffix(cfg.AdminURL, "/")
	sealKey := sha256.Sum256([]byte("sill/oidc-state/v1\x00" + cfg.ClientSecret))
	sealer, err := NewSealer(sealKey[:])
	if err != nil {
		return nil, err
	}
	origins := []string{admin.Scheme + "://" + admin.Host}
	for _, o := range cfg.ReturnOrigins {
		origins = append(origins, strings.TrimSuffix(o, "/"))
	}
	return &oidcSignIn{key: key, cfg: cfg, origins: origins, sealer: sealer}, nil
}

func validOIDCProviderKey(key string) bool {
	if len(key) < 1 || len(key) > 30 {
		return false
	}
	for _, r := range key {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' {
			continue
		}
		return false
	}
	return true
}

func (s *Store) oidcProvider(key string) *oidcSignIn {
	if key == "" || key == OIDCMainProviderKey {
		return s.oidc
	}
	return s.oidcFurther[key]
}

// OIDCProviderInfo names one configured provider without exposing its issuer.
type OIDCProviderInfo struct {
	Key  string `json:"key"`
	Name string `json:"name"`
}

// OIDCProviders lists the main provider first and the other providers in
// the order they are configured.
func (s *Store) OIDCProviders() []OIDCProviderInfo {
	providers := []OIDCProviderInfo{}
	if s.oidc != nil {
		providers = append(providers, OIDCProviderInfo{Key: OIDCMainProviderKey, Name: s.oidc.cfg.Name})
	}
	for _, key := range s.oidcOrder {
		providers = append(providers, OIDCProviderInfo{Key: key, Name: s.oidcFurther[key].cfg.Name})
	}
	return providers
}

// OIDCProvider looks up one configured provider by key.
func (s *Store) OIDCProvider(key string) (OIDCProviderInfo, bool) {
	o := s.oidcProvider(key)
	if o == nil {
		return OIDCProviderInfo{}, false
	}
	return OIDCProviderInfo{Key: o.key, Name: o.cfg.Name}, true
}

// OIDCProviderName returns the main provider's name, or "" when no main
// provider is configured.
func (s *Store) OIDCProviderName() string {
	if s.oidc == nil {
		return ""
	}
	return s.oidc.cfg.Name
}

// OIDCLoginURL returns the admin's sign-in page, where callback failures are
// sent with a reason. It is "" when single sign-on is off.
func (s *Store) OIDCLoginURL() string {
	adminURL := s.oidcAdminURL()
	if adminURL == "" {
		return ""
	}
	return adminURL + "/login"
}

// oidcAdminURL is the admin address every configured provider shares. It does
// not depend on a main provider, so a GitHub-only configuration works.
func (s *Store) oidcAdminURL() string {
	if s.oidc != nil {
		return s.oidc.cfg.AdminURL
	}
	for _, key := range s.oidcOrder {
		return s.oidcFurther[key].cfg.AdminURL
	}
	return ""
}

// discover does not hold mu across the discovery request, so a slow provider
// does not queue every sign-in behind it; concurrent first calls may each
// fetch, and the first to finish is kept.
func (o *oidcSignIn) discover(ctx context.Context) (*oidc.Provider, error) {
	o.mu.Lock()
	p := o.provider
	o.mu.Unlock()
	if p != nil {
		return p, nil
	}
	p, err := oidc.NewProvider(oidc.ClientContext(ctx, o.cfg.HTTPClient), o.cfg.IssuerURL)
	if err != nil {
		return nil, fmt.Errorf("oidc discovery: %w", err)
	}
	if err := checkOIDCEndpoints(o.cfg.IssuerURL, p); err != nil {
		return nil, fmt.Errorf("oidc discovery: %w", err)
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.provider == nil {
		o.provider = p
	}
	return o.provider, nil
}

// checkOIDCAddress refuses an address the provider names without https, except
// on loopback: the client secret, the codes and the signing keys travel over
// them. It also refuses one on this machine unless the issuer is there too, so a
// provider elsewhere cannot send them to another service on the server.
func checkOIDCAddress(issuer, u *url.URL) error {
	if u.Host == "" || !config.SecureTransport(u) {
		return errors.New("must be an https address")
	}
	if config.ThisMachine(u.Hostname()) && !config.ThisMachine(issuer.Hostname()) {
		return errors.New("must not be on this machine, because the issuer is not")
	}
	return nil
}

// checkOIDCRedirect refuses a provider redirect to an address checkOIDCAddress
// refuses, and leaves the rest to next. A nil next follows as many redirects as
// net/http does by default.
func checkOIDCRedirect(issuer *url.URL, next func(*http.Request, []*http.Request) error) func(*http.Request, []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		if err := checkOIDCAddress(issuer, req.URL); err != nil {
			return fmt.Errorf("the address the provider redirects to %w", err)
		}
		if next != nil {
			return next(req, via)
		}
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		return nil
	}
}

// checkOIDCEndpoints refuses a provider whose discovery document names an
// address checkOIDCAddress refuses.
func checkOIDCEndpoints(issuerURL string, p *oidc.Provider) error {
	issuer, err := url.Parse(issuerURL)
	if err != nil {
		return err
	}
	var doc struct {
		JWKSURL string `json:"jwks_uri"`
	}
	if err := p.Claims(&doc); err != nil {
		return err
	}
	for _, endpoint := range []struct{ name, address string }{
		{"authorization_endpoint", p.Endpoint().AuthURL},
		{"token_endpoint", p.Endpoint().TokenURL},
		{"jwks_uri", doc.JWKSURL},
	} {
		u, err := url.Parse(endpoint.address)
		if err != nil {
			return fmt.Errorf("%s must be an https address", endpoint.name)
		}
		if err := checkOIDCAddress(issuer, u); err != nil {
			return fmt.Errorf("%s %w", endpoint.name, err)
		}
	}
	return nil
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

// OIDCTwoFactorURL returns the sign-in page that asks for the second step after a
// provider sign-in: a passkey when that is the method, otherwise a code, and
// two_factor_app when no recovery code can stand in for it. When returnTo is a page
// in the admin it rides along as ?redirect=, so the code step returns the editor
// there; a target on another allowed origin is dropped, because the admin only
// navigates within itself. It is "" when single sign-on is off.
func (s *Store) OIDCTwoFactorURL(returnTo string, step LoginResult) string {
	login := s.OIDCLoginURL()
	if login == "" {
		return ""
	}
	q := url.Values{"sso": {"two_factor"}}
	switch {
	case step.SecondFactorMethod == SecondStepPasskey:
		q.Set("sso", "two_factor_passkey")
	case !step.CanUseRecoveryCode:
		q.Set("sso", "two_factor_app")
	}
	if path, ok := strings.CutPrefix(returnTo, s.oidcAdminURL()); ok && strings.HasPrefix(path, "/") && !strings.HasPrefix(path, "//") && path != "/" {
		q.Set("redirect", path)
	}
	return login + "?" + q.Encode()
}

// OIDCStart is a started sign-in: send the browser to URL and keep Binding in
// the OIDCBindingCookieName cookie until the callback.
type OIDCStart struct {
	URL     string
	Binding string
}

// StartOIDCSignIn records a single-use sign-in state and returns the
// provider's authorization URL, with PKCE and, at an OpenID Connect
// provider, a nonce. returnTo is where the
// browser goes after signing in; an unsafe target is a ValidationError.
// keepSignedIn is LoginMetadata.KeepSignedIn for the session the callback starts.
func (s *Store) StartOIDCSignIn(ctx context.Context, returnTo string, keepSignedIn bool) (OIDCStart, error) {
	return s.StartOIDCSignInForProvider(ctx, OIDCMainProviderKey, returnTo, keepSignedIn)
}

// StartOIDCSignInForProvider is StartOIDCSignIn for the provider key names.
// An unknown key is ErrOIDCDisabled, as single sign-on with it is not on.
func (s *Store) StartOIDCSignInForProvider(ctx context.Context, providerKey, returnTo string, keepSignedIn bool) (OIDCStart, error) {
	o := s.oidcProvider(providerKey)
	if o == nil {
		return OIDCStart{}, ErrOIDCDisabled
	}
	target, ok := o.returnURL(returnTo)
	if !ok {
		return OIDCStart{}, ValidationError{Msg: "redirect must be a path on this site or an allowed origin", Field: "redirect"}
	}
	return s.startOIDC(ctx, o, target, keepSignedIn, nil, nil, nil, nil)
}

// StartOIDCInviteSignIn starts a sign-in that accepts the pending invite
// token belongs to. The state row keeps the invite's id, never the token.
// It returns the errors of LookupInvite and ErrOIDCDisabled.
func (s *Store) StartOIDCInviteSignIn(ctx context.Context, token string) (OIDCStart, error) {
	o := s.oidc
	if o == nil {
		return OIDCStart{}, ErrOIDCDisabled
	}
	id, d, err := s.lookupInvite(ctx, token)
	if err != nil {
		return OIDCStart{}, err
	}
	if d.State != InvitePending {
		return OIDCStart{}, InviteGoneError{State: d.State}
	}
	hash := HashToken(token)
	return s.startOIDC(ctx, o, o.cfg.AdminURL+"/", false, &id, hash[:], nil, nil)
}

// startOIDC saves a sign-in state. An invite sign-in also binds the state to
// the invite's token hash, sealed with the verifier, so a link an
// administrator replaced mid-sign-in cannot accept the replacement.
func (s *Store) startOIDC(ctx context.Context, o *oidcSignIn, target string, keepSignedIn bool, inviteID *uuid.UUID, inviteHash []byte, connectUserID, connectSessionID *uuid.UUID) (OIDCStart, error) {
	var p *oidc.Provider
	var err error
	if !o.isGitHub() {
		p, err = o.discover(ctx)
		if err != nil {
			return OIDCStart{}, err
		}
	}
	selectAccount := false
	if connectUserID != nil && o.isGitHub() {
		selectAccount = true
	} else if connectUserID != nil && !o.cfg.OmitSelectAccount {
		selectAccount, err = selectAccountAllowed(p)
		if err != nil {
			return OIDCStart{}, fmt.Errorf("oidc discovery: %w", err)
		}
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
	sealed, err := o.sealer.Seal(verifier+" "+nonce+" "+hex.EncodeToString(inviteHash), stateHash)
	if err != nil {
		return OIDCStart{}, err
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// The policy row is locked before any state row, as in PutSessionPolicy.
		if _, err := tx.Exec(ctx, `INSERT INTO oidc_sign_in_states (state_hash, binding_hash, sealed, redirect_to, expires_at, invite_id, keep_signed_in_offs, connect_user_id, connect_session_id, provider_key)
			SELECT $1, $2, $3, $4, now() + make_interval(secs => $5), $6,
				CASE WHEN $7 AND p.allow_keep_signed_in THEN p.keep_signed_in_offs END, $8, $9, $10
			FROM session_policy p FOR SHARE`,
			stateHash[:], bindingHash[:], sealed, target, OIDCStateLifetime.Seconds(), inviteID, keepSignedIn, connectUserID, connectSessionID, o.key); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM oidc_sign_in_states WHERE expires_at <= now()`)
		return err
	})
	if err != nil {
		return OIDCStart{}, fmt.Errorf("save oidc state: %w", err)
	}
	var authURL string
	if o.isGitHub() {
		authURL = o.githubAuthorizeURL(state, verifier, selectAccount)
	} else {
		options := []oauth2.AuthCodeOption{oauth2.S256ChallengeOption(verifier), oidc.Nonce(nonce)}
		if selectAccount {
			options = append(options, oauth2.SetAuthURLParam("prompt", "select_account"))
		}
		authURL = o.oauth(p).AuthCodeURL(state, options...)
	}
	return OIDCStart{URL: authURL, Binding: binding}, nil
}

// selectAccountAllowed treats absent prompt_values_supported as no refusal;
// only a list without select_account leaves the parameter out.
func selectAccountAllowed(p *oidc.Provider) (bool, error) {
	var doc struct {
		PromptValuesSupported *[]string `json:"prompt_values_supported"`
	}
	if err := p.Claims(&doc); err != nil {
		return false, err
	}
	return doc.PromptValuesSupported == nil || slices.Contains(*doc.PromptValuesSupported, "select_account"), nil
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
	// HostedDomain is Google's hd claim: the Google Workspace organization the
	// account belongs to, absent for a personal account. It is untyped because
	// another provider may send any JSON value under the same name.
	HostedDomain any `json:"hd"`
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

type oidcSpentState struct {
	hash             [32]byte
	sealed           string
	returnTo         string
	inviteID         *uuid.UUID
	keepOffs         *int64
	connectUserID    *uuid.UUID
	connectSessionID *uuid.UUID
	verifier         string
	nonce            string
	inviteHash       []byte
}

// spendOIDCCallback deletes the callback's state once, only for the browser
// that started it.
func (s *Store) spendOIDCCallback(ctx context.Context, providerKey, state, binding string) (oidcSpentState, error) {
	if state == "" || binding == "" {
		return oidcSpentState{}, ErrOIDCState
	}
	out := oidcSpentState{hash: HashToken(state)}
	bindingHash := HashToken(binding)
	var live bool
	err := s.pool.QueryRow(ctx, `DELETE FROM oidc_sign_in_states
		WHERE state_hash = $1 AND binding_hash = $2 AND provider_key = $3
		RETURNING sealed, redirect_to, expires_at > now(), invite_id, keep_signed_in_offs, connect_user_id, connect_session_id`,
		out.hash[:], bindingHash[:], providerKey).
		Scan(&out.sealed, &out.returnTo, &live, &out.inviteID, &out.keepOffs, &out.connectUserID, &out.connectSessionID)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && !live {
		return oidcSpentState{}, ErrOIDCState
	}
	if err != nil {
		return oidcSpentState{}, fmt.Errorf("spend oidc state: %w", err)
	}
	return out, nil
}

// openOIDCCallback opens what the start sealed. States sealed before invite
// sign-in existed have two fields; only an invite sign-in needs the third, the
// token hash.
func openOIDCCallback(o *oidcSignIn, st *oidcSpentState) error {
	opened, err := o.sealer.Open(st.sealed, st.hash)
	if err != nil {
		return ErrOIDCState
	}
	parts := strings.Split(opened, " ")
	if len(parts) != 2 && len(parts) != 3 {
		return ErrOIDCState
	}
	st.verifier, st.nonce = parts[0], parts[1]
	if len(parts) >= 3 {
		st.inviteHash, err = hex.DecodeString(parts[2])
		if err != nil {
			return ErrOIDCState
		}
	}
	if st.inviteID != nil && len(st.inviteHash) == 0 {
		return ErrOIDCState
	}
	return nil
}

func (s *Store) verifyOIDCCode(ctx context.Context, o *oidcSignIn, code, verifier, nonce string) (oidcIdentity, error) {
	if code == "" {
		return oidcIdentity{}, ErrOIDCState
	}
	if o.isGitHub() {
		return o.verifyGitHubCode(ctx, code, verifier)
	}
	p, err := o.discover(ctx)
	if err != nil {
		return oidcIdentity{}, err
	}
	httpCtx := oidc.ClientContext(ctx, o.cfg.HTTPClient)
	tok, err := o.oauth(p).Exchange(httpCtx, code, oauth2.VerifierOption(verifier))
	if err != nil {
		return oidcIdentity{}, fmt.Errorf("%w: code exchange: %w", ErrOIDCToken, err)
	}
	raw, _ := tok.Extra("id_token").(string)
	if raw == "" {
		return oidcIdentity{}, fmt.Errorf("%w: no id_token in the token response", ErrOIDCToken)
	}
	idToken, err := p.Verifier(&oidc.Config{ClientID: o.cfg.ClientID}).Verify(httpCtx, raw)
	if err != nil {
		return oidcIdentity{}, fmt.Errorf("%w: %w", ErrOIDCToken, err)
	}
	// go-oidc does not require sub; an empty one would make every such token
	// the same identity.
	if idToken.Subject == "" {
		return oidcIdentity{}, fmt.Errorf("%w: missing subject", ErrOIDCToken)
	}
	if subtle.ConstantTimeCompare([]byte(idToken.Nonce), []byte(nonce)) != 1 {
		return oidcIdentity{}, fmt.Errorf("%w: nonce mismatch", ErrOIDCToken)
	}
	var claims oidcClaims
	if err := idToken.Claims(&claims); err != nil {
		return oidcIdentity{}, fmt.Errorf("%w: claims: %w", ErrOIDCToken, err)
	}
	return oidcIdentity{issuer: idToken.Issuer, subject: idToken.Subject, email: normalizeEmail(claims.Email), claims: claims}, nil
}

func (s *Store) finishOIDCState(ctx context.Context, providerKey, state, binding, code string) (*oidcSignIn, oidcSpentState, oidcIdentity, error) {
	o := s.oidcProvider(providerKey)
	if o == nil {
		return nil, oidcSpentState{}, oidcIdentity{}, ErrOIDCDisabled
	}
	if code == "" {
		return nil, oidcSpentState{}, oidcIdentity{}, ErrOIDCState
	}
	st, err := s.spendOIDCCallback(ctx, providerKey, state, binding)
	if err != nil {
		return nil, oidcSpentState{}, oidcIdentity{}, err
	}
	if err := openOIDCCallback(o, &st); err != nil {
		return nil, oidcSpentState{}, oidcIdentity{}, err
	}
	id, err := s.verifyOIDCCode(ctx, o, code, st.verifier, st.nonce)
	if err != nil {
		return nil, oidcSpentState{}, oidcIdentity{}, err
	}
	return o, st, id, nil
}

// finishOIDCSignIn starts a session under the same rules as a password sign-in:
// the lockout, two-step verification and session policy all apply.
func (s *Store) finishOIDCSignIn(ctx context.Context, o *oidcSignIn, st oidcSpentState, id oidcIdentity, meta LoginMetadata) (OIDCResult, error) {
	meta.keepOffs = st.keepOffs
	meta.KeepSignedIn = st.keepOffs != nil
	meta.oidcProviderKey = o.key
	meta.oidcProviderName = o.cfg.Name
	meta = cleanLoginMetadata(meta)
	res, err := s.signInWithOIDC(ctx, o, id, st.inviteID, st.inviteHash, meta)
	if refusal, ok := errors.AsType[*OIDCRefusal](err); ok && id.accountName() != "" {
		if err := s.recordLogin(ctx, nil, id.accountName(), false, "oidc", meta); err != nil {
			return OIDCResult{}, err
		}
		return OIDCResult{}, refusal
	}
	if err != nil {
		return OIDCResult{}, err
	}
	return OIDCResult{LoginResult: res, ReturnTo: st.returnTo}, nil
}

// OIDCCallbackResult is the provider callback's one outcome: a sign-in or a
// connected account, never both.
type OIDCCallbackResult struct {
	SignIn  *OIDCResult
	Connect *OIDCConnectResult
}

// FinishOIDCCallback finishes whichever flow state started. currentSessionID
// is the session cookie the browser carries, or uuid.Nil when it carries none.
//
// The state row is spent only when binding matches the browser that started
// the flow, so someone who learns a state value cannot use it up. Errors:
// ErrOIDCDisabled, ErrOIDCState, ErrOIDCToken, *OIDCRefusal and
// ErrAccountLocked.
func (s *Store) FinishOIDCCallback(ctx context.Context, state, binding, code string, currentSessionID uuid.UUID, meta LoginMetadata) (OIDCCallbackResult, error) {
	return s.FinishOIDCCallbackForProvider(ctx, OIDCMainProviderKey, state, binding, code, currentSessionID, meta)
}

// FinishOIDCCallbackForProvider is FinishOIDCCallback for the provider key
// names. A state made for another provider is ErrOIDCState before discovery,
// token exchange or any other provider request.
func (s *Store) FinishOIDCCallbackForProvider(ctx context.Context, providerKey, state, binding, code string, currentSessionID uuid.UUID, meta LoginMetadata) (OIDCCallbackResult, error) {
	o, st, id, err := s.finishOIDCState(ctx, providerKey, state, binding, code)
	if err != nil {
		return OIDCCallbackResult{}, err
	}
	if st.connectUserID == nil {
		res, err := s.finishOIDCSignIn(ctx, o, st, id, meta)
		if err != nil {
			return OIDCCallbackResult{}, err
		}
		return OIDCCallbackResult{SignIn: &res}, nil
	}
	res, err := s.connectOIDCIdentity(ctx, o, id, st.returnTo, *st.connectUserID, *st.connectSessionID, currentSessionID)
	if err != nil {
		return OIDCCallbackResult{}, err
	}
	return OIDCCallbackResult{Connect: &res}, nil
}

// OIDCConnectResult is a completed connect. Changed is false when the same
// provider account was already connected to the same user.
type OIDCConnectResult struct {
	ReturnTo    string
	User        User
	IdentityID  uuid.UUID
	Provider    string
	Email       string
	Username    string
	ConnectedAt time.Time
	Changed     bool
}

// AccountName is the email or username shown for the connected account.
func (r OIDCConnectResult) AccountName() string {
	if r.Email != "" {
		return r.Email
	}
	return r.Username
}

func (s *Store) connectOIDCIdentity(ctx context.Context, o *oidcSignIn, id oidcIdentity, returnTo string, userID, sessionID, currentSessionID uuid.UUID) (OIDCConnectResult, error) {
	if !o.isGitHub() {
		if id.email == "" || !id.claims.emailVerified() {
			return OIDCConnectResult{}, &OIDCRefusal{Reason: OIDCRefusedUnverifiedEmail}
		}
		policy, err := s.GetOIDCPolicy(ctx)
		if err != nil {
			return OIDCConnectResult{}, err
		}
		if !oidcDomainAllowed(policy.AllowedDomains, id) {
			return OIDCConnectResult{}, &OIDCRefusal{Reason: OIDCRefusedDomain}
		}
	}
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) (OIDCConnectResult, error) {
		var active bool
		err := tx.QueryRow(ctx, `SELECT deactivated_at IS NULL FROM users WHERE id = $1 FOR NO KEY UPDATE`, userID).Scan(&active)
		if errors.Is(err, pgx.ErrNoRows) || err == nil && !active {
			return OIDCConnectResult{}, &OIDCRefusal{Reason: OIDCRefusedAccountUnusable}
		}
		if err != nil {
			return OIDCConnectResult{}, err
		}
		u, err := scanUser(tx.QueryRow(ctx, `SELECT `+userCols+` FROM users WHERE id = $1`, userID))
		if err != nil {
			return OIDCConnectResult{}, err
		}
		if sessionID != currentSessionID {
			return OIDCConnectResult{}, &OIDCRefusal{Reason: OIDCRefusedConnectSession}
		}
		sess, _, _, err := scanSessionUser(tx.QueryRow(ctx, `SELECT `+sessionUserCols+`
			FROM admin_sessions s JOIN users u ON u.id = s.user_id CROSS JOIN `+oneSessionPolicy+`
			WHERE s.id = $1 AND s.second_factor_state = 'verified' AND`+s.activeSession("$2")+`
			FOR UPDATE OF s`, sessionID, s.passkeyRP()))
		if errors.Is(err, pgx.ErrNoRows) || err == nil && (sess.UserID != userID || sess.impersonationID != nil) {
			return OIDCConnectResult{}, &OIDCRefusal{Reason: OIDCRefusedConnectSession}
		}
		if err != nil {
			return OIDCConnectResult{}, err
		}

		issuers := id.issuers()
		var identityID, owner uuid.UUID
		var storedEmail, storedUsername string
		var connectedAt time.Time
		err = tx.QueryRow(ctx, `SELECT id, user_id, created_at, email, username FROM user_identities
			WHERE issuer = ANY($1) AND subject = $2 ORDER BY issuer <> $3 LIMIT 1 FOR UPDATE`, issuers, id.subject, id.issuer).
			Scan(&identityID, &owner, &connectedAt, &storedEmail, &storedUsername)
		switch {
		case err == nil && owner != userID:
			return OIDCConnectResult{}, &OIDCRefusal{Reason: OIDCRefusedAlreadyConnected}
		case err == nil:
			// A repeated connect changes nothing at an OpenID Connect provider;
			// GitHub's stored username follows a rename of the same numeric account id.
			if o.isGitHub() {
				if _, err := tx.Exec(ctx, `UPDATE user_identities SET username = $2 WHERE id = $1`, identityID, id.username); err != nil {
					return OIDCConnectResult{}, err
				}
				storedUsername = id.username
			}
			return OIDCConnectResult{ReturnTo: returnTo, User: u, IdentityID: identityID, Provider: o.cfg.Name, Email: storedEmail, Username: storedUsername, ConnectedAt: connectedAt}, nil
		case !errors.Is(err, pgx.ErrNoRows):
			return OIDCConnectResult{}, err
		}
		var hasProvider bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM user_identities WHERE user_id = $1 AND issuer = ANY($2))`, userID, issuers).Scan(&hasProvider); err != nil {
			return OIDCConnectResult{}, err
		}
		if hasProvider {
			return OIDCConnectResult{}, &OIDCRefusal{Reason: OIDCRefusedProviderConnected}
		}
		identityID, err = db.NewID()
		if err != nil {
			return OIDCConnectResult{}, err
		}
		err = tx.QueryRow(ctx, `INSERT INTO user_identities (id, user_id, issuer, subject, email, username)
			VALUES ($1, $2, $3, $4, $5, $6) RETURNING created_at`, identityID, userID, issuers[0], id.subject, id.email, id.username).Scan(&connectedAt)
		if db.IsUniqueViolation(err) {
			return OIDCConnectResult{}, &OIDCRefusal{Reason: OIDCRefusedAlreadyConnected}
		}
		if err != nil {
			return OIDCConnectResult{}, err
		}
		if s.emailJobs != nil {
			if _, err := s.emailJobs.InsertTx(ctx, tx, OIDCConnectedMailArgs{UserID: userID, Provider: o.cfg.Name, Email: id.accountName()}, nil); err != nil {
				return OIDCConnectResult{}, err
			}
		}
		return OIDCConnectResult{ReturnTo: returnTo, User: u, IdentityID: identityID, Provider: o.cfg.Name, Email: id.email, Username: id.username, ConnectedAt: connectedAt, Changed: true}, nil
	})
}

// oidcIdentity is the account a verified provider answer names.
type oidcIdentity struct {
	issuer, subject, email, username string
	claims                           oidcClaims
	github                           bool
}

// accountName is the identifier a screen may show for the provider account.
func (id oidcIdentity) accountName() string {
	if id.email != "" {
		return id.email
	}
	return id.username
}

// issuers lists every spelling id's account may be stored under, the one new
// rows use first. Google's tokens may name it with or without the scheme.
func (id oidcIdentity) issuers() []string {
	return oidcIssuerSpellings(id.issuer)
}

// managesEmail reports whether the provider manages id's address now. Google
// verifies a personal account's work address once and keeps vouching for it
// after the person leaves, so outside Gmail an address counts only with the
// hosted domain claim. The claim need not equal the email's domain, because an
// organization can own several. Any other provider is taken at its word.
// https://developers.google.com/identity/gsi/web/guides/verify-google-id-token
func (id oidcIdentity) managesEmail() bool {
	if id.issuers()[0] != googleIssuer {
		return true
	}
	_, domain, _ := strings.Cut(id.email, "@")
	hosted, _ := id.claims.HostedDomain.(string)
	return domain == "gmail.com" || domain == "googlemail.com" || hosted != ""
}

// oidcDomainAllowed reports whether the domain rule admits id.
func oidcDomainAllowed(allowed []string, id oidcIdentity) bool {
	if len(allowed) == 0 {
		return true
	}
	_, domain, _ := strings.Cut(id.email, "@")
	return slices.Contains(allowed, domain) && id.managesEmail()
}

// signInWithOIDC signs id in. With an inviteID the sign-in accepts that
// invite instead of finding an account under the policy.
func (s *Store) signInWithOIDC(ctx context.Context, o *oidcSignIn, id oidcIdentity, inviteID *uuid.UUID, inviteHash []byte, meta LoginMetadata) (LoginResult, error) {
	if inviteID != nil && o.key != OIDCMainProviderKey {
		return LoginResult{}, &OIDCRefusal{Reason: OIDCRefusedNotLinked}
	}
	var policy OIDCPolicy
	if !o.isGitHub() {
		if id.email == "" || !id.claims.emailVerified() {
			return LoginResult{}, &OIDCRefusal{Reason: OIDCRefusedUnverifiedEmail}
		}
		var err error
		policy, err = s.GetOIDCPolicy(ctx)
		if err != nil {
			return LoginResult{}, err
		}
		if !oidcDomainAllowed(policy.AllowedDomains, id) {
			return LoginResult{}, &OIDCRefusal{Reason: OIDCRefusedDomain}
		}
		locked, err := lockedOut(ctx, s.pool, id.email, meta.ClientKey)
		if err != nil {
			return LoginResult{}, err
		}
		if locked {
			return LoginResult{}, ErrAccountLocked
		}
	}

	plaintext, err := randomHex()
	if err != nil {
		return LoginResult{}, err
	}
	tokenHash := HashToken(plaintext)
	// Finding, linking or creating the account shares the session's
	// transaction, so a refusal below leaves no account, identity or
	// email_managed_by change behind.
	res, err := db.InTx(ctx, s.pool, func(tx pgx.Tx) (LoginResult, error) {
		var userID uuid.UUID
		var err error
		if inviteID != nil {
			userID, err = oidcInviteUser(ctx, tx, o.cfg.Name, id, *inviteID, inviteHash)
		} else {
			userID, err = oidcUser(ctx, tx, o.cfg.Name, id, policy, o.key != OIDCMainProviderKey)
		}
		if err != nil {
			return LoginResult{}, err
		}
		u, err := scanUser(tx.QueryRow(ctx, `SELECT `+userCols+` FROM users WHERE id = $1`, userID))
		if err != nil {
			return LoginResult{}, err
		}
		// Password failures are recorded under the account's email, which
		// differs from the provider's once the provider email changes. GitHub
		// gives no email, so this is its only lockout check.
		if u.Email != id.email {
			locked, err := lockedOut(ctx, tx, u.Email, meta.ClientKey)
			if err != nil {
				return LoginResult{}, err
			}
			if locked {
				return LoginResult{}, ErrAccountLocked
			}
		}
		step, err := s.secondFactorState(ctx, tx, u.ID, "oidc")
		if err != nil {
			return LoginResult{}, err
		}
		meta.secondStepBy = step.by
		// Setting up two-step verification asks for the account password,
		// which a provider-only account does not have.
		if step.needs == SecondFactorEnrollment {
			return LoginResult{}, &OIDCRefusal{Reason: OIDCRefusedTwoFactorSetup}
		}
		expiresAt, err := s.insertLoginSession(ctx, tx, u.ID, signInProof{}, tokenHash, "oidc", meta, step.state)
		if errors.Is(err, ErrInvalidCredentials) {
			return LoginResult{}, &OIDCRefusal{Reason: OIDCRefusedAccountUnusable}
		}
		if err != nil {
			return LoginResult{}, err
		}
		if step.state == "verified" {
			if err := s.recordLoginTx(ctx, tx, &u.ID, u.Email, true, "oidc", meta); err != nil {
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

// oidcUser finds the account a provider identity signs in to, and refuses a
// deactivated one. A known identity signs in to its account. Otherwise an
// account with the same email is linked only when the policy trusts the
// provider's verified emails and the provider manages this one, since a
// provider that does not own the mailbox could otherwise take the account over.
// An administrator's account is never linked by email, whatever the policy.
// Without an account, one is created unless the policy is invite-only.
//
// The user's row is locked before the identity row is touched, the order
// revokeSignIns uses, so the two cannot deadlock.
func oidcUser(ctx context.Context, tx pgx.Tx, provider string, id oidcIdentity, policy OIDCPolicy, connectedOnly bool) (uuid.UUID, error) {
	email := id.email
	issuers := id.issuers()
	var linkID, userID uuid.UUID
	// Both Google spellings can be linked, to different accounts, so the one
	// the token is spelled with wins.
	err := tx.QueryRow(ctx, `SELECT id, user_id FROM user_identities WHERE issuer = ANY($1) AND subject = $2
		ORDER BY issuer <> $3 LIMIT 1`, issuers, id.subject, id.issuer).Scan(&linkID, &userID)
	if err == nil {
		var active bool
		if err := tx.QueryRow(ctx, `SELECT deactivated_at IS NULL FROM users WHERE id = $1 FOR SHARE`, userID).Scan(&active); err != nil {
			return uuid.Nil, err
		}
		if !active {
			return uuid.Nil, &OIDCRefusal{Reason: OIDCRefusedAccountUnusable}
		}
		// A password change or reset may have removed the identity while
		// this transaction waited for the row lock.
		tag, err := tx.Exec(ctx, `UPDATE user_identities SET email = $2, username = $3, last_sign_in_at = now()
			WHERE id = $1`, linkID, id.email, id.username)
		if err != nil {
			return uuid.Nil, err
		}
		if tag.RowsAffected() == 0 {
			return uuid.Nil, &OIDCRefusal{Reason: OIDCRefusedNotLinked}
		}
		return userID, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, err
	}
	if connectedOnly {
		return uuid.Nil, &OIDCRefusal{Reason: OIDCRefusedNotLinked}
	}
	err = tx.QueryRow(ctx, `SELECT id FROM users WHERE email = $1`, email).Scan(&userID)
	switch {
	case err == nil:
		if !policy.LinkVerifiedEmail || !id.managesEmail() {
			return uuid.Nil, &OIDCRefusal{Reason: OIDCRefusedNotLinked}
		}
		var active bool
		var role string
		err := tx.QueryRow(ctx, `UPDATE users SET email_managed_by = $2, updated_at = now() WHERE id = $1
			RETURNING deactivated_at IS NULL, role`, userID, provider).Scan(&active, &role)
		if errors.Is(err, pgx.ErrNoRows) || err == nil && !active {
			return uuid.Nil, &OIDCRefusal{Reason: OIDCRefusedAccountUnusable}
		}
		if err != nil {
			return uuid.Nil, err
		}
		if Role(role) == RoleAdministrator {
			return uuid.Nil, &OIDCRefusal{Reason: OIDCRefusedNotLinked}
		}
		// The account linked below takes the email over.
		if _, err := tx.Exec(ctx, `UPDATE user_identities SET manages_email = false WHERE user_id = $1 AND manages_email`, userID); err != nil {
			return uuid.Nil, err
		}
	case errors.Is(err, pgx.ErrNoRows):
		if policy.InviteOnly {
			return uuid.Nil, &OIDCRefusal{Reason: OIDCRefusedNotInvited}
		}
		name := oidcDisplayName(id.claims.Name, email)
		if err := validateUserInput(email, name); err != nil {
			return uuid.Nil, &OIDCRefusal{Reason: OIDCRefusedAccountUnusable}
		}
		if userID, err = db.NewID(); err != nil {
			return uuid.Nil, err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO users (id, email, name, role, email_managed_by)
			VALUES ($1, $2, $3, $4, $5)`, userID, email, name, string(policy.DefaultRole), provider); err != nil {
			return uuid.Nil, mapErr(err)
		}
	default:
		return uuid.Nil, err
	}
	identityID, err := db.NewID()
	if err != nil {
		return uuid.Nil, err
	}
	_, err = tx.Exec(ctx, `INSERT INTO user_identities (id, user_id, issuer, subject, email, username, manages_email)
		VALUES ($1, $2, $3, $4, $5, $6, true)`, identityID, userID, issuers[0], id.subject, email, id.username)
	return userID, mapErr(err)
}

// oidcInviteUser accepts a pending invite with a provider identity whose
// verified email is the invite's: it creates the account with the invite's
// role and Can publish, links the identity and marks the invite used. The
// invite is what an invite-only policy asks for, so the policy does not apply.
func oidcInviteUser(ctx context.Context, tx pgx.Tx, provider string, id oidcIdentity, inviteID uuid.UUID, inviteHash []byte) (uuid.UUID, error) {
	var email, role, state string
	var canPublish bool
	var stored []byte
	err := tx.QueryRow(ctx, `SELECT i.email, COALESCE(i.role, ''), i.can_publish, i.token_hash, `+inviteStatusSQL+`
		FROM user_invites i WHERE i.id = $1 FOR UPDATE`, inviteID).Scan(&email, &role, &canPublish, &stored, &state)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, &OIDCRefusal{Reason: OIDCRefusedInviteClosed}
	}
	if err != nil {
		return uuid.Nil, err
	}
	// A replaced link (new link, or a mail retry that rotated the token) has a
	// different hash than the one this sign-in started with.
	if state != InvitePending || constantTimeCompare(stored, inviteHash) != 1 {
		return uuid.Nil, &OIDCRefusal{Reason: OIDCRefusedInviteClosed}
	}
	if email != id.email {
		return uuid.Nil, &OIDCRefusal{Reason: OIDCRefusedInviteEmail}
	}
	// An identity already linked to an account, or an account that took the
	// email since the invite was sent, means the invitee already has a way in.
	var linked bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM user_identities WHERE issuer = ANY($1) AND subject = $2)`,
		id.issuers(), id.subject).Scan(&linked); err != nil {
		return uuid.Nil, err
	}
	if linked {
		return uuid.Nil, &OIDCRefusal{Reason: OIDCRefusedAccountUnusable}
	}
	name := oidcDisplayName(id.claims.Name, email)
	if err := validateUserInput(email, name); err != nil {
		return uuid.Nil, &OIDCRefusal{Reason: OIDCRefusedAccountUnusable}
	}
	userID, err := db.NewID()
	if err != nil {
		return uuid.Nil, err
	}
	_, err = tx.Exec(ctx, `INSERT INTO users (id, email, name, role, can_publish, email_managed_by)
		VALUES ($1, $2, $3, $4, $5, $6)`, userID, email, name, role, canPublish, provider)
	if db.IsUniqueViolation(err) {
		return uuid.Nil, &OIDCRefusal{Reason: OIDCRefusedAccountUnusable}
	}
	if err != nil {
		return uuid.Nil, err
	}
	if _, err := tx.Exec(ctx, `UPDATE user_invites SET used_at = now(), used_by = $2 WHERE id = $1`, inviteID, userID); err != nil {
		return uuid.Nil, err
	}
	identityID, err := db.NewID()
	if err != nil {
		return uuid.Nil, err
	}
	_, err = tx.Exec(ctx, `INSERT INTO user_identities (id, user_id, issuer, subject, email, username, manages_email)
		VALUES ($1, $2, $3, $4, $5, $6, true)`, identityID, userID, id.issuers()[0], id.subject, email, id.username)
	return userID, mapErr(err)
}

// oidcDisplayName falls back to the email's local part and cuts the name to
// the 200 bytes validateUserInput allows, on a character boundary.
func oidcDisplayName(name, email string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		name, _, _ = strings.Cut(email, "@")
	}
	if len(name) > maxNameBytes {
		cut := maxNameBytes
		for cut > 0 && !utf8.RuneStart(name[cut]) {
			cut--
		}
		name = name[:cut]
	}
	return name
}
