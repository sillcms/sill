package httpapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"gocms/api/internal/auth"
	"gocms/api/internal/config"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/netaccess"
	"gocms/api/internal/netaccess/subjects"
	"gocms/api/internal/testdb"
)

type networkAccessQueryCount struct{ atomic.Int64 }

func (q *networkAccessQueryCount) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	q.Add(1)
	return ctx
}

func (q *networkAccessQueryCount) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

type networkAccessStateQueries struct{ atomic.Int64 }

func (q *networkAccessStateQueries) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if strings.Contains(data.SQL, "network_access") && !strings.Contains(data.SQL, "network_access_attempts") {
		q.Add(1)
	}
	return ctx
}

func (q *networkAccessStateQueries) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {
}

func TestNetworkAccessRefusesBeforeCredentials(t *testing.T) {
	pool := testdb.Open(t)
	store := netaccess.NewStore(pool, nil)
	_, err := store.Save(t.Context(), "on", []netaccess.NetworkInput{{ID: "office", Name: "Office", Range: "192.0.2.0/24", Use: "all"}}, uuid.Nil, uuid.Nil, "192.0.2.1", nil)
	if err != nil {
		t.Fatal(err)
	}
	follower := netaccess.NewFollower(store, nil)
	app, _ := newAppWithPool(t, pool, func(d *httpapi.Deps) { d.NetworkAccess = follower })
	resp, err := app.Test(httptest.NewRequest("GET", "/api/v1/admin/users", nil))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != 503 {
		t.Fatalf("uninitialized status = %d", resp.StatusCode)
	}
	if err := follower.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{
		"/api/v1/admin/users", "/api/v1/admin/login", "/API/V1/ADMIN/login", "/api/v1/admin/login/",
		"/api//v1/admin/login", "/api/v1/%61dmin/login", "/mcp", "/MCP/", "/oauth/token", "/oauth/authorize",
		"/api/v1/admin/entries/..%2f..%2f..%2f..%2fhealthz",
	} {
		t.Run(path, func(t *testing.T) {
			req := httptest.NewRequest("POST", path, strings.NewReader(`{"password":"secret"}`))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer invalid")
			req.Header.Set("X-Forwarded-For", "192.0.2.1")
			req.Header.Set("X-Sill-Network-Checked", "true")
			resp, err := app.Test(req)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = resp.Body.Close() }()
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode != 403 || resp.Header.Get("Cache-Control") != "no-store" {
				t.Fatalf("status = %d, headers = %v, body = %s", resp.StatusCode, resp.Header, body)
			}
			if path == "/oauth/authorize" {
				text := strings.ToLower(string(body))
				if !strings.Contains(resp.Header.Get("Content-Type"), "text/html") || strings.Contains(text, "<script") || strings.Contains(text, "<style") || strings.Contains(text, "style=") {
					t.Fatalf("OAuth page type %q body %s, want plain HTML without inline script or style", resp.Header.Get("Content-Type"), body)
				}
			} else if !strings.Contains(string(body), `"code":"network_not_allowed"`) || !strings.Contains(string(body), `"address":"0.0.0.0"`) {
				t.Fatalf("body = %s, want network_not_allowed with the caller's address", body)
			}
			if strings.Contains(string(body), "Office") || strings.Contains(string(body), "secret") {
				t.Fatalf("private detail in %s", body)
			}
		})
	}
}

