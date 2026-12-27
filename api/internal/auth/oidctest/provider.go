// Package oidctest runs a fake OpenID Connect provider for tests.
package oidctest

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"sync"
	"testing"
	"time"
)

// Provider is an OpenID Connect provider for tests: discovery, a signing key
// and a token endpoint that checks PKCE. A test registers the claims a code's
// ID token will carry with Issue.
type Provider struct {
	t   *testing.T
	srv *httptest.Server
	key *rsa.PrivateKey
	// ClientID is the audience the ID tokens carry.
	ClientID string

	mu                    sync.Mutex
	codes                 map[string]issuedCode
	promptValuesSet       bool
	promptValuesSupported []string
}

type issuedCode struct {
	challenge string
	claims    map[string]any
}

func New(t *testing.T) *Provider {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	p := &Provider{t: t, key: key, ClientID: "sill-test", codes: map[string]issuedCode{}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		promptValuesSet, promptValuesSupported := p.promptValuesSet, slices.Clone(p.promptValuesSupported)
		p.mu.Unlock()
		doc := map[string]any{
			"issuer":                                p.srv.URL,
			"authorization_endpoint":                p.srv.URL + "/authorize",
			"token_endpoint":                        p.srv.URL + "/token",
			"jwks_uri":                              p.srv.URL + "/jwks",
			"id_token_signing_alg_values_supported": []string{"RS256"},
		}
		if promptValuesSet {
			doc["prompt_values_supported"] = promptValuesSupported
		}
		writeJSON(w, doc)
	})
	mux.HandleFunc("GET /jwks", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"keys": []map[string]any{{
			"kty": "RSA", "kid": "k1", "use": "sig", "alg": "RS256",
			"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
			"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
		}}})
	})
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			http.Error(w, "bad form", http.StatusBadRequest)
			return
		}
		p.mu.Lock()
		c, ok := p.codes[r.PostForm.Get("code")]
		delete(p.codes, r.PostForm.Get("code"))
		p.mu.Unlock()
		sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
		if !ok || base64.RawURLEncoding.EncodeToString(sum[:]) != c.challenge {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
			return
		}
		idToken, err := p.sign(c.claims)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]any{"access_token": "at", "token_type": "Bearer", "expires_in": 3600, "id_token": idToken})
	})
	p.srv = httptest.NewServer(mux)
	t.Cleanup(p.srv.Close)
	return p
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// SetPromptValuesSupported makes discovery advertise values in
// prompt_values_supported. Not calling it leaves the field out.
func (p *Provider) SetPromptValuesSupported(values ...string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.promptValuesSet = true
	p.promptValuesSupported = slices.Clone(values)
}

// sign runs in the server's handler goroutine, so it returns errors rather
// than failing the test.
func (p *Provider) sign(claims map[string]any) (string, error) {
	header, err := json.Marshal(map[string]any{"alg": "RS256", "kid": "k1", "typ": "JWT"})
	if err != nil {
		return "", err
	}
	body, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	signing := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(body)
	sum := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, p.key, crypto.SHA256, sum[:])
	if err != nil {
		return "", err
	}
	return signing + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

// Issue registers code for the sign-in started at authURL. The ID token
// carries the start's nonce and the standard claims, with extra overriding
// them; a nil value in extra removes the claim.
func (p *Provider) Issue(authURL, code string, extra map[string]any) {
	p.t.Helper()
	u, err := url.Parse(authURL)
	if err != nil {
		p.t.Fatal(err)
	}
	q := u.Query()
	if q.Get("code_challenge_method") != "S256" || q.Get("nonce") == "" {
		p.t.Fatalf("auth URL %s lacks S256 PKCE or a nonce", authURL)
	}
	claims := map[string]any{
		"iss": p.srv.URL, "aud": p.ClientID, "sub": "subject-1",
		"exp": time.Now().Add(time.Hour).Unix(), "iat": time.Now().Unix(),
		"nonce": q.Get("nonce"), "email": "ada@example.test", "email_verified": true, "name": "Ada",
	}
	for k, v := range extra {
		if v == nil {
			delete(claims, k)
			continue
		}
		claims[k] = v
	}
	p.mu.Lock()
	p.codes[code] = issuedCode{challenge: q.Get("code_challenge"), claims: claims}
	p.mu.Unlock()
}

// URL is the issuer URL.
func (p *Provider) URL() string { return p.srv.URL }
