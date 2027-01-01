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
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"gocms/api/internal/auth"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/netaccess"
	"gocms/api/internal/netaccess/gateway"
	"gocms/api/internal/netaccess/subjects"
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
	return signGatewayPassForAudience(t, key, now, testGatewayAudience)
}

func signGatewayPassForAudience(t *testing.T, key *rsa.PrivateKey, now time.Time, audience string) string {
	t.Helper()
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: jose.JSONWebKey{Key: key, KeyID: "current"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	pass, err := jwt.Signed(signer).Claims(map[string]any{
		"iss":   "https://team.cloudflareaccess.com",
		"aud":   []string{audience},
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

func TestNetworkAccessGatewayUnavailable(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	pass := signGatewayPass(t, key, now)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer server.Close()
	verifier := gateway.NewVerifier(func(gateway.Settings) string { return server.URL }, server.Client(), func() time.Time { return now })
	defer verifier.Close()
	var store *netaccess.Store
	app, _ := newApp(t, func(d *httpapi.Deps) {
		store = netaccess.NewStore(d.Pool, nil)
		saveTestGatewayRule(t, store, "off", nil, "on")
		follower := netaccess.NewFollower(store, nil)
		if err := follower.Refresh(t.Context()); err != nil {
			t.Fatal(err)
		}
		d.NetworkAccess = follower
		d.NetworkGateway = verifier
	})
	req := httptest.NewRequest("GET", "/api/v1/admin/users", nil)
	req.Header.Set("Authorization", "Bearer "+adminToken)
	req.Header.Set("Cf-Access-Jwt-Assertion", pass)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != 503 || !strings.Contains(string(body), `"code":"gateway_unavailable"`) || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("unfetchable keys = %d %s %v, want gateway_unavailable", resp.StatusCode, body, resp.Header)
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
			var counter *netaccess.Counter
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
				counter = netaccess.NewCounter(d.Pool)
				d.NetworkAccessCounter = counter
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
				if err := counter.Flush(t.Context()); err != nil {
					t.Fatal(err)
				}
				var count, blocked int
				if err := pool.QueryRow(t.Context(), `SELECT count, blocked_count FROM network_access_attempts WHERE reason = 'gateway'`).Scan(&count, &blocked); err != nil {
					t.Fatal(err)
				}
				if count != 1 || blocked != 0 {
					t.Fatalf("watch gateway count/blocked = %d/%d, want 1/0", count, blocked)
				}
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

func gatewayCookieCall(t *testing.T, app *fiber.App, method, path, cookie, body, pass string) (int, []byte) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(auth.CSRFHeader, "1")
	req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: cookie})
	if pass != "" {
		req.Header.Set("Cf-Access-Jwt-Assertion", pass)
	}
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, out
}

func TestNetworkAccessGatewaySaveAndConfirmNeedTheNewPass(t *testing.T) {
	verifier, key, now, _ := newGatewayPassVerifier(t)
	pass := signGatewayPass(t, key, now)
	var store *netaccess.Store
	app, pool := newApp(t, func(d *httpapi.Deps) {
		store = netaccess.NewStore(d.Pool, nil)
		d.NetworkAccessStore = store
		d.NetworkGateway = verifier
	})
	_, _, cookie := passwordUser(t, app, pool, auth.RoleAdministrator)
	const base = "/api/v1/admin/security/network-access"
	body := `{"mode":"off","networks":[],"gateway":{"mode":"on","provider":"cloudflare_access","team_domain":"team.cloudflareaccess.com","audience":"` + testGatewayAudience + `"}}`
	status, out := gatewayCookieCall(t, app, http.MethodPut, base, cookie, body, "")
	if status != 422 || !strings.Contains(string(out), `"code":"gateway_pass_missing"`) || !strings.Contains(string(out), `"reason":"missing"`) {
		t.Fatalf("save without a pass = %d %s, want gateway_pass_missing missing", status, out)
	}
	if rows := countRows(t, pool, `SELECT count(*) FROM network_access`); rows != 0 {
		t.Fatalf("save without a pass wrote %d network access rows", rows)
	}
	status, out = gatewayCookieCall(t, app, http.MethodPut, base, cookie, body, pass)
	if status != 200 || !strings.Contains(string(out), `"confirm_by"`) || !strings.Contains(string(out), `"gateway":{"mode":"on"`) {
		t.Fatalf("save with the new pass = %d %s, want an unconfirmed gateway rule", status, out)
	}
	var saved struct {
		Data netaccess.State `json:"data"`
	}
	if err := json.Unmarshal(out, &saved); err != nil {
		t.Fatal(err)
	}
	confirm := `{"version":"` + saved.Data.Version.String() + `"}`
	status, out = gatewayCookieCall(t, app, http.MethodPost, base+"/confirm", cookie, confirm, "")
	if status != 422 || !strings.Contains(string(out), `"reason":"missing"`) {
		t.Fatalf("confirm without a pass = %d %s, want gateway_pass_missing missing", status, out)
	}
	status, out = gatewayCookieCall(t, app, http.MethodPost, base+"/confirm", cookie, confirm, pass)
	if err := json.Unmarshal(out, &saved); err != nil {
		t.Fatal(err)
	}
	if status != 200 || saved.Data.ConfirmBy != nil {
		t.Fatalf("confirm with the new pass = %d %s, want confirmed", status, out)
	}
}

func TestNetworkAccessGatewaySaveKeepsItAndRejectsTheOldPass(t *testing.T) {
	verifier, key, now, _ := newGatewayPassVerifier(t)
	oldAudience := testGatewayAudience
	newAudience := "ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff"
	oldPass := signGatewayPassForAudience(t, key, now, oldAudience)
	newPass := signGatewayPassForAudience(t, key, now, newAudience)
	var store *netaccess.Store
	app, pool := newApp(t, func(d *httpapi.Deps) {
		store = netaccess.NewStore(d.Pool, nil)
		d.NetworkAccessStore = store
		d.NetworkGateway = verifier
	})
	_, _, cookie := passwordUser(t, app, pool, auth.RoleAdministrator)
	gatewaySettings := netaccess.Gateway{Mode: "on", Provider: "cloudflare_access", TeamDomain: "team.cloudflareaccess.com", Audience: oldAudience}
	initial, err := store.SaveWithGateway(t.Context(), "off", nil, &gatewaySettings, uuid.Nil, uuid.Nil, "192.0.2.1", nil)
	if err != nil {
		t.Fatal(err)
	}
	const base = "/api/v1/admin/security/network-access"
	changed := `{"mode":"off","networks":[],"version":"` + initial.Version.String() + `","gateway":{"mode":"on","provider":"cloudflare_access","team_domain":"team.cloudflareaccess.com","audience":"` + newAudience + `"}}`
	status, out := gatewayCookieCall(t, app, http.MethodPut, base, cookie, changed, oldPass)
	if status != 422 || !strings.Contains(string(out), `"code":"gateway_pass_missing"`) || !strings.Contains(string(out), `"reason":"wrong_audience"`) {
		t.Fatalf("save with only the old pass = %d %s, want wrong_audience", status, out)
	}
	status, out = gatewayCookieCall(t, app, http.MethodPut, base, cookie, changed, newPass)
	if status != 200 {
		t.Fatalf("save with the new pass = %d %s, want 200", status, out)
	}
	var saved struct {
		Data netaccess.State `json:"data"`
	}
	if err := json.Unmarshal(out, &saved); err != nil {
		t.Fatal(err)
	}
	withoutGateway := `{"mode":"off","networks":[],"version":"` + saved.Data.Version.String() + `"}`
	status, out = gatewayCookieCall(t, app, http.MethodPut, base, cookie, withoutGateway, newPass)
	if status != 200 || !strings.Contains(string(out), `"audience":"`+newAudience+`"`) {
		t.Fatalf("PUT without gateway = %d %s, want the gateway kept", status, out)
	}
}

func TestNetworkAccessGatewayCheckRoute(t *testing.T) {
	verifier, key, now, _ := newGatewayPassVerifier(t)
	pass := signGatewayPass(t, key, now)
	app, pool := newApp(t, func(d *httpapi.Deps) {
		d.NetworkGateway = verifier
		d.NetworkAccessStore = netaccess.NewStore(d.Pool, nil)
	})
	const path = "/api/v1/admin/security/network-access/gateway/check"
	body := `{"provider":"cloudflare_access","team_domain":"team.cloudflareaccess.com","audience":"` + testGatewayAudience + `"}`
	send := func(passValue string) (int, []byte) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+adminToken)
		if passValue != "" {
			req.Header.Set("Cf-Access-Jwt-Assertion", passValue)
		}
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		out, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, out
	}
	status, out := send("")
	if status != 200 || !strings.Contains(string(out), `"passed":false`) || !strings.Contains(string(out), `"reason":"missing"`) || !strings.Contains(string(out), `"subject":""`) {
		t.Fatalf("check without a pass = %d %s", status, out)
	}
	status, out = send(pass)
	if status != 200 || !strings.Contains(string(out), `"passed":true`) || !strings.Contains(string(out), `"subject":"person@example.test"`) {
		t.Fatalf("check with a pass = %d %s", status, out)
	}
	for i := 0; i < 8; i++ {
		status, out = send("")
		if status != 200 {
			t.Fatalf("check %d = %d %s, want 200", i+3, status, out)
		}
	}
	status, out = send("")
	if status != 429 {
		t.Fatalf("eleventh check = %d %s, want the ten-in-ten-minutes limit", status, out)
	}
	authStore := auth.NewStore(pool)
	user := testdb.User(t, pool, "administrator")
	scopedToken, _, err := authStore.IssueToken(t.Context(), user, auth.Credential{}, auth.NewToken{Name: "scoped", Scopes: []string{string(auth.CapSettingsManage)}})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+scopedToken)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	out, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != 403 || !strings.Contains(string(out), "scoped tokens") {
		t.Fatalf("scoped token check = %d %s, want a scoped-token refusal", resp.StatusCode, out)
	}
}

