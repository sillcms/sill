package gateway_test

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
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

type mutableClock struct {
	unix atomic.Int64
}

func newMutableClock(now time.Time) *mutableClock {
	clock := &mutableClock{}
	clock.unix.Store(now.Unix())
	return clock
}

func (c *mutableClock) now() time.Time {
	return time.Unix(c.unix.Load(), 0).UTC()
}

func (c *mutableClock) add(d time.Duration) {
	c.unix.Add(int64(d / time.Second))
}

func cloudflareTestSettings() gateway.Settings {
	return gateway.Settings{Provider: "cloudflare_access", TeamDomain: "team.cloudflareaccess.com", Audience: cloudflareAudience}
}

func cloudflareClaims(now time.Time) testPassClaims {
	return testPassClaims{
		issuer: "https://team.cloudflareaccess.com", audience: cloudflareAudience,
		email: "person@example.test", expiry: now.Add(48 * time.Hour), notBefore: now.Add(-time.Minute),
	}
}

func TestVerifierReadsChangedKeysAndReplacesAllKeys(t *testing.T) {
	start := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	clock := newMutableClock(start)
	keys := newPassKeys(t)
	verifier := gateway.NewVerifier(func(gateway.Settings) string { return keys.server.URL }, keys.server.Client(), clock.now)
	defer verifier.Close()
	settings := cloudflareTestSettings()
	oldPass := signPass(t, keys.rsa, "current", jose.RS256, cloudflareClaims(start))
	result := verifier.Check(t.Context(), settings, []string{oldPass})
	if !result.Passed {
		t.Fatalf("initial pass = %+v", result)
	}
	if got := keys.fetches.Load(); got != 1 {
		t.Fatalf("fetches after first pass = %d, want 1", got)
	}

	nextRSA := mustRSAKey(t)
	nextEC := mustECDSAKey(t)
	keys.setKeys(nextRSA, nextEC, "next")
	clock.add(31 * time.Second)
	newPass := signPass(t, nextRSA, "next", jose.RS256, cloudflareClaims(start))
	result = verifier.Check(t.Context(), settings, []string{newPass})
	if !result.Passed {
		t.Fatalf("pass with a changed key = %+v", result)
	}
	if got := keys.fetches.Load(); got != 2 {
		t.Fatalf("fetches after unknown key id = %d, want 2", got)
	}
	result = verifier.Check(t.Context(), settings, []string{oldPass})
	if result.Passed || result.Reason != "bad_signature" {
		t.Fatalf("old key after replacement = %+v, want bad_signature", result)
	}
}

func TestVerifierLimitsFetchesForUnknownKeyIDs(t *testing.T) {
	start := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	clock := newMutableClock(start)
	keys := newPassKeys(t)
	verifier := gateway.NewVerifier(func(gateway.Settings) string { return keys.server.URL }, keys.server.Client(), clock.now)
	defer verifier.Close()
	settings := cloudflareTestSettings()
	good := signPass(t, keys.rsa, "current", jose.RS256, cloudflareClaims(start))
	if result := verifier.Check(t.Context(), settings, []string{good}); !result.Passed {
		t.Fatalf("initial pass = %+v", result)
	}
	for i := 0; i < 5; i++ {
		pass := signPass(t, keys.rsa, "unknown-first-"+strconv.Itoa(i), jose.RS256, cloudflareClaims(start))
		result := verifier.Check(t.Context(), settings, []string{pass})
		if result.Passed || result.Reason != "bad_signature" {
			t.Fatalf("unknown key pass %d = %+v, want bad_signature", i, result)
		}
	}
	if got := keys.fetches.Load(); got != 1 {
		t.Fatalf("fetches inside thirty seconds = %d, want 1", got)
	}
	clock.add(31 * time.Second)
	pass := signPass(t, keys.rsa, "unknown-after-limit", jose.RS256, cloudflareClaims(start))
	if result := verifier.Check(t.Context(), settings, []string{pass}); result.Reason != "bad_signature" {
		t.Fatalf("unknown key after thirty seconds = %+v, want bad_signature", result)
	}
	if got := keys.fetches.Load(); got != 2 {
		t.Fatalf("fetches after thirty seconds = %d, want 2", got)
	}
	pass = signPass(t, keys.rsa, "unknown-shared", jose.RS256, cloudflareClaims(start))
	if result := verifier.Check(t.Context(), settings, []string{pass}); result.Reason != "bad_signature" {
		t.Fatalf("second unknown key after fetch = %+v, want bad_signature", result)
	}
	if got := keys.fetches.Load(); got != 2 {
		t.Fatalf("fetches for a second unknown key = %d, want 2", got)
	}
}

