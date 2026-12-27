package config

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"

	"gocms/api/internal/logging"
)

// OIDC is the OpenID Connect provider admins can sign in with. IssuerURL is
// empty when single sign-on is off.
type OIDC struct {
	IssuerURL    string
	ClientID     string
	ClientSecret logging.Secret
	// ProviderName labels the sign-in button.
	ProviderName string
	// CallbackURL is the redirect URI registered with the provider.
	CallbackURL string
	// ReturnOrigins are origins besides ADMIN_URL's that a sign-in may return to.
	ReturnOrigins []string
	// SelectAccount asks a person connecting an account to choose it at the provider.
	SelectAccount bool
	// Providers are further providers in the order OIDC_PROVIDERS lists them.
	Providers []OIDCFurtherProvider
}

// OIDCFurtherProvider is a provider besides the main one. Its callback address
// is ADMIN_URL's single sign-on callback with its key.
type OIDCFurtherProvider struct {
	Key           string
	IssuerURL     string
	ClientID      string
	ClientSecret  logging.Secret
	ProviderName  string
	CallbackURL   string
	SelectAccount bool
}

// GitHub is the OAuth app admins can connect and sign in with. ClientID is
// empty when GitHub sign-in is off.
type GitHub struct {
	ClientID     string
	ClientSecret logging.Secret
	// CallbackURL is the redirect URI registered with the OAuth app.
	CallbackURL string
}

func loadGitHub(adminURL string) (GitHub, error) {
	g := GitHub{
		ClientID:     strings.TrimSpace(os.Getenv("GITHUB_CLIENT_ID")),
		ClientSecret: logging.Secret(os.Getenv("GITHUB_CLIENT_SECRET")),
	}
	if g.ClientID == "" && g.ClientSecret == "" {
		return GitHub{}, nil
	}
	if g.ClientID == "" || g.ClientSecret == "" {
		return g, errors.New("GITHUB_CLIENT_ID and GITHUB_CLIENT_SECRET are required together")
	}
	g.CallbackURL = strings.TrimSuffix(adminURL, "/") + "/api/v1/admin/session/oidc/callback/github"
	return g, nil
}

const googleIssuer = "https://accounts.google.com"
const googleIssuerHost = "accounts.google.com"
const maxFurtherOIDCProviders = 5

func loadOIDC(adminURL string) (OIDC, error) {
	o := OIDC{
		IssuerURL:     strings.TrimSpace(os.Getenv("OIDC_ISSUER_URL")),
		ClientID:      strings.TrimSpace(os.Getenv("OIDC_CLIENT_ID")),
		ClientSecret:  logging.Secret(os.Getenv("OIDC_CLIENT_SECRET")),
		ProviderName:  strings.TrimSpace(os.Getenv("OIDC_PROVIDER_NAME")),
		CallbackURL:   strings.TrimSpace(os.Getenv("OIDC_CALLBACK_URL")),
		SelectAccount: true,
	}
	if v := os.Getenv("OIDC_SELECT_ACCOUNT"); v != "" {
		enabled, err := strconv.ParseBool(v)
		if err != nil {
			return o, errors.New("OIDC_SELECT_ACCOUNT must be a boolean")
		}
		o.SelectAccount = enabled
	}
	if o.IssuerURL == "" {
		if strings.TrimSpace(os.Getenv("OIDC_PROVIDERS")) != "" {
			return OIDC{}, errors.New("OIDC_PROVIDERS requires OIDC_ISSUER_URL")
		}
		return OIDC{}, nil
	}
	var err error
	if o.ProviderName, err = validateOIDCProvider("OIDC", o.IssuerURL, o.ClientID, o.ClientSecret, o.ProviderName); err != nil {
		return o, err
	}
	if o.CallbackURL == "" {
		o.CallbackURL = strings.TrimSuffix(adminURL, "/") + "/api/v1/admin/session/oidc/callback"
	}
	if !absoluteHTTPURL(o.CallbackURL) {
		return o, errors.New("OIDC_CALLBACK_URL must be an absolute http(s) URL")
	}
	if v := os.Getenv("OIDC_RETURN_ORIGINS"); v != "" {
		for value := range strings.SplitSeq(v, ",") {
			origin := strings.TrimSuffix(strings.TrimSpace(value), "/")
			if origin == "" {
				continue
			}
			u, err := url.Parse(origin)
			if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
				return o, fmt.Errorf("OIDC_RETURN_ORIGINS entry %q must be an absolute http(s) origin without credentials, path, query or fragment", origin)
			}
			o.ReturnOrigins = append(o.ReturnOrigins, origin)
		}
	}
	if err := loadFurtherOIDCProviders(&o, adminURL); err != nil {
		return o, err
	}
	return o, nil
}

func validateOIDCProvider(prefix, issuerURL, clientID string, clientSecret logging.Secret, providerName string) (string, error) {
	issuerEnv := prefix + "_ISSUER_URL"
	if !absoluteHTTPURL(issuerURL) {
		return "", fmt.Errorf("%s must be an absolute http(s) URL", issuerEnv)
	}
	if u, _ := url.Parse(issuerURL); !SecureTransport(u) {
		return "", fmt.Errorf("%s must use https unless the host is loopback", issuerEnv)
	}
	if clientID == "" || clientSecret == "" {
		return "", fmt.Errorf("%s_CLIENT_ID and %s_CLIENT_SECRET are required when %s is set", prefix, prefix, issuerEnv)
	}
	if providerName == "" {
		if strings.TrimSuffix(issuerURL, "/") != googleIssuer {
			nameEnv := prefix + "_NAME"
			if prefix == "OIDC" {
				nameEnv = "OIDC_PROVIDER_NAME"
			}
			return "", fmt.Errorf("%s is required when %s is not Google", nameEnv, issuerEnv)
		}
		providerName = "Google"
	}
	if len(providerName) > 60 {
		nameEnv := prefix + "_NAME"
		if prefix == "OIDC" {
			nameEnv = "OIDC_PROVIDER_NAME"
		}
		return "", fmt.Errorf("%s must be at most 60 characters", nameEnv)
	}
	return providerName, nil
}