func TestNetworkAccessGatewayAndNetworkBothOn(t *testing.T) {
	verifier, key, now, _ := newGatewayPassVerifier(t)
	pass := signGatewayPass(t, key, now)
	var store *netaccess.Store
	app, _ := newApp(t, trustEveryProxy, func(d *httpapi.Deps) {
		store = netaccess.NewStore(d.Pool, nil)
		saveTestGatewayRule(t, store, "on", []netaccess.NetworkInput{{ID: "office", Name: "Office", Range: "192.0.2.0/24", Use: "all"}}, "on")
		follower := netaccess.NewFollower(store, nil)
		if err := follower.Refresh(t.Context()); err != nil {
			t.Fatal(err)
		}
		d.NetworkAccess = follower
		d.NetworkGateway = verifier
	})
	for _, tt := range []struct {
		name, address, pass, code string
		want                      int
	}{
		{"inside with a pass", "192.0.2.9", pass, "", 200},
		{"inside without a pass", "192.0.2.9", "", "gateway_required", 403},
		{"outside with a pass", "198.51.100.9", pass, "network_not_allowed", 403},
		{"outside without a pass", "198.51.100.9", "", "network_not_allowed", 403},
	} {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest("GET", "/api/v1/admin/users", nil)
			req.Header.Set("Authorization", "Bearer "+adminToken)
			req.Header.Set("X-Forwarded-For", tt.address)
			if tt.pass != "" {
				req.Header.Set("Cf-Access-Jwt-Assertion", tt.pass)
			}
			resp, err := app.Test(req)
			if err != nil {
				t.Fatal(err)
			}
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != tt.want {
				t.Fatalf("status = %d %s, want %d", resp.StatusCode, body, tt.want)
			}
			if tt.code != "" && !strings.Contains(string(body), `"code":"`+tt.code+`"`) {
				t.Fatalf("body = %s, want code %s", body, tt.code)
			}
		})
	}
}

