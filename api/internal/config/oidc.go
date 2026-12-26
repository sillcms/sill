package config

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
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
}

const googleIssuer = "https://accounts.google.com"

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
		return OIDC{}, nil
	}
	if !absoluteHTTPURL(o.IssuerURL) {
		return o, errors.New("OIDC_ISSUER_URL must be an absolute http(s) URL")
	}
	if u, _ := url.Parse(o.IssuerURL); !SecureTransport(u) {
		return o, errors.New("OIDC_ISSUER_URL must use https unless the host is loopback")
	}
	if o.ClientID == "" || o.ClientSecret == "" {
		return o, errors.New("OIDC_CLIENT_ID and OIDC_CLIENT_SECRET are required when OIDC_ISSUER_URL is set")
	}
	if o.ProviderName == "" {
		if strings.TrimSuffix(o.IssuerURL, "/") != googleIssuer {
			return o, errors.New("OIDC_PROVIDER_NAME is required when OIDC_ISSUER_URL is not Google")
		}
		o.ProviderName = "Google"
	}
	if len(o.ProviderName) > 60 {
		return o, errors.New("OIDC_PROVIDER_NAME must be at most 60 characters")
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
	return o, nil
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
