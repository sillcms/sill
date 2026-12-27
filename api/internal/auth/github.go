package auth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"gocms/api/internal/config"
)

const (
	// GitHubProviderKey is the provider key of the GitHub OAuth provider.
	GitHubProviderKey = "github"
	githubIssuer      = "https://github.com"

	githubAuthorizeURL = "https://github.com/login/oauth/authorize"
	githubTokenURL     = "https://github.com/login/oauth/access_token"
	githubUserURL      = "https://api.github.com/user"
	githubResponseMax  = 16 * 1024
)

// GitHubEndpoints replaces GitHub's fixed addresses in tests. No setting
// reaches it; production always uses the constants above.
type GitHubEndpoints struct {
	AuthorizeURL string
	TokenURL     string
	UserURL      string
}

// GitHubConfig configures sign-in with a connected GitHub account.
type GitHubConfig struct {
	ClientID     string
	ClientSecret string
	// CallbackURL is the redirect URI registered with the OAuth app.
	CallbackURL string
	// AdminURL is the admin app's base URL, as in OIDCConfig.
	AdminURL      string
	ReturnOrigins []string
	// Endpoints replaces GitHub's fixed addresses in tests. No setting reaches it.
	Endpoints  *GitHubEndpoints
	HTTPClient *http.Client
}

type githubSignIn struct {
	endpoints GitHubEndpoints
	client    *http.Client
}

// ConfigureGitHub turns on GitHub under its provider key. It does not count
// toward the five OpenID Connect providers of OIDC_PROVIDERS.
func (s *Store) ConfigureGitHub(cfg GitHubConfig) error {
	if cfg.ClientID == "" || cfg.ClientSecret == "" {
		return errors.New("github: client id and client secret are required")
	}
	endpoints := GitHubEndpoints{AuthorizeURL: githubAuthorizeURL, TokenURL: githubTokenURL, UserURL: githubUserURL}
	if cfg.Endpoints != nil {
		endpoints = *cfg.Endpoints
	}
	if endpoints.AuthorizeURL == "" || endpoints.TokenURL == "" || endpoints.UserURL == "" {
		return errors.New("github: authorize, token and user endpoints are required")
	}
	client := http.Client{Timeout: oidcHTTPTimeout}
	if cfg.HTTPClient != nil {
		client = *cfg.HTTPClient
		if client.Timeout == 0 {
			client.Timeout = oidcHTTPTimeout
		}
	}
	// GitHub's OAuth answers are fixed endpoints. A redirect would send the
	// client secret, code or access token wherever the answer names.
	client.CheckRedirect = func(*http.Request, []*http.Request) error {
		return errors.New("github sign-in redirects are refused")
	}
	o, err := configureOIDCProvider(GitHubProviderKey, OIDCConfig{
		Name:          "GitHub",
		IssuerURL:     githubIssuer,
		ClientID:      cfg.ClientID,
		ClientSecret:  cfg.ClientSecret,
		CallbackURL:   cfg.CallbackURL,
		AdminURL:      cfg.AdminURL,
		ReturnOrigins: cfg.ReturnOrigins,
		HTTPClient:    &client,
	})
	if err != nil {
		return err
	}
	o.github = &githubSignIn{endpoints: endpoints, client: &client}
	if s.oidcFurther == nil {
		s.oidcFurther = map[string]*oidcSignIn{}
	}
	if existing := s.oidcFurther[GitHubProviderKey]; existing != nil {
		if existing.isGitHub() {
			return errors.New(`github: provider key "github" is configured twice`)
		}
		return errors.New(`github: provider key "github" is used by an OpenID Connect provider; rename the OIDC_PROVIDERS key`)
	}
	if s.oidc != nil && config.OIDCSameIssuer(s.oidc.cfg.IssuerURL, githubIssuer) {
		return errors.New("github: the main provider uses GitHub's issuer")
	}
	for key, other := range s.oidcFurther {
		if config.OIDCSameIssuer(other.cfg.IssuerURL, githubIssuer) {
			return fmt.Errorf("github: provider key %q uses GitHub's issuer", key)
		}
	}
	s.oidcFurther[GitHubProviderKey] = o
	s.oidcOrder = append(s.oidcOrder, GitHubProviderKey)
	return nil
}

