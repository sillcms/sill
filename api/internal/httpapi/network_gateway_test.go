package httpapi_test

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/google/uuid"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/netaccess"
	"gocms/api/internal/netaccess/gateway"
	"gocms/api/internal/testdb"
)

const testGatewayAudience = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

type gatewayTestClock struct{ unix atomic.Int64 }

func (c *gatewayTestClock) now() time.Time      { return time.Unix(c.unix.Load(), 0).UTC() }
func (c *gatewayTestClock) add(d time.Duration) { c.unix.Add(int64(d / time.Second)) }

func newGatewayPassVerifier(t *testing.T) (*gateway.Verifier, *rsa.PrivateKey, time.Time, *gatewayTestClock) {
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
	clock := &gatewayTestClock{}
	clock.unix.Store(now.Unix())
	verifier := gateway.NewVerifier(func(gateway.Settings) string { return server.URL }, server.Client(), clock.now)
	t.Cleanup(verifier.Close)
	return verifier, key, now, clock
}

func signGatewayPass(t *testing.T, key *rsa.PrivateKey, now time.Time) string {
	t.Helper()
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: jose.JSONWebKey{Key: key, KeyID: "current"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	pass, err := jwt.Signed(signer).Claims(map[string]any{
		"iss":   "https://team.cloudflareaccess.com",
		"aud":   []string{testGatewayAudience},
		"exp":   now.Add(time.Hour).Unix(),
		"nbf":   now.Add(-time.Minute).Unix(),
		"email": "person@example.test",
	}).Serialize()
	if err != nil {
		t.Fatal(err)
	}
	return pass
}

func saveTestGatewayRule(t *testing.T, store *netaccess.Store, mode string, networks []netaccess.NetworkInput, gatewayMode string) netaccess.State {
	t.Helper()
	gatewaySettings := netaccess.Gateway{Mode: gatewayMode, Provider: "cloudflare_access", TeamDomain: "team.cloudflareaccess.com", Audience: testGatewayAudience}
	state, err := store.SaveWithGateway(t.Context(), mode, networks, &gatewaySettings, uuid.Nil, uuid.Nil, "192.0.2.1", nil)
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func TestNetworkAccessGatewayMiddleware(t *testing.T) {
	verifier, key, now, _ := newGatewayPassVerifier(t)
	pass := signGatewayPass(t, key, now)
	var store *netaccess.Store
	var follower *netaccess.Follower
	app, _ := newApp(t, trustEveryProxy, func(d *httpapi.Deps) {
		store = netaccess.NewStore(d.Pool, nil)
		saveTestGatewayRule(t, store, "off", nil, "on")
		follower = netaccess.NewFollower(store, nil)
		if err := follower.Refresh(t.Context()); err != nil {
			t.Fatal(err)
		}
		d.NetworkAccess = follower
		d.NetworkGateway = verifier
	})
	send := func(method, path, token string, passes ...string) (int, []byte, http.Header) {
		t.Helper()
		req := httptest.NewRequest(method, path, nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		for _, value := range passes {
			req.Header.Add("Cf-Access-Jwt-Assertion", value)
		}
		req.Header.Set("X-Forwarded-For", "192.0.2.9")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, body, resp.Header
	}

	status, body, header := send("GET", "/api/v1/admin/users", adminToken)
	if status != 403 || header.Get("Cache-Control") != "no-store" || !strings.Contains(string(body), `"code":"gateway_required"`) {
		t.Fatalf("missing pass = %d %s %v, want gateway_required", status, body, header)
	}
	if strings.Contains(string(body), "missing") || strings.Contains(string(body), "person@example.test") {
		t.Fatalf("missing pass leaked detail: %s", body)
	}
	status, body, _ = send("GET", "/api/v1/admin/users", adminToken, pass)
	if status != 200 {
		t.Fatalf("good pass = %d %s, want 200", status, body)
	}
	status, body, _ = send("GET", "/api/v1/admin/users", "", pass)
	if status != 401 {
		t.Fatalf("pass without credentials = %d %s, want 401: a pass must not sign anyone in", status, body)
	}
	req := httptest.NewRequest("GET", "/api/v1/admin/users", nil)
	req.Header.Set("Authorization", "Bearer "+adminToken)
	req.Header.Set("Cf-Access-Authenticated-User-Email", "person@example.test")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != 403 || !strings.Contains(string(body), `"code":"gateway_required"`) {
		t.Fatalf("unsigned email header = %d %s, want gateway_required", resp.StatusCode, body)
	}
	status, _, _ = send("GET", "/api/v1/admin/users", adminToken, pass, pass)
	if status != 403 {
		t.Fatalf("two pass headers = %d, want 403", status)
	}
	status, body, _ = send("POST", "/oauth/token", adminToken)
	if status != 403 || !strings.Contains(string(body), `"code":"gateway_required"`) {
		t.Fatalf("OAuth token without a pass = %d %s, want gateway_required", status, body)
	}
	status, body, _ = send("POST", "/oauth/token", adminToken, pass)
	if status == 403 && strings.Contains(string(body), `"code":"gateway_required"`) {
		t.Fatalf("OAuth token with a pass = %d %s, want the OAuth handler", status, body)
	}
	status, body, _ = send("POST", "/mcp", adminToken)
	if status != 403 || !strings.Contains(string(body), `"code":"gateway_required"`) {
		t.Fatalf("MCP without a pass = %d %s, want gateway_required", status, body)
	}
	status, body, _ = send("POST", "/mcp", adminToken, pass)
	if status == 403 && strings.Contains(string(body), `"code":"gateway_required"`) {
		t.Fatalf("MCP with a pass = %d %s, want the MCP handler", status, body)
	}
	status, _, _ = send("GET", "/healthz", "")
	if status != 200 {
		t.Fatalf("exception path = %d, want 200", status)
	}
}

func TestNetworkAccessGatewayWatchAndEnvironmentOff(t *testing.T) {
	verifier, key, now, _ := newGatewayPassVerifier(t)
	pass := signGatewayPass(t, key, now)
	for _, tt := range []struct {
		name string
		off  bool
		mode string
		want int
	}{
		{"watch lets a missing pass through", false, "watch", 200},
		{"environment off applies no gateway", true, "on", 200},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var store *netaccess.Store
			app, pool := newApp(t, trustEveryProxy, func(d *httpapi.Deps) {
				store = netaccess.NewStore(d.Pool, nil)
				saveTestGatewayRule(t, store, "off", nil, tt.mode)
				follower := netaccess.NewFollower(store, nil)
				if err := follower.Refresh(t.Context()); err != nil {
					t.Fatal(err)
				}
				d.NetworkAccess = follower
				d.NetworkAccessOff = tt.off
				d.NetworkGateway = verifier
				d.NetworkAccessCounter = netaccess.NewCounter(d.Pool)
			})
			req := httptest.NewRequest("GET", "/api/v1/admin/users", nil)
			req.Header.Set("Authorization", "Bearer "+adminToken)
			req.Header.Set("X-Forwarded-For", "192.0.2.9")
			resp, err := app.Test(req)
			if err != nil {
				t.Fatal(err)
			}
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != tt.want {
				t.Fatalf("missing pass = %d %s, want %d", resp.StatusCode, body, tt.want)
			}
			req = httptest.NewRequest("GET", "/api/v1/admin/users", nil)
			req.Header.Set("Authorization", "Bearer "+adminToken)
			req.Header.Set("Cf-Access-Jwt-Assertion", pass)
			req.Header.Set("X-Forwarded-For", "192.0.2.9")
			resp, err = app.Test(req)
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != 200 {
				t.Fatalf("good pass = %d, want 200", resp.StatusCode)
			}
			if tt.mode == "watch" && !tt.off {
				counter := netaccess.NewCounter(pool)
				_ = counter
			}
		})
	}
}

func TestEventStreamKeepsToItsGatewayPass(t *testing.T) {
	verifier, key, now, clock := newGatewayPassVerifier(t)
	pass := signGatewayPass(t, key, now)
	pool := testdb.Open(t)
	store := netaccess.NewStore(pool, nil)
	saveTestGatewayRule(t, store, "off", nil, "on")
	follower := netaccess.NewFollower(store, nil)
	if err := follower.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	app, _ := newAppWithPool(t, pool, func(d *httpapi.Deps) {
		d.NetworkAccess = follower
		d.NetworkGateway = verifier
		d.EventHeartbeat = 25 * time.Millisecond
		d.EventMaxLifetime = 5 * time.Second
	})
	base := eventServer(t, app)
	_, msgs := openEvents(t, base, eventHeader("Authorization", "Bearer "+adminToken, "Cf-Access-Jwt-Assertion", pass))
	nextSSE(t, msgs) // retry
	nextSSE(t, msgs) // connected

	clock.add(91 * time.Minute)
	select {
	case m, ok := <-msgs:
		if !ok {
			return
		}
		t.Fatalf("stream sent %+v after the pass expired", m)
	case <-time.After(2 * time.Second):
	}
	t.Fatal("stream stayed open after the pass it opened with expired")
}
