package gateway_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"gocms/api/internal/netaccess/gateway"
)

const cloudflareAudience = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

type passKeys struct {
	rsa     *rsa.PrivateKey
	ecdsa   *ecdsa.PrivateKey
	keyset  atomic.Value
	fetches atomic.Int64
	server  *httptest.Server
}

func newPassKeys(t *testing.T) *passKeys {
	t.Helper()
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	k := &passKeys{rsa: rsaKey, ecdsa: ecKey}
	k.setKeys(rsaKey, ecKey, "current")
	k.server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		k.fetches.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(k.keyset.Load().([]byte))
	}))
	t.Cleanup(k.server.Close)
	return k
}

func (k *passKeys) setKeys(rsaKey *rsa.PrivateKey, ecKey *ecdsa.PrivateKey, kid string) {
	set := jose.JSONWebKeySet{Keys: []jose.JSONWebKey{
		{Key: &rsaKey.PublicKey, KeyID: kid, Algorithm: string(jose.RS256), Use: "sig"},
		{Key: &ecKey.PublicKey, KeyID: kid, Algorithm: string(jose.ES256), Use: "sig"},
	}}
	raw, err := json.Marshal(set)
	if err != nil {
		panic(err)
	}
	k.keyset.Store(raw)
}

type testPassClaims struct {
	issuer, audience, email, commonName string
	expiry, notBefore, issuedAt         time.Time
	omitExpiry                          bool
}

func signPass(t *testing.T, key any, kid string, alg jose.SignatureAlgorithm, claims testPassClaims) string {
	t.Helper()
	signerKey := key
	switch k := key.(type) {
	case *rsa.PrivateKey:
		signerKey = jose.JSONWebKey{Key: k, KeyID: kid}
	case *ecdsa.PrivateKey:
		signerKey = jose.JSONWebKey{Key: k, KeyID: kid}
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: alg, Key: signerKey}, nil)
	if err != nil {
		t.Fatal(err)
	}
	payload := map[string]any{
		"iss": claims.issuer,
		"aud": []string{claims.audience},
	}
	if !claims.omitExpiry {
		payload["exp"] = claims.expiry.Unix()
	}
	if !claims.notBefore.IsZero() {
		payload["nbf"] = claims.notBefore.Unix()
	}
	if !claims.issuedAt.IsZero() {
		payload["iat"] = claims.issuedAt.Unix()
	}
	if claims.email != "" {
		payload["email"] = claims.email
	}
	if claims.commonName != "" {
		payload["common_name"] = claims.commonName
	}
	raw, err := jwt.Signed(signer).Claims(payload).Serialize()
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func unsignedPass(claims testPassClaims) string {
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","kid":"current"}`))
	payloadMap := map[string]any{"iss": claims.issuer, "aud": []string{claims.audience}, "exp": claims.expiry.Unix(), "email": claims.email}
	payload, _ := json.Marshal(payloadMap)
	return header + "." + base64.RawURLEncoding.EncodeToString(payload) + "."
}

func providerCases(now time.Time) map[string]struct {
	settings gateway.Settings
	issuer   string
	audience string
	claims   testPassClaims
} {
	return map[string]struct {
		settings gateway.Settings
		issuer   string
		audience string
		claims   testPassClaims
	}{
		"Cloudflare Access": {
			settings: gateway.Settings{Provider: "cloudflare_access", TeamDomain: "team.cloudflareaccess.com", Audience: cloudflareAudience},
			issuer:   "https://team.cloudflareaccess.com",
			audience: cloudflareAudience,
			claims: testPassClaims{
				issuer: "https://team.cloudflareaccess.com", audience: cloudflareAudience,
				email: "person@example.test", expiry: now.Add(time.Hour), notBefore: now.Add(-time.Minute),
			},
		},
		"Google IAP": {
			settings: gateway.Settings{Provider: "google_iap", Audience: "/projects/123/apps/456"},
			issuer:   "https://cloud.google.com/iap",
			audience: "/projects/123/apps/456",
			claims: testPassClaims{
				issuer: "https://cloud.google.com/iap", audience: "/projects/123/apps/456",
				email: "person@example.test", expiry: now.Add(time.Hour), issuedAt: now.Add(-time.Minute),
			},
		},
	}
}