func (o *oidcSignIn) isGitHub() bool { return o.github != nil }

func (o *oidcSignIn) githubAuthorizeURL(state, verifier string, selectAccount bool) string {
	sum := sha256.Sum256([]byte(verifier))
	q := url.Values{
		"client_id":             {o.cfg.ClientID},
		"redirect_uri":          {o.cfg.CallbackURL},
		"state":                 {state},
		"code_challenge":        {base64.RawURLEncoding.EncodeToString(sum[:])},
		"code_challenge_method": {"S256"},
		"allow_signup":          {"false"},
	}
	if selectAccount {
		q.Set("prompt", "select_account")
	}
	return o.github.endpoints.AuthorizeURL + "?" + q.Encode()
}

func readGitHubJSON(resp *http.Response, out any) error {
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("status %s", resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, githubResponseMax+1))
	if err != nil {
		return err
	}
	if len(body) > githubResponseMax {
		return errors.New("answer is too large")
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("decode answer: %w", err)
	}
	return nil
}

// verifyGitHubCode exchanges code at GitHub and reads only the numeric id and
// username. The access token lives only in this call's local variables.
func (o *oidcSignIn) verifyGitHubCode(ctx context.Context, code, verifier string) (oidcIdentity, error) {
	form := url.Values{
		"client_id":     {o.cfg.ClientID},
		"client_secret": {o.cfg.ClientSecret},
		"code":          {code},
		"redirect_uri":  {o.cfg.CallbackURL},
		"code_verifier": {verifier},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.github.endpoints.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return oidcIdentity{}, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := o.github.client.Do(req)
	if err != nil {
		return oidcIdentity{}, fmt.Errorf("%w: code exchange: %w", ErrOIDCToken, err)
	}
	var token struct {
		AccessToken string `json:"access_token"`
		Error       string `json:"error"`
	}
	if err := readGitHubJSON(resp, &token); err != nil {
		return oidcIdentity{}, fmt.Errorf("%w: code exchange: %w", ErrOIDCToken, err)
	}
	if token.Error != "" || token.AccessToken == "" {
		return oidcIdentity{}, fmt.Errorf("%w: code exchange refused", ErrOIDCToken)
	}

	userReq, err := http.NewRequestWithContext(ctx, http.MethodGet, o.github.endpoints.UserURL, nil)
	if err != nil {
		return oidcIdentity{}, err
	}
	userReq.Header.Set("Accept", "application/json")
	userReq.Header.Set("Authorization", "Bearer "+token.AccessToken)
	userReq.Header.Set("User-Agent", "Sill")
	userResp, err := o.github.client.Do(userReq)
	if err != nil {
		return oidcIdentity{}, fmt.Errorf("%w: read user: %w", ErrOIDCToken, err)
	}
	var account struct {
		ID    json.RawMessage `json:"id"`
		Login string          `json:"login"`
	}
	if err := readGitHubJSON(userResp, &account); err != nil {
		return oidcIdentity{}, fmt.Errorf("%w: read user: %w", ErrOIDCToken, err)
	}
	subject := string(account.ID)
	if subject == "" || subject == "0" {
		return oidcIdentity{}, fmt.Errorf("%w: missing or zero GitHub id", ErrOIDCToken)
	}
	for _, r := range subject {
		if r < '0' || r > '9' {
			return oidcIdentity{}, fmt.Errorf("%w: GitHub id is not numeric", ErrOIDCToken)
		}
	}
	if account.Login == "" {
		return oidcIdentity{}, fmt.Errorf("%w: missing GitHub username", ErrOIDCToken)
	}
	return oidcIdentity{issuer: githubIssuer, subject: subject, username: account.Login, github: true}, nil
}
