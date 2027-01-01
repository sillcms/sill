// Package gateway checks the signed passes of Cloudflare Access and Google
// Identity-Aware Proxy.
package gateway

import (
	"context"
	"crypto/ecdsa"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
)

const (
	// CloudflarePassHeader and GoogleIAPPassHeader are the signed-pass headers.
	CloudflarePassHeader = "Cf-Access-Jwt-Assertion"
	GoogleIAPPassHeader  = "x-goog-iap-jwt-assertion"

	cloudflareAccess = "cloudflare_access"
	googleIAP        = "google_iap"

	maxPassBytes = 16 << 10
	maxKeysBytes = 1 << 20
	fetchTimeout = 5 * time.Second
	fetchAgain   = time.Hour
	fetchLimited = 30 * time.Second
	keysUsable   = 24 * time.Hour
	clockSkew    = 30 * time.Second
)

// Settings are the checked settings of one provider.
type Settings struct {
	Provider   string
	TeamDomain string
	Audience   string
}

// Result is the outcome of checking one pass.
type Result struct {
	Passed    bool
	Subject   string
	Reason    string
	ExpiresAt time.Time
}

// KeyURL gives the address where a setting's keys are published. Tests pass
// their own function; production uses DefaultKeyURL.
type KeyURL func(Settings) string

// DefaultKeyURL is the fixed key address of each supported provider.
func DefaultKeyURL(settings Settings) string {
	if settings.Provider == cloudflareAccess {
		return "https://" + settings.TeamDomain + "/cdn-cgi/access/certs"
	}
	return "https://www.gstatic.com/iap/verify/public_key-jwk"
}

// Verifier checks passes and keeps provider keys in memory.
type Verifier struct {
	keyURL KeyURL
	client http.Client
	now    func() time.Time

	mu     sync.Mutex
	caches map[string]*keyCache
	wg     sync.WaitGroup
}

// NewVerifier returns a verifier. A nil keyURL uses DefaultKeyURL, a nil
// client uses http.DefaultClient, and a nil clock uses time.Now.
func NewVerifier(keyURL KeyURL, client *http.Client, now func() time.Time) *Verifier {
	if keyURL == nil {
		keyURL = DefaultKeyURL
	}
	if client == nil {
		client = http.DefaultClient
	}
	copied := *client
	copied.Timeout = fetchTimeout
	copied.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	if now == nil {
		now = time.Now
	}
	return &Verifier{keyURL: keyURL, client: copied, now: now, caches: map[string]*keyCache{}}
}

// Close waits for key fetches the verifier started in the background.
func (v *Verifier) Close() {
	v.wg.Wait()
}

type passClaims struct {
	jwt.Claims
	Email      string `json:"email"`
	CommonName string `json:"common_name"`
}

// Check checks values, the values of the provider's signed-pass header on one
// request. It never uses the unsigned user headers of either provider.
func (v *Verifier) Check(ctx context.Context, settings Settings, values []string) Result {
	if len(values) == 0 || (len(values) == 1 && values[0] == "") {
		return Result{Reason: "missing"}
	}
	if len(values) != 1 {
		return Result{Reason: "malformed"}
	}
	pass := values[0]
	if pass == "" {
		return Result{Reason: "missing"}
	}
	if len(pass) > maxPassBytes {
		return Result{Reason: "malformed"}
	}
	alg, issuer, err := providerFacts(settings)
	if err != nil {
		return Result{Reason: "malformed"}
	}
	signed, err := jose.ParseSignedCompact(pass, []jose.SignatureAlgorithm{alg})
	if err != nil || len(signed.Signatures) != 1 {
		return Result{Reason: "malformed"}
	}
	kid := signed.Signatures[0].Protected.KeyID
	if kid == "" {
		return Result{Reason: "malformed"}
	}
	keys, available := v.keys(ctx, settings, kid)
	if !available {
		return Result{Reason: "keys_unavailable"}
	}
	keys = providerKeys(keys, settings.Provider)
	payload, err := signed.Verify(keys)
	if err != nil {
		return Result{Reason: "bad_signature"}
	}
	var claims passClaims
	if err := json.Unmarshal(payload, &claims); err != nil {
		return Result{Reason: "malformed"}
	}
	if claims.Expiry == nil {
		return Result{Reason: "malformed"}
	}
	expected := jwt.Expected{Issuer: issuer, AnyAudience: jwt.Audience{settings.Audience}, Time: v.now()}
	if err := claims.ValidateWithLeeway(expected, clockSkew); err != nil {
		switch {
		case errors.Is(err, jwt.ErrInvalidAudience):
			return Result{Reason: "wrong_audience"}
		case errors.Is(err, jwt.ErrInvalidIssuer):
			return Result{Reason: "wrong_issuer"}
		case errors.Is(err, jwt.ErrExpired):
			return Result{Reason: "expired"}
		case errors.Is(err, jwt.ErrNotValidYet), errors.Is(err, jwt.ErrIssuedInTheFuture):
			return Result{Reason: "not_yet_valid"}
		default:
			return Result{Reason: "malformed"}
		}
	}
	subject := claims.Email
	if settings.Provider == cloudflareAccess && subject == "" {
		subject = claims.CommonName
	}
	if subject == "" {
		return Result{Reason: "malformed"}
	}
	return Result{Passed: true, Subject: subject, ExpiresAt: claims.Expiry.Time()}
}

func providerFacts(settings Settings) (jose.SignatureAlgorithm, string, error) {
	switch settings.Provider {
	case cloudflareAccess:
		return jose.RS256, "https://" + settings.TeamDomain, nil
	case googleIAP:
		return jose.ES256, "https://cloud.google.com/iap", nil
	default:
		return "", "", errors.New("unknown gateway provider")
	}
}