func TestNetworkAccessOffLooksUpNobody(t *testing.T) {
	var lookups atomic.Int64
	app, _ := newApp(t, func(d *httpapi.Deps) {
		follower := netaccess.NewFollower(netaccess.NewStore(d.Pool, nil), nil)
		if err := follower.Refresh(t.Context()); err != nil {
			t.Fatal(err)
		}
		d.NetworkAccess = follower
		d.NetworkAccessSubjects = subjects.New(d.Auth, nil)
		d.NetworkAccessSubjects.Now = func() time.Time { lookups.Add(1); return time.Now() }
	})
	if status, body := request(t, app, "GET", "/api/v1/admin/users", adminToken, ""); status != 200 {
		t.Fatalf("request = %d %s", status, body)
	}
	if got := lookups.Load(); got != 0 {
		t.Fatalf("names looked up = %d, want none while the rule is off", got)
	}
}

func TestOAuthAuthorizeShowsAPageWhenTheGatewayRefuses(t *testing.T) {
	verifier, _, _, _ := newGatewayPassVerifier(t)
	app, _ := newApp(t, func(d *httpapi.Deps) {
		store := netaccess.NewStore(d.Pool, nil)
		saveTestGatewayRule(t, store, "off", nil, "on")
		follower := netaccess.NewFollower(store, nil)
		if err := follower.Refresh(t.Context()); err != nil {
			t.Fatal(err)
		}
		d.NetworkAccess = follower
		d.NetworkGateway = verifier
	})
	resp, err := app.Test(httptest.NewRequest("GET", "/oauth/authorize", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 403 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") || !strings.Contains(string(body), "<h1>Company sign-in required</h1>") || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("authorize = %d %v %s, want the page", resp.StatusCode, resp.Header, body)
	}
}

func TestNetworkAccessGatewaySaveNeedsThePassWhileSwitchedOffHere(t *testing.T) {
	verifier, key, now, _ := newGatewayPassVerifier(t)
	pass := signGatewayPass(t, key, now)
	app, pool := newApp(t, func(d *httpapi.Deps) {
		d.NetworkAccessStore = netaccess.NewStore(d.Pool, nil)
		d.NetworkGateway = verifier
		d.NetworkAccessOff = true
	})
	_, _, cookie := passwordUser(t, app, pool, auth.RoleAdministrator)
	const base = "/api/v1/admin/security/network-access"
	body := `{"mode":"off","networks":[],"gateway":{"mode":"on","provider":"cloudflare_access","team_domain":"team.cloudflareaccess.com","audience":"` + testGatewayAudience + `"}}`
	status, out := gatewayCookieCall(t, app, http.MethodPut, base, cookie, body, "")
	if status != 422 || !strings.Contains(string(out), `"code":"gateway_pass_missing"`) {
		t.Fatalf("save without a pass = %d %s, want gateway_pass_missing: servers without the off setting apply it at once", status, out)
	}
	status, out = gatewayCookieCall(t, app, http.MethodPut, base, cookie, body, pass)
	if status != 200 {
		t.Fatalf("save with a pass = %d %s, want 200", status, out)
	}
	var saved struct {
		Data netaccess.State `json:"data"`
	}
	if err := json.Unmarshal(out, &saved); err != nil {
		t.Fatal(err)
	}
	status, out = gatewayCookieCall(t, app, http.MethodPut, base, cookie, `{"mode":"off","networks":[],"gateway":{"mode":"off"},"version":"`+saved.Data.Version.String()+`"}`, "")
	if status != 200 {
		t.Fatalf("turn the gateway off without a pass = %d %s, want the way back to work", status, out)
	}
}

func TestNetworkAccessGatewayMovesToAnotherApplicationThroughWatch(t *testing.T) {
	verifier, key, now, _ := newGatewayPassVerifier(t)
	newAudience := strings.Repeat("f", 64)
	oldPass := signGatewayPass(t, key, now)
	newPass := signGatewayPassForAudience(t, key, now, newAudience)
	var store *netaccess.Store
	var follower *netaccess.Follower
	app, pool := newApp(t, func(d *httpapi.Deps) {
		store = netaccess.NewStore(d.Pool, nil)
		follower = netaccess.NewFollower(store, nil)
		d.NetworkAccessStore = store
		d.NetworkAccess = follower
		d.NetworkGateway = verifier
		if err := follower.Refresh(t.Context()); err != nil {
			t.Fatal(err)
		}
	})
	_, _, cookie := passwordUser(t, app, pool, auth.RoleAdministrator)
	initial := saveTestGatewayRule(t, store, "off", nil, "on")
	if err := follower.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	put := func(version uuid.UUID, mode, audience, pass string) (int, string, uuid.UUID) {
		t.Helper()
		body := `{"mode":"off","networks":[],"version":"` + version.String() + `","gateway":{"mode":"` + mode + `","provider":"cloudflare_access","team_domain":"team.cloudflareaccess.com","audience":"` + audience + `"}}`
		status, out := gatewayCookieCall(t, app, http.MethodPut, "/api/v1/admin/security/network-access", cookie, body, pass)
		var saved struct {
			Data netaccess.State `json:"data"`
		}
		if status == 200 {
			if err := json.Unmarshal(out, &saved); err != nil {
				t.Fatal(err)
			}
		}
		return status, string(out), saved.Data.Version
	}
	if status, out, _ := put(initial.Version, "on", newAudience, oldPass); status != 422 || !strings.Contains(out, `"reason":"wrong_audience"`) {
		t.Fatalf("straight to the new application = %d %s, want wrong_audience", status, out)
	}
	status, out, version := put(initial.Version, "watch", testGatewayAudience, oldPass)
	if status != 200 {
		t.Fatalf("watch with the old pass = %d %s", status, out)
	}
	if status, out, _ = put(version, "on", newAudience, newPass); status != 200 {
		t.Fatalf("the new application with its pass = %d %s", status, out)
	}
	if status, out := gatewayCookieCall(t, app, http.MethodGet, "/api/v1/admin/security/network-access", cookie, "", oldPass); status != 403 {
		t.Fatalf("old pass after the move = %d %s, want 403", status, out)
	}
}

// Every new team name makes Sill fetch keys from another address, so trying
// them by saving counts like trying them with the check.
func TestNetworkAccessGatewaySaveSharesTheCheckLimit(t *testing.T) {
	verifier, key, now, _ := newGatewayPassVerifier(t)
	pass := signGatewayPass(t, key, now)
	app, pool := newApp(t, func(d *httpapi.Deps) {
		d.NetworkAccessStore = netaccess.NewStore(d.Pool, nil)
		d.NetworkGateway = verifier
	})
	_, _, cookie := passwordUser(t, app, pool, auth.RoleAdministrator)
	const base = "/api/v1/admin/security/network-access"
	settings := `"provider":"cloudflare_access","team_domain":"team.cloudflareaccess.com","audience":"` + testGatewayAudience + `"`
	for i := range 9 {
		if status, out := gatewayCookieCall(t, app, http.MethodPost, base+"/gateway/check", cookie, "{"+settings+"}", ""); status != 200 {
			t.Fatalf("check %d = %d %s", i+1, status, out)
		}
	}
	on := `{"mode":"off","networks":[],"gateway":{"mode":"on",` + settings + `}}`
	status, out := gatewayCookieCall(t, app, http.MethodPut, base, cookie, on, pass)
	if status != 200 {
		t.Fatalf("the tenth try = %d %s, want it saved", status, out)
	}
	var saved struct {
		Data netaccess.State `json:"data"`
	}
	if err := json.Unmarshal(out, &saved); err != nil {
		t.Fatal(err)
	}
	version := `"version":"` + saved.Data.Version.String() + `"`
	other := `{"mode":"off","networks":[],` + version + `,"gateway":{"mode":"on",` + strings.Replace(settings, `"team.`, `"other.`, 1) + `}}`
	// Storing it as watch first would only split the same try in two.
	for _, mode := range []string{"on", "watch", "off"} {
		try := strings.Replace(other, `"gateway":{"mode":"on"`, `"gateway":{"mode":"`+mode+`"`, 1)
		if status, out = gatewayCookieCall(t, app, http.MethodPut, base, cookie, try, pass); status != 429 {
			t.Fatalf("another gateway stored as %s after ten tries = %d %s, want the limit", mode, status, out)
		}
	}
	// The gateway in force is no new address: its rule can still be changed.
	same := `{"mode":"watch","networks":[],` + version + `}`
	if status, out = gatewayCookieCall(t, app, http.MethodPut, base, cookie, same, pass); status != 200 {
		t.Fatalf("a change beside the same gateway = %d %s, want 200", status, out)
	}
	if err := json.Unmarshal(out, &saved); err != nil {
		t.Fatal(err)
	}
	gone := `{"mode":"watch","networks":[],"version":"` + saved.Data.Version.String() + `","gateway":{"mode":"off"}}`
	if status, out = gatewayCookieCall(t, app, http.MethodPut, base, cookie, gone, ""); status != 200 {
		t.Fatalf("removing the gateway = %d %s, want 200 whatever the limit", status, out)
	}
	var name string
	if err := pool.QueryRow(t.Context(), `SELECT object_name FROM audit_log WHERE action = 'network_access.changed' ORDER BY created_at, id LIMIT 1`).Scan(&name); err != nil {
		t.Fatal(err)
	}
	if want := "networks off, gateway on (team.cloudflareaccess.com " + testGatewayAudience + ")"; name != want {
		t.Fatalf("audit name = %q, want %q", name, want)
	}
}