func TestCheckValidPassesAndRefusals(t *testing.T) {
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	keys := newPassKeys(t)
	verifier := gateway.NewVerifier(func(gateway.Settings) string { return keys.server.URL }, keys.server.Client(), func() time.Time { return now })
	for name, provider := range providerCases(now) {
		t.Run(name, func(t *testing.T) {
			key := any(keys.rsa)
			if provider.settings.Provider == "google_iap" {
				key = any(keys.ecdsa)
			}
			good := signPass(t, key, "current", map[bool]jose.SignatureAlgorithm{true: jose.ES256, false: jose.RS256}[provider.settings.Provider == "google_iap"], provider.claims)
			result := verifier.Check(t.Context(), provider.settings, []string{good})
			if !result.Passed || result.Subject != "person@example.test" || result.Reason != "" {
				t.Fatalf("valid pass = %+v", result)
			}
			if !result.ExpiresAt.Equal(provider.claims.expiry.Truncate(time.Second)) {
				t.Fatalf("expires = %s, want %s", result.ExpiresAt, provider.claims.expiry)
			}

			claimsWith := func(change func(*testPassClaims)) testPassClaims {
				claims := provider.claims
				change(&claims)
				return claims
			}
			wrongKey := any(mustRSAKey(t))
			wrongAlgKey := any(keys.ecdsa)
			wrongAlg := jose.ES256
			if provider.settings.Provider == "google_iap" {
				wrongKey = any(mustECDSAKey(t))
				wrongAlgKey = any(keys.rsa)
				wrongAlg = jose.RS256
			}
			future := claimsWith(func(c *testPassClaims) {
				if provider.settings.Provider == "google_iap" {
					c.issuedAt = now.Add(31 * time.Second)
				} else {
					c.notBefore = now.Add(31 * time.Second)
				}
			})
			serviceTokenClaims := provider.claims
			serviceTokenClaims.email = ""
			serviceTokenClaims.commonName = "service-token@example.test"
			cases := []struct {
				name    string
				values  []string
				reason  string
				subject string
			}{
				{"missing", nil, "missing", ""},
				{"empty", []string{""}, "missing", ""},
				{"appears twice", []string{good, good}, "malformed", ""},
				{"not a token", []string{"not-a-token"}, "malformed", ""},
				{"too long", []string{good + strings.Repeat("x", 16<<10)}, "malformed", ""},
				{"unsigned", []string{unsignedPass(provider.claims)}, "malformed", ""},
				{"wrong algorithm", []string{signPass(t, wrongAlgKey, "current", wrongAlg, provider.claims)}, "malformed", ""},
				{"missing key id", []string{signPass(t, key, "", map[bool]jose.SignatureAlgorithm{true: jose.ES256, false: jose.RS256}[provider.settings.Provider == "google_iap"], provider.claims)}, "malformed", ""},
				{"missing expiry", []string{signPass(t, key, "current", map[bool]jose.SignatureAlgorithm{true: jose.ES256, false: jose.RS256}[provider.settings.Provider == "google_iap"], claimsWith(func(c *testPassClaims) { c.omitExpiry = true }))}, "malformed", ""},
				{"missing subject", []string{signPass(t, key, "current", map[bool]jose.SignatureAlgorithm{true: jose.ES256, false: jose.RS256}[provider.settings.Provider == "google_iap"], claimsWith(func(c *testPassClaims) { c.email = "" }))}, "malformed", ""},
				{"wrong audience", []string{signPass(t, key, "current", map[bool]jose.SignatureAlgorithm{true: jose.ES256, false: jose.RS256}[provider.settings.Provider == "google_iap"], claimsWith(func(c *testPassClaims) { c.audience = "wrong" }))}, "wrong_audience", ""},
				{"wrong issuer", []string{signPass(t, key, "current", map[bool]jose.SignatureAlgorithm{true: jose.ES256, false: jose.RS256}[provider.settings.Provider == "google_iap"], claimsWith(func(c *testPassClaims) { c.issuer = "https://wrong.example" }))}, "wrong_issuer", ""},
				{"expired", []string{signPass(t, key, "current", map[bool]jose.SignatureAlgorithm{true: jose.ES256, false: jose.RS256}[provider.settings.Provider == "google_iap"], claimsWith(func(c *testPassClaims) { c.expiry = now.Add(-31 * time.Second) }))}, "expired", ""},
				{"not yet valid", []string{signPass(t, key, "current", map[bool]jose.SignatureAlgorithm{true: jose.ES256, false: jose.RS256}[provider.settings.Provider == "google_iap"], future)}, "not_yet_valid", ""},
				{"signed by another key", []string{signPass(t, wrongKey, "current", map[bool]jose.SignatureAlgorithm{true: jose.ES256, false: jose.RS256}[provider.settings.Provider == "google_iap"], provider.claims)}, "bad_signature", ""},
			}
			if provider.settings.Provider == "cloudflare_access" {
				cases = append(cases, struct {
					name    string
					values  []string
					reason  string
					subject string
				}{"service token subject", []string{signPass(t, key, "current", jose.RS256, serviceTokenClaims)}, "", "service-token@example.test"})
			}
			for _, tt := range cases {
				t.Run(tt.name, func(t *testing.T) {
					result := verifier.Check(t.Context(), provider.settings, tt.values)
					if tt.reason == "" {
						if !result.Passed || result.Subject != tt.subject {
							t.Fatalf("result = %+v, want subject %q", result, tt.subject)
						}
						return
					}
					if result.Passed || result.Reason != tt.reason || result.Subject != "" {
						t.Fatalf("result = %+v, want reason %q without a subject", result, tt.reason)
					}
				})
			}
		})
	}
}

func mustRSAKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func mustECDSAKey(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return key
}
