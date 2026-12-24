package auth

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

// fakeIdP answers requests by URL without a network. A value that starts with
// http is a redirect, any other a JSON body.
type fakeIdP map[string]string

func (f fakeIdP) RoundTrip(r *http.Request) (*http.Response, error) {
	answer, ok := f[r.URL.String()]
	res := &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Request: r}
	switch {
	case !ok:
		res.StatusCode = http.StatusNotFound
	case strings.HasPrefix(answer, "http"):
		res.StatusCode = http.StatusFound
		res.Header.Set("Location", answer)
	}
	res.Body = io.NopCloser(strings.NewReader(answer))
	return res, nil
}

func discoveryDocument(t *testing.T, issuer, authorization, token, keys string) string {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"issuer": issuer, "authorization_endpoint": authorization, "token_endpoint": token,
		"jwks_uri": keys, "id_token_signing_alg_values_supported": []string{"RS256"}})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestOIDCDiscoveryStaysOnSecureAddresses(t *testing.T) {
	const issuer, document = "https://idp.example.test", "https://idp.example.test/.well-known/openid-configuration"
	const local = "http://127.0.0.1:9000"
	secure := discoveryDocument(t, issuer, issuer+"/authorize", issuer+"/token", issuer+"/keys")
	for _, tc := range []struct {
		name, issuer string
		answers      fakeIdP
		wantErr      string
	}{
		{"https addresses", issuer, fakeIdP{document: secure}, ""},
		{"redirect to https", issuer, fakeIdP{document: "https://login.example.test/doc", "https://login.example.test/doc": secure}, ""},
		{"loopback", local, fakeIdP{local + "/.well-known/openid-configuration": discoveryDocument(t, local, local+"/authorize", local+"/token", local+"/keys")}, ""},
		{"redirect to http", issuer, fakeIdP{document: "http://login.example.test/doc", "http://login.example.test/doc": secure}, "https address"},
		{"http sign-in page", issuer, fakeIdP{document: discoveryDocument(t, issuer, "http://idp.example.test/authorize", issuer+"/token", issuer+"/keys")}, "authorization_endpoint"},
		{"http token address", issuer, fakeIdP{document: discoveryDocument(t, issuer, issuer+"/authorize", "http://idp.example.test/token", issuer+"/keys")}, "token_endpoint"},
		{"http key address", issuer, fakeIdP{document: discoveryDocument(t, issuer, issuer+"/authorize", issuer+"/token", "http://idp.example.test/keys")}, "jwks_uri"},
		{"redirect to this machine", issuer, fakeIdP{document: local + "/doc", local + "/doc": secure}, "this machine"},
		{"token address on this machine", issuer, fakeIdP{document: discoveryDocument(t, issuer, issuer+"/authorize", "http://localhost:9000/token", issuer+"/keys")}, "token_endpoint must not be on this machine"},
		{"key address on this machine with https", issuer, fakeIdP{document: discoveryDocument(t, issuer, issuer+"/authorize", issuer+"/token", "https://[::1]:9000/keys")}, "jwks_uri must not be on this machine"},
		{"key address under localhost", issuer, fakeIdP{document: discoveryDocument(t, issuer, issuer+"/authorize", issuer+"/token", "https://keys.localhost/keys")}, "jwks_uri must not be on this machine"},
		{"unspecified token address", issuer, fakeIdP{document: discoveryDocument(t, issuer, issuer+"/authorize", "https://0.0.0.0/token", issuer+"/keys")}, "token_endpoint must not be on this machine"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := NewStore(nil)
			if err := s.ConfigureOIDC(OIDCConfig{Name: "Test IdP", IssuerURL: tc.issuer, ClientID: "client", ClientSecret: "secret",
				CallbackURL: "https://admin.example.test/callback", AdminURL: "https://admin.example.test",
				HTTPClient: &http.Client{Transport: tc.answers}}); err != nil {
				t.Fatal(err)
			}
			_, err := s.oidc.discover(t.Context())
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("discover: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("discover = %v, want an error about %q", err, tc.wantErr)
			}
		})
	}
}

func TestOIDCKeepsTheClientsRedirectPolicy(t *testing.T) {
	const issuer, document = "https://idp.example.test", "https://idp.example.test/.well-known/openid-configuration"
	const elsewhere, plain = "https://login.example.test/doc", "http://idp.example.test/doc"
	secure := discoveryDocument(t, issuer, issuer+"/authorize", issuer+"/token", issuer+"/keys")
	errOtherHost := errors.New("redirect to another host")
	client := &http.Client{CheckRedirect: func(r *http.Request, _ []*http.Request) error {
		if r.URL.Host != "idp.example.test" {
			return errOtherHost
		}
		return nil
	}}
	for _, tc := range []struct{ name, target, wantErr string }{
		{"refused by the client", elsewhere, errOtherHost.Error()},
		{"allowed by the client without https", plain, "https address"},
		{"allowed by the client", issuer + "/doc", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client.Transport = fakeIdP{document: tc.target, tc.target: secure}
			s := NewStore(nil)
			if err := s.ConfigureOIDC(OIDCConfig{Name: "Test IdP", IssuerURL: issuer, ClientID: "client", ClientSecret: "secret",
				CallbackURL: "https://admin.example.test/callback", AdminURL: "https://admin.example.test", HTTPClient: client}); err != nil {
				t.Fatal(err)
			}
			_, err := s.oidc.discover(t.Context())
			if tc.wantErr == "" && err != nil {
				t.Fatalf("discover: %v", err)
			}
			if tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Fatalf("discover = %v, want an error about %q", err, tc.wantErr)
			}
		})
	}
}