func TestVerifierKeepsUsableKeysForFailedFetchButOnlyForTwentyFourHours(t *testing.T) {
	start := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	clock := newMutableClock(start)
	keys := newPassKeys(t)
	verifier := gateway.NewVerifier(func(gateway.Settings) string { return keys.server.URL }, keys.server.Client(), clock.now)
	defer verifier.Close()
	settings := cloudflareTestSettings()
	good := signPass(t, keys.rsa, "current", jose.RS256, cloudflareClaims(start))
	if result := verifier.Check(t.Context(), settings, []string{good}); !result.Passed {
		t.Fatalf("initial pass = %+v", result)
	}
	keys.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		keys.fetches.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	})
	clock.add(31 * time.Second)
	unknown := signPass(t, keys.rsa, "unknown", jose.RS256, cloudflareClaims(start))
	if result := verifier.Check(t.Context(), settings, []string{unknown}); result.Reason != "bad_signature" {
		t.Fatalf("unknown key while keys still usable = %+v, want bad_signature", result)
	}
	if result := verifier.Check(t.Context(), settings, []string{good}); !result.Passed {
		t.Fatalf("known key before twenty-four hours = %+v", result)
	}
	clock.add(24*time.Hour + time.Second)
	result := verifier.Check(t.Context(), settings, []string{good})
	if result.Passed || result.Reason != "keys_unavailable" {
		t.Fatalf("known key after twenty-four hours of failures = %+v, want keys_unavailable", result)
	}
}

func TestVerifierRefusesRedirectsAndOversizedKeyAnswers(t *testing.T) {
	for _, tt := range []struct {
		name   string
		answer func(w http.ResponseWriter, r *http.Request, keys []byte)
	}{
		{"redirect", func(w http.ResponseWriter, r *http.Request, keys []byte) {
			if r.URL.Path == "/keys" {
				_, _ = w.Write(keys)
				return
			}
			http.Redirect(w, r, "/keys", http.StatusFound)
		}},
		{"too large", func(w http.ResponseWriter, _ *http.Request, keys []byte) {
			_, _ = w.Write(append(keys, bytes.Repeat([]byte(" "), 1<<20)...))
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			keys := newPassKeys(t)
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := keys.keyset.Load().([]byte)
				tt.answer(w, r, bytes.Clone(raw))
			}))
			defer server.Close()
			now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
			verifier := gateway.NewVerifier(func(gateway.Settings) string { return server.URL }, server.Client(), func() time.Time { return now })
			defer verifier.Close()
			pass := signPass(t, keys.rsa, "current", jose.RS256, cloudflareClaims(now))
			result := verifier.Check(t.Context(), cloudflareTestSettings(), []string{pass})
			if result.Passed || result.Reason != "keys_unavailable" {
				t.Fatalf("result = %+v, want keys_unavailable", result)
			}
		})
	}
}

func TestParallelRequestsShareOneKeyFetch(t *testing.T) {
	rsaKey := mustRSAKey(t)
	set := jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &rsaKey.PublicKey, KeyID: "current", Algorithm: string(jose.RS256), Use: "sig"}}}
	raw, err := json.Marshal(set)
	if err != nil {
		t.Fatal(err)
	}
	allow := make(chan struct{})
	var fetches atomic.Int64
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fetches.Add(1)
		<-allow
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(raw)
	}))
	defer server.Close()
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	verifier := gateway.NewVerifier(func(gateway.Settings) string { return server.URL }, server.Client(), func() time.Time { return now })
	defer verifier.Close()
	pass := signPass(t, rsaKey, "current", jose.RS256, cloudflareClaims(now))
	const requests = 6
	results := make(chan gateway.Result, requests)
	var wg sync.WaitGroup
	for i := 0; i < requests; i++ {
		wg.Go(func() {
			results <- verifier.Check(t.Context(), cloudflareTestSettings(), []string{pass})
		})
	}
	deadline := time.After(2 * time.Second)
	for fetches.Load() == 0 {
		select {
		case <-deadline:
			t.Fatal("key fetch did not start")
		default:
			time.Sleep(time.Millisecond)
		}
	}
	close(allow)
	wg.Wait()
	close(results)
	for result := range results {
		if !result.Passed {
			t.Fatalf("parallel result = %+v", result)
		}
	}
	if got := fetches.Load(); got != 1 {
		t.Fatalf("fetches = %d, want 1 shared fetch", got)
	}
}