func loadFurtherOIDCProviders(o *OIDC, adminURL string) error {
	setting := strings.TrimSpace(os.Getenv("OIDC_PROVIDERS"))
	if setting == "" {
		return nil
	}
	keys := strings.Split(setting, ",")
	if len(keys) > maxFurtherOIDCProviders {
		return fmt.Errorf("OIDC_PROVIDERS lists at most %d providers", maxFurtherOIDCProviders)
	}
	seen := map[string]bool{}
	seenEnvironment := map[string]string{}
	issuers := []struct {
		issuer string
		env    string
	}{{issuer: o.IssuerURL, env: "OIDC_ISSUER_URL"}}
	for _, key := range keys {
		key = strings.TrimSpace(key)
		if !validOIDCProviderKey(key) {
			return fmt.Errorf("OIDC_PROVIDERS key %q must have 1 to 30 lower-case letters, digits and hyphens", key)
		}
		// "provider" would read its name from the main provider's OIDC_PROVIDER_NAME.
		if key == "main" || key == "provider" || key == "github" {
			return fmt.Errorf("OIDC_PROVIDERS key %q is reserved", key)
		}
		if seen[key] {
			return fmt.Errorf("OIDC_PROVIDERS key %q is listed twice", key)
		}
		seen[key] = true
		environment := strings.ToUpper(strings.ReplaceAll(key, "-", "_"))
		if first, ok := seenEnvironment[environment]; ok {
			return fmt.Errorf("OIDC_PROVIDERS keys %q and %q use the same environment names", first, key)
		}
		seenEnvironment[environment] = key

		prefix := "OIDC_" + environment
		issuerEnv := prefix + "_ISSUER_URL"
		p := OIDCFurtherProvider{
			Key:           key,
			IssuerURL:     strings.TrimSpace(os.Getenv(issuerEnv)),
			ClientID:      strings.TrimSpace(os.Getenv(prefix + "_CLIENT_ID")),
			ClientSecret:  logging.Secret(os.Getenv(prefix + "_CLIENT_SECRET")),
			ProviderName:  strings.TrimSpace(os.Getenv(prefix + "_NAME")),
			SelectAccount: true,
		}
		if p.IssuerURL == "" {
			return fmt.Errorf("%s is required for OIDC_PROVIDERS key %q", issuerEnv, key)
		}
		if v := os.Getenv(prefix + "_SELECT_ACCOUNT"); v != "" {
			enabled, err := strconv.ParseBool(v)
			if err != nil {
				return fmt.Errorf("%s_SELECT_ACCOUNT must be a boolean", prefix)
			}
			p.SelectAccount = enabled
		}
		var err error
		if p.ProviderName, err = validateOIDCProvider(prefix, p.IssuerURL, p.ClientID, p.ClientSecret, p.ProviderName); err != nil {
			return err
		}
		for _, other := range issuers {
			if OIDCSameIssuer(p.IssuerURL, other.issuer) {
				return fmt.Errorf("%s and %s use the same issuer", issuerEnv, other.env)
			}
		}
		issuers = append(issuers, struct {
			issuer string
			env    string
		}{issuer: p.IssuerURL, env: issuerEnv})
		p.CallbackURL = strings.TrimSuffix(adminURL, "/") + "/api/v1/admin/session/oidc/callback/" + key
		o.Providers = append(o.Providers, p)
	}
	return nil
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

// OIDCIssuerSpellings lists the issuer strings that count as the same
// provider: the exact form, the form with the last slash added or removed, and
// Google's old host-only form.
func OIDCIssuerSpellings(issuer string) []string {
	trimmed := strings.TrimSuffix(issuer, "/")
	if trimmed == googleIssuer || trimmed == googleIssuerHost {
		spellings := []string{googleIssuer, googleIssuerHost}
		if !slices.Contains(spellings, issuer) {
			spellings = append(spellings, issuer)
		}
		return spellings
	}
	if trimmed != issuer {
		return []string{issuer, trimmed}
	}
	return []string{issuer, issuer + "/"}
}

// OIDCSameIssuer reports whether two configured issuer addresses have any
// spelling in common.
func OIDCSameIssuer(first, second string) bool {
	spellings := OIDCIssuerSpellings(second)
	for _, spelling := range OIDCIssuerSpellings(first) {
		if slices.Contains(spellings, spelling) {
			return true
		}
	}
	return false
}

func absoluteHTTPURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Host != "" && (u.Scheme == "http" || u.Scheme == "https") && u.User == nil
}

// SecureTransport reports whether requests to u cannot be read on the network:
// it uses https, or http to this machine.
func SecureTransport(u *url.URL) bool {
	return u.Scheme == "https" || u.Scheme == "http" && loopbackHost(u.Hostname())
}

func loopbackHost(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// ThisMachine reports whether host always means the machine Sill runs on. It
// covers more than SecureTransport trusts with http: names under localhost,
// which some resolvers answer with loopback, and the unspecified address, which
// connects to loopback.
func ThisMachine(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	ip := net.ParseIP(host)
	return loopbackHost(host) || strings.HasSuffix(host, ".localhost") || ip != nil && ip.IsUnspecified()
}