func providerKeys(in jose.JSONWebKeySet, provider string) jose.JSONWebKeySet {
	out := jose.JSONWebKeySet{Keys: make([]jose.JSONWebKey, 0, len(in.Keys))}
	for _, key := range in.Keys {
		if key.KeyID == "" || !key.Valid() || !key.IsPublic() {
			continue
		}
		switch provider {
		case cloudflareAccess:
			if _, ok := key.Key.(*rsa.PublicKey); ok {
				out.Keys = append(out.Keys, key)
			}
		case googleIAP:
			if _, ok := key.Key.(*ecdsa.PublicKey); ok {
				out.Keys = append(out.Keys, key)
			}
		}
	}
	return out
}

type keyCache struct {
	provider    string
	mu          sync.Mutex
	keys        jose.JSONWebKeySet
	successAt   time.Time
	lastFetch   time.Time
	inFlight    *keyFetch
	loggedError bool
}

type keyFetch struct {
	done chan struct{}
	keys jose.JSONWebKeySet
	err  error
}

func (v *Verifier) cacheFor(url, provider string) *keyCache {
	v.mu.Lock()
	cache := v.caches[url]
	if cache == nil {
		cache = &keyCache{provider: provider}
		v.caches[url] = cache
	}
	v.mu.Unlock()
	return cache
}

func (c *keyCache) snapshot() (jose.JSONWebKeySet, time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.keys, c.successAt
}

func usableKeys(keys jose.JSONWebKeySet, successAt, now time.Time) bool {
	return len(keys.Keys) > 0 && now.Before(successAt.Add(keysUsable))
}

func (v *Verifier) keys(ctx context.Context, settings Settings, kid string) (jose.JSONWebKeySet, bool) {
	url := v.keyURL(settings)
	if !strings.HasPrefix(url, "https://") {
		return jose.JSONWebKeySet{}, false
	}
	cache := v.cacheFor(url, settings.Provider)
	keys, successAt := cache.snapshot()
	now := v.now()
	usable := usableKeys(keys, successAt, now)
	providerSet := providerKeys(keys, settings.Provider)
	if usable && len(providerSet.Key(kid)) > 0 {
		if !now.Before(successAt.Add(fetchAgain)) {
			v.fetchInBackground(ctx, cache, url)
		}
		return keys, true
	}
	fetch, started, allowed := cache.beginFetch(now)
	if !allowed {
		// Another request may have finished its fetch since the snapshot above.
		keys, successAt = cache.snapshot()
		if usableKeys(keys, successAt, now) {
			return keys, true
		}
		return jose.JSONWebKeySet{}, false
	}
	if started {
		v.runFetch(ctx, cache, url, fetch)
	}
	select {
	case <-fetch.done:
	case <-ctx.Done():
		return jose.JSONWebKeySet{}, false
	}
	if fetch.err != nil {
		keys, successAt = cache.snapshot()
		if usableKeys(keys, successAt, v.now()) {
			return keys, true
		}
		return jose.JSONWebKeySet{}, false
	}
	return fetch.keys, true
}

func (v *Verifier) fetchInBackground(ctx context.Context, cache *keyCache, url string) {
	fetch, started, allowed := cache.beginFetch(v.now())
	if !started || !allowed {
		return
	}
	v.wg.Go(func() {
		v.runFetch(ctx, cache, url, fetch)
	})
}

func (c *keyCache) beginFetch(now time.Time) (*keyFetch, bool, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.inFlight != nil {
		return c.inFlight, false, true
	}
	if !c.lastFetch.IsZero() && now.Sub(c.lastFetch) < fetchLimited {
		return nil, false, false
	}
	c.lastFetch = now
	c.inFlight = &keyFetch{done: make(chan struct{})}
	return c.inFlight, true, true
}

func (v *Verifier) runFetch(ctx context.Context, cache *keyCache, url string, fetch *keyFetch) {
	fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), fetchTimeout)
	keys, err := v.fetchKeys(fetchCtx, url)
	cancel()
	// An answer without a key the provider signs with would lock everyone out.
	if err == nil && len(providerKeys(keys, cache.provider).Keys) == 0 {
		err = errors.New("key address answered no usable key")
	}
	logFailure := false
	cache.mu.Lock()
	if err == nil {
		cache.keys = keys
		cache.successAt = v.now()
		cache.loggedError = false
	} else if !cache.loggedError {
		cache.loggedError = true
		logFailure = true
	}
	cache.inFlight = nil
	fetch.keys = keys
	fetch.err = err
	cache.mu.Unlock()
	close(fetch.done)
	if logFailure {
		slog.WarnContext(ctx, "sign-in gateway keys could not be fetched", "event", "netaccess.gateway_keys_unavailable", "err", err)
	}
}

func (v *Verifier) fetchKeys(ctx context.Context, url string) (jose.JSONWebKeySet, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return jose.JSONWebKeySet{}, err
	}
	response, err := v.client.Do(request)
	if err != nil {
		return jose.JSONWebKeySet{}, err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return jose.JSONWebKeySet{}, fmt.Errorf("key address answered %s", response.Status)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxKeysBytes+1))
	if err != nil {
		return jose.JSONWebKeySet{}, err
	}
	if len(body) > maxKeysBytes {
		return jose.JSONWebKeySet{}, errors.New("key answer is too large")
	}
	var keys jose.JSONWebKeySet
	if err := json.Unmarshal(body, &keys); err != nil {
		return jose.JSONWebKeySet{}, err
	}
	return keys, nil
}