func TestVerifierRefreshesHourlyWithoutMakingAKnownKeyWait(t *testing.T) {
	start := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	clock := newMutableClock(start)
	keys := newPassKeys(t)
	verifier := gateway.NewVerifier(func(gateway.Settings) string { return keys.server.URL }, keys.server.Client(), clock.now)
	defer verifier.Close()
	settings := cloudflareTestSettings()
	oldPass := signPass(t, keys.rsa, "current", jose.RS256, cloudflareClaims(start))
	if result := verifier.Check(t.Context(), settings, []string{oldPass}); !result.Passed {
		t.Fatalf("initial pass = %+v", result)
	}

	nextRSA := mustRSAKey(t)
	nextEC := mustECDSAKey(t)
	keys.setKeys(nextRSA, nextEC, "current")
	second := make(chan struct{})
	keys.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		keys.fetches.Add(1)
		<-second
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(keys.keyset.Load().([]byte))
	})
	clock.add(time.Hour + time.Second)
	started := time.Now()
	result := verifier.Check(t.Context(), settings, []string{oldPass})
	if !result.Passed {
		t.Fatalf("known key during the hourly read = %+v", result)
	}
	if elapsed := time.Since(started); elapsed > 500*time.Millisecond {
		close(second)
		t.Fatalf("a request with a known key waited %s for the hourly read", elapsed)
	}
	close(second)
	verifier.Close()
	if got := keys.fetches.Load(); got != 2 {
		t.Fatalf("fetches after one hour = %d, want the hourly read", got)
	}
	newPass := signPass(t, nextRSA, "current", jose.RS256, cloudflareClaims(start))
	if result := verifier.Check(t.Context(), settings, []string{newPass}); !result.Passed {
		t.Fatalf("pass with the key read hourly = %+v", result)
	}
}

func TestVerifierKeepsItsKeysWhenTheProviderAnswersWithoutOne(t *testing.T) {
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	clock := newMutableClock(now)
	keys := newPassKeys(t)
	ecOnly, err := json.Marshal(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &keys.ecdsa.PublicKey, KeyID: "other", Algorithm: string(jose.ES256), Use: "sig"}}})
	if err != nil {
		t.Fatal(err)
	}
	verifier := gateway.NewVerifier(func(gateway.Settings) string { return keys.server.URL }, keys.server.Client(), clock.now)
	defer verifier.Close()
	known := signPass(t, keys.rsa, "current", jose.RS256, cloudflareClaims(now))
	if result := verifier.Check(t.Context(), cloudflareTestSettings(), []string{known}); !result.Passed {
		t.Fatalf("first pass = %+v", result)
	}
	nameless, err := json.Marshal(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &keys.rsa.PublicKey, Algorithm: string(jose.RS256), Use: "sig"}}})
	if err != nil {
		t.Fatal(err)
	}
	for i, answer := range [][]byte{[]byte(`{}`), []byte(`{"keys":[]}`), ecOnly, nameless} {
		keys.keyset.Store(answer)
		clock.add(31 * time.Second)
		unknown := signPass(t, keys.rsa, "unknown", jose.RS256, cloudflareClaims(now))
		if result := verifier.Check(t.Context(), cloudflareTestSettings(), []string{unknown}); result.Passed {
			t.Fatalf("unknown key id passed after %s", answer)
		}
		if got := keys.fetches.Load(); got != int64(i+2) {
			t.Fatalf("fetches = %d, want %d", got, i+2)
		}
		if result := verifier.Check(t.Context(), cloudflareTestSettings(), []string{known}); !result.Passed {
			t.Fatalf("known key after the answer %s = %+v, want it kept", answer, result)
		}
	}
}

func TestVerifierUsesKeysAnotherRequestJustRead(t *testing.T) {
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	keys := newPassKeys(t)
	pass := signPass(t, keys.rsa, "current", jose.RS256, cloudflareClaims(now))
	var verifier *gateway.Verifier
	var other sync.Once
	// The clock is read after a request has looked at the keys and before it asks for a
	// fetch, so a second request runs exactly there.
	verifier = gateway.NewVerifier(func(gateway.Settings) string { return keys.server.URL }, keys.server.Client(), func() time.Time {
		first := false
		other.Do(func() { first = true })
		if first {
			if result := verifier.Check(t.Context(), cloudflareTestSettings(), []string{pass}); !result.Passed {
				t.Errorf("the other request = %+v", result)
			}
		}
		return now
	})
	defer verifier.Close()
	if result := verifier.Check(t.Context(), cloudflareTestSettings(), []string{pass}); !result.Passed {
		t.Fatalf("result = %+v, want the keys the other request read", result)
	}
	if got := keys.fetches.Load(); got != 1 {
		t.Fatalf("fetches = %d, want 1", got)
	}
}