func TestTokenNetworkDoesNotAdmitBrowserCredentials(t *testing.T) {
	var store *netaccess.Store
	var follower *netaccess.Follower
	app, pool := newApp(t, func(d *httpapi.Deps) {
		store = netaccess.NewStore(d.Pool, nil)
		follower = netaccess.NewFollower(store, nil)
		if err := follower.Refresh(t.Context()); err != nil {
			t.Fatal(err)
		}
		d.NetworkAccess = follower
	})
	personWithPassword(t, pool, "browser@example.test")
	cookie := sessionCookie(t, login(t, app, "browser@example.test", sessionPassword))
	_, err := store.Save(t.Context(), "on", []netaccess.NetworkInput{
		{ID: "office", Name: "Office", Range: "192.0.2.0/24", Use: "all"},
		{ID: "tokens", Name: "Tokens", Range: "0.0.0.0/32", Use: "tokens"},
	}, uuid.Nil, uuid.Nil, "192.0.2.1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := follower.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		method, path, body string
		want               int
	}{
		{"GET", "/api/v1/admin/users", "", 401},
		{"GET", "/oauth/authorize", "", 403},
		{"POST", "/api/v1/admin/session", `{"email":"browser@example.test","password":"correct horse battery"}`, 403},
	} {
		req := httptest.NewRequest(tt.method, tt.path, strings.NewReader(tt.body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer invalid")
		req.Header.Set(auth.CSRFHeader, "1")
		req.AddCookie(cookie)
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != tt.want {
			t.Errorf("%s: status %d, want %d", tt.path, resp.StatusCode, tt.want)
		}
	}
}

func TestNetworkAccessEnvironment(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://localhost/test")
	for _, tt := range []struct {
		value      string
		off, valid bool
	}{{"", false, true}, {"off", true, true}, {"on", false, false}, {"OFF", false, false}} {
		t.Run(tt.value, func(t *testing.T) {
			t.Setenv("ADMIN_NETWORK_ACCESS", tt.value)
			cfg, err := config.Load()
			if (err == nil) != tt.valid {
				t.Fatalf("Load = %v, want valid %v", err, tt.valid)
			}
			if err == nil && cfg.AdminNetworkAccessOff != tt.off {
				t.Fatalf("off = %v, want %v", cfg.AdminNetworkAccessOff, tt.off)
			}
		})
	}
}

// The admin reads networks as a list, so an empty one must not become null.
func TestConfiguredRuleWithoutNetworksAnswersAnEmptyList(t *testing.T) {
	rule, err := netaccess.ParseRule([]byte("version: 1\nmode: watch\n"), nil)
	if err != nil {
		t.Fatal(err)
	}
	app, _ := newApp(t, func(d *httpapi.Deps) {
		d.NetworkAccessStore = netaccess.NewStore(d.Pool, nil)
		d.NetworkAccess = netaccess.NewConfiguredFollower(d.NetworkAccessStore, nil, rule)
		d.NetworkAccessCounter = netaccess.NewCounter(d.Pool)
	})
	status, body := request(t, app, "GET", "/api/v1/admin/security/network-access", adminToken, "")
	if status != 200 || !strings.Contains(string(body), `"networks":[]`) {
		t.Fatalf("read = %d %s, want an empty list of networks", status, body)
	}
}

func TestNetworkAccessFromConfiguration(t *testing.T) {
	seed := testdb.Open(t)
	storedStore := netaccess.NewStore(seed, nil)
	_, err := storedStore.Save(t.Context(), "on", []netaccess.NetworkInput{{ID: "stored", Name: "Stored", Range: "198.51.100.0/24", Use: "all"}}, uuid.Nil, uuid.Nil, "198.51.100.2", nil)
	if err != nil {
		t.Fatal(err)
	}
	rule, err := netaccess.ParseRule([]byte("version: 1\nmode: on\nnetworks:\n  - name: Office\n    range: 203.0.113.0/28\n"), nil)
	if err != nil {
		t.Fatal(err)
	}
	cfg := seed.Config().Copy()
	var ruleQueries networkAccessStateQueries
	cfg.ConnConfig.Tracer = &ruleQueries
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	counter := netaccess.NewCounter(pool)
	var store *netaccess.Store
	var follower *netaccess.Follower
	app, _ := newAppWithPool(t, pool, trustEveryProxy, func(d *httpapi.Deps) {
		store = netaccess.NewStore(d.Pool, nil)
		follower = netaccess.NewConfiguredFollower(store, nil, rule)
		d.NetworkAccess = follower
		d.NetworkAccessStore = store
		d.NetworkAccessCounter = counter
	})
	personWithPassword(t, pool, "configured-network@example.test")
	if _, err := pool.Exec(t.Context(), `UPDATE users SET role = 'administrator' WHERE email = 'configured-network@example.test'`); err != nil {
		t.Fatal(err)
	}
	send := func(method, path, address, token string, cookie *http.Cookie, body string) (int, []byte) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if cookie != nil {
			req.AddCookie(cookie)
		}
		req.Header.Set(auth.CSRFHeader, "1")
		req.Header.Set("X-Forwarded-For", address)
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

	loginReq := httptest.NewRequest("POST", "/api/v1/admin/session", strings.NewReader(`{"email":"configured-network@example.test","password":"`+sessionPassword+`"}`))
	loginReq.Header.Set("Content-Type", "application/json")
	loginReq.Header.Set(auth.CSRFHeader, "1")
	loginReq.Header.Set("X-Forwarded-For", "203.0.113.5")
	loginResp, err := app.Test(loginReq)
	if err != nil {
		t.Fatal(err)
	}
	if loginResp.StatusCode != 200 {
		body, _ := io.ReadAll(loginResp.Body)
		_ = loginResp.Body.Close()
		t.Fatalf("login from the configured network = %d %s", loginResp.StatusCode, body)
	}
	cookie := sessionCookie(t, loginResp)
	_ = loginResp.Body.Close()

	for _, tt := range []struct {
		name, address string
		want          int
	}{
		{"allowed inside the configured rule", "203.0.113.5", 200},
		{"refused outside it though the stored rule allows the address", "198.51.100.5", 403},
	} {
		t.Run(tt.name, func(t *testing.T) {
			status, body := send("GET", "/api/v1/admin/users", tt.address, adminToken, nil, "")
			if status != tt.want {
				t.Fatalf("/users from %s = %d %s, want %d", tt.address, status, body, tt.want)
			}
		})
	}

	ruleQueries.Store(0)
	status, body := send("GET", "/api/v1/admin/security/network-access", "203.0.113.5", adminToken, nil, "")
	if status != 200 {
		t.Fatalf("read = %d %s", status, body)
	}
	for _, want := range []string{`"source":"configuration"`, `"mode":"on"`, `"name":"Office"`, `"id":"203.0.113.0/28/all"`, `"last_used_at":null`} {
		if !strings.Contains(string(body), want) {
			t.Errorf("read body %s, missing %s", body, want)
		}
	}
	status, body = send("POST", "/api/v1/admin/security/network-access/check", "203.0.113.5", adminToken, nil, `{"address":"198.51.100.5"}`)
	if status != 200 || !strings.Contains(string(body), `"allowed_for_people":false`) || !strings.Contains(string(body), `"allowed_for_tokens":false`) {
		t.Fatalf("check outside = %d %s, want both refused", status, body)
	}
	status, body = send("POST", "/api/v1/admin/security/network-access/check", "203.0.113.5", adminToken, nil, `{"address":"203.0.113.6"}`)
	if status != 200 || !strings.Contains(string(body), `"allowed_for_people":true`) || !strings.Contains(string(body), `"allowed_for_tokens":true`) {
		t.Fatalf("check inside = %d %s, want both allowed", status, body)
	}
	if err := counter.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := ruleQueries.Load(); got != 0 {
		t.Fatalf("reading, checking and counting through the configured rule ran %d network rule queries, want 0", got)
	}

	status, body = send("GET", "/api/v1/admin/security/network-access/blocked", "203.0.113.5", adminToken, nil, "")
	if status != 200 {
		t.Fatalf("blocked = %d %s, want 200", status, body)
	}
	for _, tt := range []struct{ method, path, body string }{
		{"PUT", "/api/v1/admin/security/network-access", `{"mode":"off","networks":[]}`},
		{"POST", "/api/v1/admin/security/network-access/confirm", `{"version":"` + uuid.NewString() + `"}`},
	} {
		status, body = send(tt.method, tt.path, "203.0.113.5", "", cookie, tt.body)
		if status != 409 || !strings.Contains(string(body), `"code":"network_access_configured"`) || !strings.Contains(string(body), "ADMIN_NETWORK_ACCESS") {
			t.Fatalf("%s %s = %d %s, want network_access_configured", tt.method, tt.path, status, body)
		}
	}

	storedFollower := netaccess.NewFollower(store, nil)
	if err := storedFollower.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	storedApp, _ := newAppWithPool(t, pool, trustEveryProxy, func(d *httpapi.Deps) {
		d.NetworkAccess = storedFollower
		d.NetworkAccessStore = store
	})
	for _, tt := range []struct {
		address string
		want    int
	}{
		{"198.51.100.5", 200},
		{"203.0.113.5", 403},
	} {
		req := httptest.NewRequest("GET", "/api/v1/admin/users", nil)
		req.Header.Set("Authorization", "Bearer "+adminToken)
		req.Header.Set("X-Forwarded-For", tt.address)
		resp, err := storedApp.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		out, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != tt.want {
			t.Fatalf("stored rule /users from %s = %d %s, want %d", tt.address, resp.StatusCode, out, tt.want)
		}
	}
}

func TestNetworkAccessSettings(t *testing.T) {
	var store *netaccess.Store
	app, pool := newApp(t, func(d *httpapi.Deps) {
		store = netaccess.NewStore(d.Pool, nil)
		d.NetworkAccessStore = store
		d.NetworkAccessOff = true
	})
	const base = "/api/v1/admin/security/network-access"
	status, body := request(t, app, "GET", base, adminToken, "")
	if status != 200 || !strings.Contains(string(body), `"source":"environment"`) {
		t.Fatalf("read = %d %s", status, body)
	}
	authStore := auth.NewStore(pool)
	user, err := authStore.CreateUser(t.Context(), "network@example.test", "Network admin", auth.RoleAdministrator)
	if err != nil {
		t.Fatal(err)
	}
	scopedToken, _, err := authStore.IssueToken(t.Context(), user.ID, auth.Credential{}, auth.NewToken{Name: "scoped", Scopes: []string{string(auth.CapSettingsManage)}})
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		method, path, body string
	}{
		{"GET", base, ""},
		{"POST", base + "/check", `{"address":"192.0.2.1"}`},
		{"GET", base + "/blocked", ""},
		{"PUT", base, `{"mode":"off","networks":[]}`},
		{"POST", base + "/confirm", `{"version":"` + uuid.NewString() + `"}`},
	} {
		status, body = request(t, app, tt.method, tt.path, scopedToken, tt.body)
		if status != 403 || !strings.Contains(string(body), "scoped tokens") {
			t.Fatalf("scoped token %s %s = %d %s, want a scoped-token refusal", tt.method, tt.path, status, body)
		}
	}
	status, body = request(t, app, "GET", base+"/blocked", adminToken, "")
	if status != 200 {
		t.Fatalf("unscoped token blocked read = %d %s, want 200", status, body)
	}
	reset, _, err := authStore.CreateResetToken(t.Context(), "network@example.test")
	if err != nil {
		t.Fatal(err)
	}
	if err := authStore.ResetPassword(t.Context(), reset, "long-test-password"); err != nil {
		t.Fatal(err)
	}
	resp := login(t, app, "network@example.test", "long-test-password")
	cookie := sessionCookie(t, resp)
	put := func(body string) (int, []byte) {
		t.Helper()
		req := httptest.NewRequest("PUT", base, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(auth.CSRFHeader, "1")
		req.AddCookie(cookie)
		r, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = r.Body.Close() }()
		b, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatal(err)
		}
		return r.StatusCode, b
	}
	status, body = put(`{"mode":"watch","networks":[{"id":"office","name":"Office","range":"192.0.2.0/24","use":"all"},{"id":"automation","name":"Automation","range":"198.51.100.0/24","use":"tokens"}]}`)
	if status != http.StatusOK || !strings.Contains(string(body), `"applied":false`) {
		t.Fatalf("save = %d %s, want the stored rule marked unapplied", status, body)
	}
	var saved struct {
		Data netaccess.State `json:"data"`
	}
	if err := json.Unmarshal(body, &saved); err != nil {
		t.Fatal(err)
	}
	status, body = put(`{"mode":"off","networks":[]}`)
	if status != 409 {
		t.Fatalf("missing version = %d %s", status, body)
	}
	status, body = put(`{"mode":"on","networks":[],"version":"` + saved.Data.Version.String() + `"}`)
	if status != 422 || !strings.Contains(string(body), `"code":"would_lock_out"`) {
		t.Fatalf("lockout = %d %s", status, body)
	}
	for _, tt := range []struct {
		address        string
		people, tokens bool
		network        string
	}{
		{"192.0.2.1", true, true, "office"},
		{"198.51.100.1", false, true, "automation"},
		{"203.0.113.1", false, false, ""},
	} {
		status, body = request(t, app, "POST", base+"/check", adminToken, `{"address":"`+tt.address+`"}`)
		if status != 200 {
			t.Fatalf("check %s = %d %s, want 200", tt.address, status, body)
		}
		var check struct {
			Data struct {
				People  bool   `json:"allowed_for_people"`
				Tokens  bool   `json:"allowed_for_tokens"`
				Network string `json:"network"`
			} `json:"data"`
		}
		if err := json.Unmarshal(body, &check); err != nil {
			t.Fatal(err)
		}
		if check.Data.People != tt.people || check.Data.Tokens != tt.tokens || check.Data.Network != tt.network {
			t.Errorf("check %s = %+v, want people %v tokens %v network %q", tt.address, check.Data, tt.people, tt.tokens, tt.network)
		}
	}
}

