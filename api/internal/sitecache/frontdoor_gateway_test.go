package sitecache_test

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/gofiber/fiber/v3/middleware/adaptor"
	"github.com/google/uuid"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/netaccess"
	"gocms/api/internal/netaccess/gateway"
	"gocms/api/internal/sitecache"
	"gocms/api/internal/testdb"
)

const frontdoorGatewayAudience = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func frontdoorGatewayVerifier(t *testing.T) (*gateway.Verifier, *rsa.PrivateKey, time.Time) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	set := jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &key.PublicKey, KeyID: "current", Algorithm: string(jose.RS256), Use: "sig"}}}
	raw, err := json.Marshal(set)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(raw)
	}))
	t.Cleanup(server.Close)
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	verifier := gateway.NewVerifier(func(gateway.Settings) string { return server.URL }, server.Client(), func() time.Time { return now })
	t.Cleanup(verifier.Close)
	return verifier, key, now
}

func frontdoorGatewayPass(t *testing.T, key *rsa.PrivateKey, now time.Time) string {
	t.Helper()
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: jose.JSONWebKey{Key: key, KeyID: "current"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	pass, err := jwt.Signed(signer).Claims(map[string]any{
		"iss":   "https://team.cloudflareaccess.com",
		"aud":   []string{frontdoorGatewayAudience},
		"exp":   now.Add(time.Hour).Unix(),
		"nbf":   now.Add(-time.Minute).Unix(),
		"email": "person@example.test",
	}).Serialize()
	if err != nil {
		t.Fatal(err)
	}
	return pass
}

func TestOAuthNetworkAccessGateway(t *testing.T) {
	pool := testdb.Open(t)
	store := netaccess.NewStore(pool, nil)
	gatewaySettings := netaccess.Gateway{Mode: "on", Provider: "cloudflare_access", TeamDomain: "team.cloudflareaccess.com", Audience: frontdoorGatewayAudience}
	_, err := store.SaveWithGateway(t.Context(), "off", nil, &gatewaySettings, uuid.Nil, uuid.Nil, "192.0.2.1", nil)
	if err != nil {
		t.Fatal(err)
	}
	follower := netaccess.NewFollower(store, nil)
	if err := follower.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	verifier, key, now := frontdoorGatewayVerifier(t)
	pass := frontdoorGatewayPass(t, key, now)
	counter := netaccess.NewCounter(pool)
	api := httpapi.New(httpapi.Deps{NetworkAccess: follower, NetworkGateway: verifier, NetworkAccessCounter: counter, NetworkKey: "network-test-key"})
	door, err := sitecache.NewApp(sitecache.Config{
		Origin: "http://renderer.invalid", APIOrigin: "http://api.invalid",
		OAuthAPITransport: sitecache.NewInProcessAPITransport(api), NetworkAccess: follower,
		NetworkGateway: verifier, NetworkAccessCounter: counter, NetworkKey: "network-test-key",
		Cache: sitecache.NewMemoryStore(1 << 20), Timeout: time.Second, TrustedProxies: []string{"192.0.2.1/32"},
	})
	if err != nil {
		t.Fatal(err)
	}
	handler := adaptor.FiberApp(door)
	send := func(path string, passes ...string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader("grant_type=nonsense"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("X-Forwarded-For", "192.0.2.9")
		for _, value := range passes {
			req.Header.Add("Cf-Access-Jwt-Assertion", value)
		}
		resp := httptest.NewRecorder()
		handler.ServeHTTP(resp, req)
		return resp
	}
	resp := send("/oauth/token")
	if resp.Code != 403 || !strings.Contains(resp.Body.String(), `"code":"gateway_required"`) || resp.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("missing pass = %d %s %v, want gateway_required", resp.Code, resp.Body.String(), resp.Header())
	}
	if strings.Contains(resp.Body.String(), "missing") {
		t.Fatalf("missing pass leaked its reason: %s", resp.Body.String())
	}
	resp = send("/oauth/token", pass)
	if resp.Code != 400 {
		t.Fatalf("good pass = %d %s, want the API's OAuth 400", resp.Code, resp.Body.String())
	}
	resp = send("/oauth/authorize")
	if resp.Code != 403 || !strings.HasPrefix(resp.Header().Get("Content-Type"), "text/html") || !strings.Contains(resp.Body.String(), "<h1>Company sign-in required</h1>") {
		t.Fatalf("authorize without a pass = %d %s, want the page for people", resp.Code, resp.Body.String())
	}
	resp = send("/.well-known/oauth-authorization-server")
	if resp.Code == 403 && strings.Contains(resp.Body.String(), `"code":"gateway_required"`) {
		t.Fatalf("OAuth metadata was covered by the gateway: %d %s", resp.Code, resp.Body.String())
	}
	if err := counter.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	var count, blocked int
	if err := pool.QueryRow(t.Context(), `SELECT count, blocked_count FROM network_access_attempts WHERE address = '192.0.2.9' AND kind = 'oauth' AND reason = 'gateway'`).Scan(&count, &blocked); err != nil {
		t.Fatal(err)
	}
	if count != 2 || blocked != 2 {
		t.Fatalf("gateway attempts = count %d blocked %d, want two blocked attempts counted once each", count, blocked)
	}
}