func TestNetworkAccessWritesRefuseTokens(t *testing.T) {
	var store *netaccess.Store
	app, _ := newApp(t, trustEveryProxy, func(d *httpapi.Deps) {
		store = netaccess.NewStore(d.Pool, nil)
		d.NetworkAccessStore = store
		d.NetworkAccessOff = true
	})
	const base = "/api/v1/admin/security/network-access"
	for _, tt := range []struct{ method, path, body string }{
		{http.MethodPut, base, `{"mode":"on","networks":[{"id":"office","name":"Office","range":"192.0.2.0/24","use":"all"}]}`},
		{http.MethodPost, base + "/confirm", `{"version":"` + uuid.NewString() + `"}`},
	} {
		req := httptest.NewRequest(tt.method, tt.path, strings.NewReader(tt.body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+adminToken)
		req.Header.Set("X-Forwarded-For", "192.0.2.9")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != http.StatusForbidden || !strings.Contains(string(body), "browser session cookie") {
			t.Fatalf("token %s %s = %d %s, want a browser-session refusal", tt.method, tt.path, resp.StatusCode, body)
		}
	}
	state, err := store.Read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if state.Mode != "off" || len(state.Networks) != 0 {
		t.Fatalf("a token changed the stored rule to %+v", state)
	}
}

func TestNetworkAccessRefusesAnUntrustedForwardingProxy(t *testing.T) {
	var store *netaccess.Store
	app, pool := newApp(t, func(d *httpapi.Deps) {
		store = netaccess.NewStore(d.Pool, nil)
		d.NetworkAccessStore = store
	})
	personWithPassword(t, pool, "network-proxy@example.test")
	if _, err := pool.Exec(t.Context(), `UPDATE users SET role = 'administrator' WHERE email = 'network-proxy@example.test'`); err != nil {
		t.Fatal(err)
	}
	cookie := sessionCookie(t, login(t, app, "network-proxy@example.test", sessionPassword))
	const base = "/api/v1/admin/security/network-access"
	send := func(method, path, body, header string) (int, []byte) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(auth.CSRFHeader, "1")
		req.Header.Set(header, "192.0.2.9")
		req.AddCookie(cookie)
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
	for _, header := range []string{"X-Forwarded-For", "Forwarded"} {
		status, body := send("PUT", base, `{"mode":"watch","networks":[]}`, header)
		if status != 422 || !strings.Contains(string(body), `"code":"proxy_not_trusted"`) || !strings.Contains(string(body), `"proxy":"0.0.0.0"`) {
			t.Fatalf("%s write = %d %s, want proxy_not_trusted naming the peer", header, status, body)
		}
		status, body = send("GET", base, "", header)
		if status != 200 || !strings.Contains(string(body), `"proxy":"0.0.0.0"`) {
			t.Fatalf("%s read = %d %s, want the untrusted peer named", header, status, body)
		}
	}
	if n := countRows(t, pool, `SELECT count(*) FROM network_access`); n != 0 {
		t.Fatalf("an untrusted proxy wrote a rule")
	}

	trusted, _ := newAppWithPool(t, pool, func(d *httpapi.Deps) {
		_, testPeer, _ := net.ParseCIDR("0.0.0.0/32")
		d.TrustedProxies = []*net.IPNet{testPeer}
		d.NetworkAccessStore = store
	})
	req := httptest.NewRequest("PUT", base, strings.NewReader(`{"mode":"watch","networks":[]}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(auth.CSRFHeader, "1")
	req.Header.Set("X-Forwarded-For", "192.0.2.9")
	req.AddCookie(cookie)
	resp, err := trusted.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("trusted proxy write = %d %s, want 200", resp.StatusCode, body)
	}
}

func TestNetworkAccessWritesNeedSecondStepProof(t *testing.T) {
	var store *netaccess.Store
	app, pool, authStore := twoStepApp(t, trustEveryProxy, func(d *httpapi.Deps) {
		store = netaccess.NewStore(d.Pool, nil)
		d.NetworkAccessStore = store
	})
	putTwoStepPolicy(t, app, `{"required_roles":[],"allow_trusted_browsers":true}`)
	cookie, secret, _ := trustedAdmin(t, app, pool, authStore)
	const base = "/api/v1/admin/security/network-access"
	watch := preparedAction{path: base, body: `{"mode":"watch","networks":[]}`}
	resp, body := sendProtected(t, app, cookie, watch, http.MethodPut)
	assertSecondStepProblem(t, resp, body)
	if countRows(t, pool, `SELECT count(*) FROM network_access`) != 0 {
		t.Fatal("network access changed without the second-step proof")
	}

	proofSecondStep(t, app, pool, cookie, secret)
	resp, body = sendProtected(t, app, cookie, watch, http.MethodPut)
	if resp.StatusCode != 200 {
		t.Fatalf("watch after proof = %d %s, want 200", resp.StatusCode, body)
	}
	var saved struct {
		Data netaccess.State `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &saved); err != nil {
		t.Fatal(err)
	}
	on := preparedAction{path: base, body: `{"mode":"on","networks":[{"id":"office","name":"Office","range":"192.0.2.0/24","use":"all"}],"version":"` + saved.Data.Version.String() + `"}`, headers: map[string]string{"X-Forwarded-For": "192.0.2.9"}}
	resp, body = sendProtected(t, app, cookie, on, http.MethodPut)
	if resp.StatusCode != 200 {
		t.Fatalf("on after proof = %d %s, want 200", resp.StatusCode, body)
	}
	if err := json.Unmarshal([]byte(body), &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Data.ConfirmBy == nil {
		t.Fatal("turning on stored no confirmation deadline")
	}

	if _, err := pool.Exec(t.Context(), `UPDATE admin_sessions SET second_step_at = NULL`); err != nil {
		t.Fatal(err)
	}
	confirm := preparedAction{path: base + "/confirm", body: `{"version":"` + saved.Data.Version.String() + `"}`, headers: map[string]string{"X-Forwarded-For": "192.0.2.9"}}
	resp, body = sendProtected(t, app, cookie, confirm, http.MethodPost)
	assertSecondStepProblem(t, resp, body)
	if countRows(t, pool, `SELECT count(*) FROM network_access WHERE confirm_by IS NOT NULL`) != 1 {
		t.Fatal("confirm ended the wait without the second-step proof")
	}
	if _, err := pool.Exec(t.Context(), `UPDATE admin_sessions SET second_step_at = now()`); err != nil {
		t.Fatal(err)
	}
	resp, body = sendProtected(t, app, cookie, confirm, http.MethodPost)
	if resp.StatusCode != 200 {
		t.Fatalf("confirm after proof = %d %s, want 200", resp.StatusCode, body)
	}
}

func TestNetworkAccessRefusalDoesNotWaitForSignInBody(t *testing.T) {
	pool := testdb.Open(t)
	store := netaccess.NewStore(pool, nil)
	if _, err := store.Save(t.Context(), "on", []netaccess.NetworkInput{{ID: "office", Name: "Office", Range: "192.0.2.0/24", Use: "all"}}, uuid.Nil, uuid.Nil, "192.0.2.1", nil); err != nil {
		t.Fatal(err)
	}
	follower := netaccess.NewFollower(store, nil)
	if err := follower.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	app, _ := newAppWithPool(t, pool, func(d *httpapi.Deps) {
		d.NetworkAccess = follower
	})
	conn := dialApp(t, app)
	conn.send(t, requestHead("POST", "/api/v1/admin/session", "", "Content-Type: application/json", "Transfer-Encoding: chunked")+
		"a\r\n{\"email\":")
	resp, body := conn.answer(t)
	if resp.StatusCode != 403 || !strings.Contains(body, `"code":"network_not_allowed"`) {
		t.Fatalf("blocked sign-in with an unfinished body = %d %s, want the network refusal", resp.StatusCode, body)
	}
}

func TestNetworkAccessCountsAttemptsAndUse(t *testing.T) {
	pool := testdb.Open(t)
	store := netaccess.NewStore(pool, nil)
	if _, err := store.Save(t.Context(), "on", []netaccess.NetworkInput{{ID: "office", Name: "Office", Range: "192.0.2.0/24", Use: "all"}}, uuid.Nil, uuid.Nil, "192.0.2.1", nil); err != nil {
		t.Fatal(err)
	}
	follower := netaccess.NewFollower(store, nil)
	if err := follower.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	counter := netaccess.NewCounter(pool)
	app, _ := newAppWithPool(t, pool, func(d *httpapi.Deps) {
		_, testPeer, _ := net.ParseCIDR("0.0.0.0/32")
		d.TrustedProxies = []*net.IPNet{testPeer}
		d.NetworkAccess = follower
		d.NetworkAccessCounter = counter
	})
	for _, tt := range []struct {
		method, path, kind string
	}{
		{"GET", "/api/v1/admin/users", "admin"},
		{"POST", "/api/v1/admin/session", "sign_in"},
		{"GET", "/mcp", "mcp"},
		{"POST", "/oauth/token", "oauth"},
	} {
		req := httptest.NewRequest(tt.method, tt.path, nil)
		req.Header.Set("X-Forwarded-For", "198.51.100.7")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != 403 {
			t.Fatalf("%s status = %d, want 403", tt.path, resp.StatusCode)
		}
	}
	req := httptest.NewRequest("GET", "/api/v1/admin/users", nil)
	req.Header.Set("X-Forwarded-For", "192.0.2.1")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatalf("inside status = %d body %s, want unauthenticated 401", resp.StatusCode, body)
	}
	if err := counter.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	rows, err := pool.Query(t.Context(), `SELECT kind, count, blocked_count FROM network_access_attempts WHERE address = '198.51.100.7'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	got := map[string][2]int{}
	for rows.Next() {
		var kind string
		var count, blocked int
		if err := rows.Scan(&kind, &count, &blocked); err != nil {
			t.Fatal(err)
		}
		got[kind] = [2]int{count, blocked}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"admin", "sign_in", "mcp", "oauth"} {
		if got[kind] != [2]int{1, 1} {
			t.Errorf("%s = %v, want one blocked attempt", kind, got[kind])
		}
	}
	state, err := store.Read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if state.Networks[0].LastUsedAt == nil {
		t.Fatal("allowed request did not update office last_used_at")
	}
}

func TestNetworkAccessRecordsValidCredentialNamesPassively(t *testing.T) {
	pool := testdb.Open(t)
	store := netaccess.NewStore(pool, nil)
	follower := netaccess.NewFollower(store, nil)
	if err := follower.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	counter := netaccess.NewCounter(pool)
	app, _ := newAppWithPool(t, pool, func(d *httpapi.Deps) {
		_, testPeer, _ := net.ParseCIDR("0.0.0.0/32")
		d.TrustedProxies = []*net.IPNet{testPeer}
		d.NetworkAccess = follower
		d.NetworkAccessCounter = counter
	})
	personWithPassword(t, pool, "passive@example.test")
	cookie := sessionCookie(t, login(t, app, "passive@example.test", sessionPassword))
	var sessionID uuid.UUID
	var seenBefore time.Time
	if err := pool.QueryRow(t.Context(), `SELECT s.id, s.last_seen_at FROM admin_sessions s JOIN users u ON u.id = s.user_id WHERE u.email = 'passive@example.test'`).Scan(&sessionID, &seenBefore); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Save(t.Context(), "on", []netaccess.NetworkInput{{ID: "office", Name: "Office", Range: "192.0.2.0/24", Use: "all"}}, uuid.Nil, uuid.Nil, "192.0.2.1", nil); err != nil {
		t.Fatal(err)
	}
	if err := follower.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	send := func(address, token string, cookie *http.Cookie) {
		t.Helper()
		req := httptest.NewRequest("GET", "/api/v1/admin/users", nil)
		req.Header.Set("X-Forwarded-For", address)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if cookie != nil {
			req.AddCookie(cookie)
		}
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != 403 {
			t.Fatalf("%s status = %d, want 403", address, resp.StatusCode)
		}
	}
	send("198.51.100.8", adminToken, nil)
	send("198.51.100.9", "", cookie)
	send("198.51.100.10", "cms_0000000000000000000000000000000000000000000000000000000000000000", nil)
	if err := counter.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	rows, err := pool.Query(t.Context(), `SELECT address, kind, subject FROM network_access_attempts WHERE address LIKE '198.51.100.%' ORDER BY address`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	got := map[string][2]string{}
	for rows.Next() {
		var address, kind, subject string
		if err := rows.Scan(&address, &kind, &subject); err != nil {
			t.Fatal(err)
		}
		got[address] = [2]string{kind, subject}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for address, want := range map[string][2]string{
		"198.51.100.8":  {"token", "test"},
		"198.51.100.9":  {"admin", "Person"},
		"198.51.100.10": {"token", ""},
	} {
		if got[address] != want {
			t.Errorf("%s = %v, want %v", address, got[address], want)
		}
	}
	var untouched bool
	if err := pool.QueryRow(t.Context(), `SELECT last_seen_at = $2 FROM admin_sessions WHERE id = $1`, sessionID, seenBefore).Scan(&untouched); err != nil {
		t.Fatal(err)
	}
	if !untouched {
		t.Fatal("passive session subject lookup advanced last_seen_at")
	}
	var tokenUsed bool
	if err := pool.QueryRow(t.Context(), `SELECT last_used_at IS NOT NULL FROM api_tokens WHERE name = 'test'`).Scan(&tokenUsed); err != nil {
		t.Fatal(err)
	}
	if tokenUsed {
		t.Fatal("passive token subject lookup advanced last_used_at")
	}
}

func TestNetworkAccessLooksUpAtMostFiveSubjectsASecond(t *testing.T) {
	pool := testdb.Open(t)
	store := netaccess.NewStore(pool, nil)
	if _, err := store.Save(t.Context(), "on", []netaccess.NetworkInput{{ID: "office", Name: "Office", Range: "192.0.2.0/24", Use: "all"}}, uuid.Nil, uuid.Nil, "192.0.2.1", nil); err != nil {
		t.Fatal(err)
	}
	follower := netaccess.NewFollower(store, nil)
	if err := follower.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	counter := netaccess.NewCounter(pool)
	app, _ := newAppWithPool(t, pool, func(d *httpapi.Deps) {
		_, testPeer, _ := net.ParseCIDR("0.0.0.0/32")
		d.TrustedProxies = []*net.IPNet{testPeer}
		d.NetworkAccess = follower
		d.NetworkAccessCounter = counter
		d.NetworkAccessSubjects = subjects.New(d.Auth, nil)
		d.NetworkAccessSubjects.Now = func() time.Time { return time.Unix(0, 0) }
	})
	for i := range 6 {
		req := httptest.NewRequest("GET", "/api/v1/admin/users", nil)
		req.Header.Set("Authorization", "Bearer "+adminToken)
		req.Header.Set("X-Forwarded-For", fmt.Sprintf("198.51.100.%d", 30+i))
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != 403 {
			t.Fatalf("status = %d, want 403", resp.StatusCode)
		}
	}
	if err := counter.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	var named, unnamed int
	if err := pool.QueryRow(t.Context(), `SELECT
		coalesce(sum(count) FILTER (WHERE subject = 'test'), 0),
		coalesce(sum(count) FILTER (WHERE subject = ''), 0)
		FROM network_access_attempts WHERE address LIKE '198.51.100.3%'`).Scan(&named, &unnamed); err != nil {
		t.Fatal(err)
	}
	if named != 5 || unnamed != 1 {
		t.Fatalf("subject lookups named/unnamed = %d/%d, want 5/1", named, unnamed)
	}
}

func TestNetworkAccessOneAddressLeavesNameLookupsForOthers(t *testing.T) {
	pool := testdb.Open(t)
	store := netaccess.NewStore(pool, nil)
	if _, err := store.Save(t.Context(), "on", officeNetwork, uuid.Nil, uuid.Nil, "192.0.2.1", nil); err != nil {
		t.Fatal(err)
	}
	follower := netaccess.NewFollower(store, nil)
	if err := follower.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	counter := netaccess.NewCounter(pool)
	app, _ := newAppWithPool(t, pool, trustEveryProxy, func(d *httpapi.Deps) {
		d.NetworkAccess = follower
		d.NetworkAccessCounter = counter
	})
	send := func(address, token string) {
		t.Helper()
		req := httptest.NewRequest("GET", "/api/v1/admin/users", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-Forwarded-For", address)
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
	}
	for i := range 10 {
		send(fmt.Sprintf("2001:db8::%d", i+1), "cms_made-up")
	}
	send("198.51.100.40", adminToken)
	if err := counter.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	var subject string
	if err := pool.QueryRow(t.Context(), `SELECT subject FROM network_access_attempts WHERE address = '198.51.100.40'`).Scan(&subject); err != nil {
		t.Fatal(err)
	}
	if subject != "test" {
		t.Fatalf("subject = %q after another address sent made-up tokens, want the token's name", subject)
	}
}

func TestNetworkAccessBlockedList(t *testing.T) {
	pool := testdb.Open(t)
	store := netaccess.NewStore(pool, nil)
	if _, err := store.Save(t.Context(), "watch", []netaccess.NetworkInput{{ID: "office", Name: "Office", Range: "192.0.2.0/24", Use: "all"}}, uuid.Nil, uuid.Nil, "192.0.2.1", nil); err != nil {
		t.Fatal(err)
	}
	counter := netaccess.NewCounter(pool)
	at := time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)
	counter.Record(netaccess.Attempt{Address: "198.51.100.7", Kind: "admin", Subject: "Person", At: at, Blocked: true})
	counter.Record(netaccess.Attempt{Address: "198.51.100.7", Kind: "admin", Subject: "Person", At: at.Add(time.Minute), Blocked: false})
	if err := counter.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	app, _ := newAppWithPool(t, pool, func(d *httpapi.Deps) { d.NetworkAccessStore = store })
	status, body := request(t, app, "GET", "/api/v1/admin/security/network-access/blocked", adminToken, "")
	if status != 200 {
		t.Fatalf("blocked status = %d body %s", status, body)
	}
	var out struct {
		Data []struct {
			Address string `json:"address"`
			Kind    string `json:"kind"`
			Subject string `json:"subject"`
			Day     string `json:"day"`
			Count   int    `json:"count"`
			Blocked int    `json:"blocked_count"`
		}
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Data) != 1 {
		t.Fatalf("rows = %+v, want one", out.Data)
	}
	row := out.Data[0]
	if row.Address != "198.51.100.7" || row.Kind != "admin" || row.Subject != "Person" || row.Day != "2027-01-02" || row.Count != 2 || row.Blocked != 1 {
		t.Fatalf("row = %+v", row)
	}
}

// The list is repaired this way after a lock-out: nobody is checked, so a wait
// for a confirmation would only take the repair back.
func TestNetworkAccessSavedWhileOffOnTheServerStays(t *testing.T) {
	now := time.Now()
	var store *netaccess.Store
	app, pool := newApp(t, func(d *httpapi.Deps) {
		_, testPeer, _ := net.ParseCIDR("0.0.0.0/32")
		d.TrustedProxies = []*net.IPNet{testPeer}
		store = netaccess.NewStore(d.Pool, func() time.Time { return now })
		d.NetworkAccessStore = store
		d.NetworkAccessOff = true
	})
	waiting, err := store.Save(t.Context(), "on", []netaccess.NetworkInput{{ID: "old", Name: "Old", Range: "198.51.100.0/24", Use: "all"}}, uuid.Nil, uuid.Nil, "198.51.100.1", nil)
	if err != nil {
		t.Fatal(err)
	}
	personWithPassword(t, pool, "network-repair@example.test")
	if _, err := pool.Exec(t.Context(), `UPDATE users SET role = 'administrator' WHERE email = 'network-repair@example.test'`); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("PUT", "/api/v1/admin/security/network-access", strings.NewReader(`{"mode":"on","networks":[{"id":"office","name":"Office","range":"192.0.2.0/24","use":"all"}],"version":"`+waiting.Version.String()+`"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(auth.CSRFHeader, "1")
	req.Header.Set("X-Forwarded-For", "192.0.2.5")
	req.AddCookie(sessionCookie(t, login(t, app, "network-repair@example.test", sessionPassword)))
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"confirm_by":null`) {
		t.Fatalf("save = %d %s, want no wait for a confirmation", resp.StatusCode, body)
	}
	now = now.Add(11 * time.Minute)
	state, err := store.ReadSettled(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if state.Mode != "on" || len(state.Networks) != 1 || state.Networks[0].ID != "office" {
		t.Errorf("rule after 11 minutes = %s %+v, want the repaired list", state.Mode, state.Networks)
	}
}

func TestNetworkAccessAuditWrites(t *testing.T) {
	var store *netaccess.Store
	app, pool := newApp(t, func(d *httpapi.Deps) {
		_, testPeer, _ := net.ParseCIDR("0.0.0.0/32")
		d.TrustedProxies = []*net.IPNet{testPeer}
		store = netaccess.NewStore(d.Pool, nil)
		d.NetworkAccessStore = store
	})
	personWithPassword(t, pool, "network-audit@example.test")
	if _, err := pool.Exec(t.Context(), `UPDATE users SET role = 'administrator' WHERE email = 'network-audit@example.test'`); err != nil {
		t.Fatal(err)
	}
	cookie := sessionCookie(t, login(t, app, "network-audit@example.test", sessionPassword))
	send := func(method, path, body string) (int, []byte) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(auth.CSRFHeader, "1")
		req.Header.Set("X-Forwarded-For", "192.0.2.5")
		req.AddCookie(cookie)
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
	const base = "/api/v1/admin/security/network-access"
	status, body := send("PUT", base, `{"mode":"watch","networks":[{"id":"office","name":"Office","range":"192.0.2.0/24","use":"all"},{"id":"backup","name":"Backup","range":"198.51.100.0/24","use":"all"}]}`)
	if status != 200 {
		t.Fatalf("watch save = %d %s", status, body)
	}
	var saved struct {
		Data struct {
			Version uuid.UUID `json:"version"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &saved); err != nil {
		t.Fatal(err)
	}
	status, body = send("PUT", base, `{"mode":"on","networks":[{"id":"office","name":"Office","range":"192.0.2.0/24","use":"all"},{"id":"backup","name":"Backup","range":"198.51.100.0/24","use":"all"}],"version":"`+saved.Data.Version.String()+`"}`)
	if status != 200 {
		t.Fatalf("on save = %d %s", status, body)
	}
	if err := json.Unmarshal(body, &saved); err != nil {
		t.Fatal(err)
	}
	status, body = send("POST", base+"/confirm", `{"version":"`+saved.Data.Version.String()+`"}`)
	if status != 200 {
		t.Fatalf("confirm = %d %s", status, body)
	}
	rows, err := pool.Query(t.Context(), `SELECT action, object_id, object_name, changes FROM audit_log WHERE action LIKE 'network_access.%' ORDER BY created_at, id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	type row struct {
		action, objectID, objectName string
		changes                      int
	}
	var got []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.action, &r.objectID, &r.objectName, &r.changes); err != nil {
			t.Fatal(err)
		}
		got = append(got, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	want := []row{
		{"network_access.changed", "network-access", "networks watch, gateway off", 2},
		{"network_access.changed", "network-access", "networks on, gateway off", 2},
		{"network_access.confirmed", "network-access", "networks on, gateway off", 2},
	}
	if len(got) != len(want) {
		t.Fatalf("audit rows = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("audit row %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestNetworkAccessMatchesPathsTheWayTheRouterDoes(t *testing.T) {
	pool := testdb.Open(t)
	store := netaccess.NewStore(pool, nil)
	if _, err := store.Save(t.Context(), "on", []netaccess.NetworkInput{{ID: "office", Name: "Office", Range: "192.0.2.0/24", Use: "all"}}, uuid.Nil, uuid.Nil, "192.0.2.1", nil); err != nil {
		t.Fatal(err)
	}
	follower := netaccess.NewFollower(store, nil)
	if err := follower.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	app, _ := newAppWithPool(t, pool, func(d *httpapi.Deps) {
		d.NetworkAccess = follower
	})
	send := func(method, target string) (int, string) {
		t.Helper()
		req := httptest.NewRequest(method, target, strings.NewReader(`{}`))
		req.Header.Set("Content-Type", "application/json")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, string(body)
	}
	for _, target := range []string{
		"/API/V1/ADMIN/ME",
		"/api/v1/admin/users/",
		"/api/v1/admin//me",
		"/api/v1/admin/%6de",
	} {
		status, body := send(http.MethodGet, target)
		if status != http.StatusForbidden || !strings.Contains(body, `"code":"network_not_allowed"`) {
			t.Errorf("covered path %s = %d %s, want the network refusal", target, status, body)
		}
	}
	for _, tt := range []struct {
		target string
		want   int
	}{
		// Each of these reaches the webhook route, which answers 404 because no
		// provider secret is set.
		{"/API/V1/ADMIN/INTEGRATIONS/EMAIL/WEBHOOKS/mailgun", http.StatusNotFound},
		{"/api/v1/admin/integrations/email/webhooks/mailgun/", http.StatusNotFound},
		{"/api/v1/admin/integrations/email/%77ebhooks/mailgun", http.StatusNotFound},
	} {
		status, body := send(http.MethodPost, tt.target)
		if status != tt.want || status == http.StatusForbidden && strings.Contains(body, `"code":"network_not_allowed"`) {
			t.Errorf("excepted webhook path %s = %d %s, want %d and never the network refusal", tt.target, status, body, tt.want)
		}
	}
}

// A spelling that the router doesn't send to the webhook lands in the admin
// group, where a credential is checked, so it isn't excepted.
func TestNetworkAccessExceptsOnlyPathsTheRouterSendsToTheWebhook(t *testing.T) {
	pool := testdb.Open(t)
	store := netaccess.NewStore(pool, nil)
	if _, err := store.Save(t.Context(), "on", officeNetwork, uuid.Nil, uuid.Nil, "192.0.2.1", nil); err != nil {
		t.Fatal(err)
	}
	follower := netaccess.NewFollower(store, nil)
	if err := follower.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	app, _ := newAppWithPool(t, pool, func(d *httpapi.Deps) { d.NetworkAccess = follower })
	for _, target := range []string{
		"/api/v1/admin/integrations/email//webhooks/mailgun",
		"/api/v1/admin//integrations/email/webhooks/mailgun",
		"//api/v1/admin/integrations/email/webhooks/mailgun",
		// The Kelvin sign: Unicode lower-cases it to a k, the router doesn't.
		"/api/v1/admin/integrations/email/webhoo\u212as/mailgun",
	} {
		conn := dialApp(t, app)
		conn.send(t, requestHead("POST", target, adminToken, "Content-Length: 0"))
		resp, body := conn.answer(t)
		if resp.StatusCode != 403 || !strings.Contains(body, `"code":"network_not_allowed"`) {
			t.Errorf("%s with a valid token = %d %s, want the network refusal", target, resp.StatusCode, body)
		}
	}
}

var officeNetwork = []netaccess.NetworkInput{{ID: "office", Name: "Office", Range: "192.0.2.0/24", Use: "all"}}

// The token exchange carries its secret in the body. It counts as a program's
// request with or without a bearer header, so a made-up header changes nothing.
func TestNetworkAccessTokenExchangeIsAProgramsRequest(t *testing.T) {
	pool := testdb.Open(t)
	store := netaccess.NewStore(pool, nil)
	if _, err := store.Save(t.Context(), "on", append([]netaccess.NetworkInput{{ID: "ci", Name: "CI", Range: "198.51.100.0/24", Use: "tokens"}}, officeNetwork...), uuid.Nil, uuid.Nil, "192.0.2.1", nil); err != nil {
		t.Fatal(err)
	}
	follower := netaccess.NewFollower(store, nil)
	if err := follower.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	app, _ := newAppWithPool(t, pool, func(d *httpapi.Deps) {
		_, testPeer, _ := net.ParseCIDR("0.0.0.0/32")
		d.TrustedProxies = []*net.IPNet{testPeer}
		d.NetworkAccess = follower
	})
	for _, tt := range []struct {
		address, bearer string
		want            int
	}{
		{"198.51.100.4", "", 400}, {"198.51.100.4", "Bearer made-up", 400},
		{"203.0.113.4", "", 403}, {"203.0.113.4", "Bearer made-up", 403},
	} {
		req := httptest.NewRequest("POST", "/oauth/token", strings.NewReader("grant_type=nonsense"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("X-Forwarded-For", tt.address)
		if tt.bearer != "" {
			req.Header.Set("Authorization", tt.bearer)
		}
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != tt.want {
			t.Errorf("%s with %q = %d, want %d", tt.address, tt.bearer, resp.StatusCode, tt.want)
		}
	}
}

// A proxy trusted after the rule was saved may lie inside an allowed network.
// An entry that can't be read then names the proxy, not the caller.
func TestNetworkAccessNeverAdmitsATrustedProxysOwnAddress(t *testing.T) {
	pool := testdb.Open(t)
	store := netaccess.NewStore(pool, nil)
	if _, err := store.Save(t.Context(), "on", []netaccess.NetworkInput{{ID: "wide", Name: "Wide", Range: "127.0.0.0/8", Use: "all"}}, uuid.Nil, uuid.Nil, "127.0.0.1", nil); err != nil {
		t.Fatal(err)
	}
	follower := netaccess.NewFollower(store, nil)
	if err := follower.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	app, _ := newAppWithPool(t, pool, func(d *httpapi.Deps) {
		_, loopback, _ := net.ParseCIDR("127.0.0.0/8")
		d.TrustedProxies = []*net.IPNet{loopback}
		d.NetworkAccess = follower
	})
	for _, forwarded := range []string{"unknown", "203.0.113.9:443", "127.0.0.9"} {
		conn := dialApp(t, app)
		conn.send(t, requestHead("GET", "/api/v1/admin/users", "", "X-Forwarded-For: "+forwarded))
		if resp, body := conn.answer(t); resp.StatusCode != 403 {
			t.Errorf("X-Forwarded-For %q = %d %s, want 403", forwarded, resp.StatusCode, body)
		}
	}
}

// A restore holds the tables that name a credential. A refused caller must not
// collect the connections that the server's heartbeat needs.
func TestNetworkAccessRefusalsHoldNoConnectionWhileTablesAreLocked(t *testing.T) {
	for _, tt := range []struct {
		name    string
		stopped bool
		within  time.Duration
	}{{"reads stopped", true, 300 * time.Millisecond}, {"another lock", false, 2 * time.Second}} {
		t.Run(tt.name, func(t *testing.T) {
			pool := testdb.Open(t)
			store := netaccess.NewStore(pool, nil)
			if _, err := store.Save(t.Context(), "on", officeNetwork, uuid.Nil, uuid.Nil, "192.0.2.1", nil); err != nil {
				t.Fatal(err)
			}
			follower := netaccess.NewFollower(store, nil)
			if err := follower.Refresh(t.Context()); err != nil {
				t.Fatal(err)
			}
			app, _ := newAppWithPool(t, pool, func(d *httpapi.Deps) {
				d.NetworkAccess = follower
				d.NetworkAccessCounter = netaccess.NewCounter(pool)
				d.NetworkAccessSubjects = subjects.New(d.Auth, func() bool { return tt.stopped })
			})
			tx, err := pool.Begin(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(context.WithoutCancel(t.Context())) }()
			if _, err := tx.Exec(t.Context(), `LOCK TABLE users, admin_sessions, api_tokens IN ACCESS EXCLUSIVE MODE`); err != nil {
				t.Fatal(err)
			}
			start := time.Now()
			status, body := request(t, app, "GET", "/api/v1/admin/users", adminToken, "")
			if took := time.Since(start); status != 403 || took > tt.within {
				t.Fatalf("refusal = %d %s after %s, want 403 within %s", status, body, took, tt.within)
			}
		})
	}
}

// The change is committed by the time this server reads it back.
func TestNetworkAccessChangeIsAuditedWhenTheReadBackFails(t *testing.T) {
	pool := testdb.Open(t)
	broken, err := pgxpool.NewWithConfig(t.Context(), pool.Config())
	if err != nil {
		t.Fatal(err)
	}
	broken.Close()
	store := netaccess.NewStore(pool, nil)
	app, _ := newAppWithPool(t, pool, func(d *httpapi.Deps) {
		d.NetworkAccessStore = store
		d.NetworkAccess = netaccess.NewFollower(netaccess.NewStore(broken, nil), nil)
		d.NetworkAccessOff = true
	})
	personWithPassword(t, pool, "read-back@example.test")
	if _, err := pool.Exec(t.Context(), `UPDATE users SET role = 'administrator' WHERE email = 'read-back@example.test'`); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("PUT", "/api/v1/admin/security/network-access", strings.NewReader(`{"mode":"off","networks":[]}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(auth.CSRFHeader, "1")
	req.AddCookie(sessionCookie(t, login(t, app, "read-back@example.test", sessionPassword)))
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	var rows int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM audit_log WHERE action = 'network_access.changed'`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 || rows != 1 {
		t.Fatalf("committed change = %d with %d audit rows, want 200 with one", resp.StatusCode, rows)
	}
}

// Past the deadline the former rule applies, so the settings show that one.
func TestNetworkAccessShowsTheRuleThatApplies(t *testing.T) {
	now := time.Now()
	var store *netaccess.Store
	app, _ := newApp(t, trustEveryProxy, func(d *httpapi.Deps) {
		store = netaccess.NewStore(d.Pool, func() time.Time { return now })
		d.NetworkAccessStore = store
	})
	if _, err := store.Save(t.Context(), "on", officeNetwork, uuid.Nil, uuid.Nil, "192.0.2.1", nil); err != nil {
		t.Fatal(err)
	}
	now = now.Add(11 * time.Minute)
	const base = "/api/v1/admin/security/network-access"
	status, body := request(t, app, "GET", base, adminToken, "")
	if status != 200 || !strings.Contains(string(body), `"mode":"off"`) || !strings.Contains(string(body), `"confirm_by":null`) {
		t.Errorf("read past the deadline = %d %s, want the former rule", status, body)
	}
	status, body = request(t, app, "POST", base+"/check", adminToken, `{"address":"192.0.2.1"}`)
	if status != 200 || !strings.Contains(string(body), `"allowed_for_people":false`) {
		t.Errorf("check past the deadline = %d %s, want the former rule's answer", status, body)
	}
}

func TestNetworkAccessWalksEveryRoute(t *testing.T) {
	pool := testdb.Open(t)
	store := netaccess.NewStore(pool, nil)
	if _, err := store.Save(t.Context(), "on", []netaccess.NetworkInput{{ID: "office", Name: "Office", Range: "192.0.2.0/24", Use: "all"}}, uuid.Nil, uuid.Nil, "192.0.2.1", nil); err != nil {
		t.Fatal(err)
	}
	follower := netaccess.NewFollower(store, nil)
	if err := follower.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	app, _ := newAppWithPool(t, pool, func(d *httpapi.Deps) {
		_, testPeer, _ := net.ParseCIDR("0.0.0.0/32")
		d.TrustedProxies = []*net.IPNet{testPeer}
		d.NetworkAccess = follower
	})
	covered := func(method, pattern string) bool {
		if method == http.MethodPost && strings.HasPrefix(pattern, "/api/v1/admin/integrations/email/webhooks/") {
			return false
		}
		return pattern == "/api/v1/admin" || strings.HasPrefix(pattern, "/api/v1/admin/") || pattern == "/mcp" || pattern == "/oauth/authorize" || pattern == "/oauth/token"
	}
	walked := 0
	for _, route := range app.GetRoutes() {
		walked++
		segs := strings.Split(route.Path, "/")
		for i, segment := range segs {
			if strings.HasPrefix(segment, ":") {
				segs[i] = uuid.NewString()
			}
		}
		target := strings.Join(segs, "/")
		req := httptest.NewRequest(route.Method, target, strings.NewReader(`{}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer invalid")
		req.Header.Set("X-Forwarded-For", "198.51.100.20")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("%s %s: %v", route.Method, route.Path, err)
		}
		body, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			t.Fatalf("%s %s: %v", route.Method, route.Path, err)
		}
		isRefusal := resp.StatusCode == 403 && resp.Header.Get("Cache-Control") == "no-store" &&
			(route.Method == http.MethodHead || strings.Contains(string(body), `"code":"network_not_allowed"`) || target == "/oauth/authorize")
		if covered(route.Method, route.Path) && !isRefusal {
			t.Errorf("%s %s = %d %q, want a network refusal", route.Method, route.Path, resp.StatusCode, body)
		}
		if !covered(route.Method, route.Path) && strings.Contains(string(body), `"code":"network_not_allowed"`) {
			t.Errorf("uncovered %s %s was network-refused", route.Method, route.Path)
		}
	}
	if walked < 100 {
		t.Fatalf("walked %d routes, want the registered table", walked)
	}
}

func TestNetworkAccessDoesNotCheckSignInPassword(t *testing.T) {
	pool := testdb.Open(t)
	store := netaccess.NewStore(pool, nil)
	if _, err := store.Save(t.Context(), "on", []netaccess.NetworkInput{{ID: "office", Name: "Office", Range: "192.0.2.0/24", Use: "all"}}, uuid.Nil, uuid.Nil, "192.0.2.1", nil); err != nil {
		t.Fatal(err)
	}
	follower := netaccess.NewFollower(store, nil)
	if err := follower.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	app, _ := newAppWithPool(t, pool, func(d *httpapi.Deps) {
		_, testPeer, _ := net.ParseCIDR("0.0.0.0/32")
		d.TrustedProxies = []*net.IPNet{testPeer}
		d.NetworkAccess = follower
	})
	personWithPassword(t, pool, "outside@example.test")
	countSessions := func() int {
		t.Helper()
		var n int
		if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM admin_sessions`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := countSessions()
	req := httptest.NewRequest("POST", "/api/v1/admin/session", strings.NewReader(`{"email":"outside@example.test","password":"`+sessionPassword+`"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(auth.CSRFHeader, "1")
	req.Header.Set("X-Forwarded-For", "198.51.100.21")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != 403 || !strings.Contains(string(body), `"code":"network_not_allowed"`) {
		t.Fatalf("sign-in = %d %s, want network refusal", resp.StatusCode, body)
	}
	if after := countSessions(); after != before {
		t.Fatalf("sessions before/after = %d/%d: the password was checked", before, after)
	}
}

func TestNetworkAccessForwardedForChains(t *testing.T) {
	pool := testdb.Open(t)
	store := netaccess.NewStore(pool, nil)
	if _, err := store.Save(t.Context(), "on", []netaccess.NetworkInput{{ID: "office", Name: "Office", Range: "192.0.2.0/24", Use: "all"}}, uuid.Nil, uuid.Nil, "192.0.2.1", nil); err != nil {
		t.Fatal(err)
	}
	follower := netaccess.NewFollower(store, nil)
	if err := follower.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	_, testPeer, _ := net.ParseCIDR("0.0.0.0/32")
	_, secondProxy, _ := net.ParseCIDR("192.0.2.2/32")
	app, _ := newAppWithPool(t, pool, func(d *httpapi.Deps) {
		d.TrustedProxies = []*net.IPNet{testPeer, secondProxy}
		d.NetworkAccess = follower
	})
	for _, tt := range []struct {
		name  string
		lines []string
		want  int
	}{
		{"single inside", []string{"192.0.2.9"}, 401},
		{"single outside", []string{"198.51.100.30"}, 403},
		{"chain of two inside", []string{"192.0.2.9, 192.0.2.2"}, 401},
		{"chain of two outside", []string{"198.51.100.30, 192.0.2.2"}, 403},
		{"forged inside before outside hop", []string{"192.0.2.9, 198.51.100.30, 192.0.2.2"}, 403},
		{"several header lines", []string{"198.51.100.30", "192.0.2.2"}, 403},
		{"malformed first address", []string{"junk, 192.0.2.2"}, 403},
	} {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest("GET", "/api/v1/admin/users", nil)
			for _, line := range tt.lines {
				req.Header.Add("X-Forwarded-For", line)
			}
			resp, err := app.Test(req)
			if err != nil {
				t.Fatal(err)
			}
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != tt.want {
				t.Fatalf("status = %d body %s, want %d", resp.StatusCode, body, tt.want)
			}
		})
	}

	untrusted, _ := newAppWithPool(t, pool, func(d *httpapi.Deps) { d.NetworkAccess = follower })
	req := httptest.NewRequest("GET", "/api/v1/admin/users", nil)
	req.Header.Set("X-Forwarded-For", "192.0.2.9")
	resp, err := untrusted.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != 403 || !strings.Contains(string(body), `"code":"network_not_allowed"`) {
		t.Fatalf("untrusted forwarded status = %d body %s, want network refusal", resp.StatusCode, body)
	}
}

func TestNetworkAccessCheckedHeaderNeedsTheInMemoryKey(t *testing.T) {
	pool := testdb.Open(t)
	store := netaccess.NewStore(pool, nil)
	if _, err := store.Save(t.Context(), "on", []netaccess.NetworkInput{{ID: "office", Name: "Office", Range: "192.0.2.0/24", Use: "all"}}, uuid.Nil, uuid.Nil, "192.0.2.1", nil); err != nil {
		t.Fatal(err)
	}
	follower := netaccess.NewFollower(store, nil)
	if err := follower.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	app, _ := newAppWithPool(t, pool, func(d *httpapi.Deps) {
		d.NetworkAccess = follower
		d.SiteKey = "site-test-key"
		d.NetworkKey = "network-test-key"
	})
	send := func(key string) int {
		t.Helper()
		req := httptest.NewRequest("POST", "/oauth/token", strings.NewReader("grant_type=nonsense"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("X-Sill-Network-Checked", key)
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	if status := send("forged"); status != http.StatusForbidden {
		t.Fatalf("forged checked header status = %d, want the network refusal", status)
	}
	// The renderer receives the site key, so that key proves nothing here.
	if status := send("site-test-key"); status != http.StatusForbidden {
		t.Fatalf("site key as checked header status = %d, want the network refusal", status)
	}
	if status := send("network-test-key"); status != http.StatusBadRequest {
		t.Fatalf("in-memory checked header status = %d, want the OAuth handler's 400", status)
	}
}

func TestNetworkAccessLeavesAllowedAnswerCacheHeadersAlone(t *testing.T) {
	pool := testdb.Open(t)
	store := netaccess.NewStore(pool, nil)
	if _, err := store.Save(t.Context(), "on", []netaccess.NetworkInput{{ID: "office", Name: "Office", Range: "192.0.2.0/24", Use: "all"}}, uuid.Nil, uuid.Nil, "192.0.2.1", nil); err != nil {
		t.Fatal(err)
	}
	follower := netaccess.NewFollower(store, nil)
	if err := follower.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	_, testPeer, _ := net.ParseCIDR("0.0.0.0/32")
	app, _ := newAppWithPool(t, pool, func(d *httpapi.Deps) {
		d.TrustedProxies = []*net.IPNet{testPeer}
		d.NetworkAccess = follower
	})
	req := httptest.NewRequest("GET", "/api/v1/admin/users", nil)
	req.Header.Set("Authorization", "Bearer "+adminToken)
	req.Header.Set("X-Forwarded-For", "192.0.2.9")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if got := resp.Header.Get("Cache-Control"); got != "" {
		t.Fatalf("allowed answer Cache-Control = %q, want the route's own empty header", got)
	}
}

func TestNetworkAccessAddsNoRequestQuery(t *testing.T) {
	seed := testdb.Open(t)
	store := netaccess.NewStore(seed, nil)
	if _, err := store.Save(t.Context(), "on", []netaccess.NetworkInput{{ID: "office", Name: "Office", Range: "192.0.2.0/24", Use: "all"}}, uuid.Nil, uuid.Nil, "192.0.2.1", nil); err != nil {
		t.Fatal(err)
	}
	follower := netaccess.NewFollower(store, nil)
	if err := follower.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	cfg := seed.Config().Copy()
	var queries networkAccessQueryCount
	cfg.ConnConfig.Tracer = &queries
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	_, testPeer, _ := net.ParseCIDR("0.0.0.0/32")
	setup := func(off bool) (*fiber.App, string) {
		app, _ := newAppWithPool(t, pool, func(d *httpapi.Deps) {
			d.TrustedProxies = []*net.IPNet{testPeer}
			d.NetworkAccess = follower
			d.NetworkAccessOff = off
		})
		return app, adminToken
	}
	onApp, onToken := setup(false)
	offApp, offToken := setup(true)
	send := func(app *fiber.App, token string) int64 {
		t.Helper()
		queries.Store(0)
		req := httptest.NewRequest("GET", "/api/v1/admin/users", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-Forwarded-For", "192.0.2.9")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatalf("status = %d body %s, want 200", resp.StatusCode, body)
		}
		return queries.Load()
	}
	on, off := send(onApp, onToken), send(offApp, offToken)
	if on == 0 || on != off {
		t.Fatalf("queries on/off = %d/%d, want the same nonzero count", on, off)
	}
}

func TestNetworkAccessReadNamesTheBearerNetwork(t *testing.T) {
	pool := testdb.Open(t)
	store := netaccess.NewStore(pool, nil)
	if _, err := store.Save(t.Context(), "watch", []netaccess.NetworkInput{{ID: "automation", Name: "Automation", Range: "192.0.2.0/24", Use: "tokens"}}, uuid.Nil, uuid.Nil, "192.0.2.1", nil); err != nil {
		t.Fatal(err)
	}
	app, _ := newAppWithPool(t, pool, func(d *httpapi.Deps) {
		_, testPeer, _ := net.ParseCIDR("0.0.0.0/32")
		d.TrustedProxies = []*net.IPNet{testPeer}
		d.NetworkAccessStore = store
	})
	req := httptest.NewRequest("GET", "/api/v1/admin/security/network-access", nil)
	req.Header.Set("Authorization", "Bearer "+adminToken)
	req.Header.Set("X-Forwarded-For", "192.0.2.9")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(body), `"network":"automation"`) {
		t.Fatalf("read = %d %s, want the bearer network", resp.StatusCode, body)
	}
}
