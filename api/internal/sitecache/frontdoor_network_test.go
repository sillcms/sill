package sitecache_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3/middleware/adaptor"
	"github.com/google/uuid"
	"gocms/api/internal/auth"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/netaccess"
	"gocms/api/internal/netaccess/subjects"
	"gocms/api/internal/sitecache"
	"gocms/api/internal/testdb"
)

func TestOAuthNetworkAccess(t *testing.T) {
	pool := testdb.Open(t)
	store := netaccess.NewStore(pool, nil)
	_, err := store.Save(t.Context(), "on", []netaccess.NetworkInput{{ID: "office", Name: "Office", Range: "2001:db8::1234/128", Use: "all"}}, uuid.Nil, uuid.Nil, "2001:db8::1234", nil)
	if err != nil {
		t.Fatal(err)
	}
	follower := netaccess.NewFollower(store, nil)
	if err := follower.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	api := httpapi.New(httpapi.Deps{NetworkAccess: follower})
	door, err := sitecache.NewApp(sitecache.Config{
		Origin: "http://renderer.invalid", APIOrigin: "http://api.invalid",
		OAuthAPITransport: sitecache.NewInProcessAPITransport(api), NetworkAccess: follower,
		Cache: sitecache.NewMemoryStore(1 << 20), Timeout: time.Second,
		TrustedProxies: []string{"192.0.2.1/32"},
	})
	if err != nil {
		t.Fatal(err)
	}
	handler := adaptor.FiberApp(door)
	for _, tt := range []struct {
		address string
		want    int
	}{{"2001:db8::1234", 400}, {"2001:db8::1235", 403}} {
		req := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader("grant_type=nonsense"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("X-Forwarded-For", tt.address)
		req.Header.Set("X-Sill-Network-Checked", "true")
		resp := httptest.NewRecorder()
		handler.ServeHTTP(resp, req)
		if resp.Code != tt.want {
			t.Fatalf("address %s: status %d, want %d, body %s", tt.address, resp.Code, tt.want, resp.Body.String())
		}
	}
}

func TestOAuthNetworkAccessCountsAttemptsOnce(t *testing.T) {
	pool := testdb.Open(t)
	store := netaccess.NewStore(pool, nil)
	state, err := store.Save(t.Context(), "watch", []netaccess.NetworkInput{{ID: "office", Name: "Office", Range: "2001:db8::1234/128", Use: "all"}}, uuid.Nil, uuid.Nil, "2001:db8::1234", nil)
	if err != nil {
		t.Fatal(err)
	}
	follower := netaccess.NewFollower(store, nil)
	if err := follower.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	counter := netaccess.NewCounter(pool)
	authStore := auth.NewStore(pool)
	user := testdb.User(t, pool, "administrator")
	plainToken, _, err := authStore.CreateToken(t.Context(), user, "counted", nil)
	if err != nil {
		t.Fatal(err)
	}
	api := httpapi.New(httpapi.Deps{NetworkAccess: follower, NetworkAccessCounter: counter, NetworkKey: "network-test-key"})
	door, err := sitecache.NewApp(sitecache.Config{
		Origin: "http://renderer.invalid", APIOrigin: "http://api.invalid",
		OAuthAPITransport: sitecache.NewInProcessAPITransport(api), NetworkAccess: follower,
		NetworkAccessCounter: counter, NetworkAccessSubjects: subjects.New(authStore, nil),
		NetworkKey: "network-test-key",
		Cache:      sitecache.NewMemoryStore(1 << 20), Timeout: time.Second,
		TrustedProxies: []string{"192.0.2.1/32"},
	})
	if err != nil {
		t.Fatal(err)
	}
	handler := adaptor.FiberApp(door)
	send := func(address string) int {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader("grant_type=nonsense"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Authorization", "Bearer "+plainToken)
		req.Header.Set("X-Forwarded-For", address)
		resp := httptest.NewRecorder()
		handler.ServeHTTP(resp, req)
		return resp.Code
	}
	if got := send("2001:db8::1235"); got != 400 {
		t.Fatalf("watch status = %d, want the API's 400", got)
	}
	if got := send("2001:db8::1234"); got != 400 {
		t.Fatalf("allowed status = %d, want the API's 400", got)
	}
	if err := counter.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	var count, blocked int
	if err := pool.QueryRow(t.Context(), `SELECT count, blocked_count FROM network_access_attempts WHERE address = '2001:db8::/64' AND kind = 'oauth' AND subject = 'counted'`).Scan(&count, &blocked); err != nil {
		t.Fatal(err)
	}
	if count != 1 || blocked != 0 {
		t.Fatalf("watch row = count %d blocked %d, want one unblocked attempt", count, blocked)
	}
	state, err = store.Read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if state.Networks[0].LastUsedAt == nil {
		t.Fatal("an allowed OAuth request did not count the network's use")
	}
	state, err = store.Save(t.Context(), "on", []netaccess.NetworkInput{{ID: "office", Name: "Office", Range: "2001:db8::1234/128", Use: "all"}}, state.Version, uuid.Nil, "2001:db8::1234", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := follower.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := send("2001:db8::1235"); got != 403 {
		t.Fatalf("on status = %d, want 403", got)
	}
	if err := counter.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(t.Context(), `SELECT count, blocked_count FROM network_access_attempts WHERE address = '2001:db8::/64' AND kind = 'oauth' AND subject = 'counted'`).Scan(&count, &blocked); err != nil {
		t.Fatal(err)
	}
	if count != 2 || blocked != 1 {
		t.Fatalf("rows = count %d blocked %d, want two attempts of which one blocked", count, blocked)
	}
}

func TestOAuthNetworkAccessMatchesPathsTheWayTheRouterDoes(t *testing.T) {
	pool := testdb.Open(t)
	store := netaccess.NewStore(pool, nil)
	_, err := store.Save(t.Context(), "on", []netaccess.NetworkInput{
		{ID: "people", Name: "People", Range: "2001:db8::9999/128", Use: "all"},
		{ID: "tokens", Name: "Tokens", Range: "2001:db8::1234/128", Use: "tokens"},
	}, uuid.Nil, uuid.Nil, "2001:db8::9999", nil)
	if err != nil {
		t.Fatal(err)
	}
	follower := netaccess.NewFollower(store, nil)
	if err := follower.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	api := httpapi.New(httpapi.Deps{NetworkAccess: follower, NetworkKey: "network-test-key"})
	door, err := sitecache.NewApp(sitecache.Config{
		Origin: "http://renderer.invalid", APIOrigin: "http://api.invalid",
		OAuthAPITransport: sitecache.NewInProcessAPITransport(api), NetworkAccess: follower,
		NetworkKey: "network-test-key",
		Cache:      sitecache.NewMemoryStore(1 << 20), Timeout: time.Second,
		TrustedProxies: []string{"192.0.2.1/32"},
	})
	if err != nil {
		t.Fatal(err)
	}
	handler := adaptor.FiberApp(door)
	send := func(target string, bearer bool) (int, string, string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, target, nil)
		if bearer {
			req.Header.Set("Authorization", "Bearer network-test-token")
		}
		req.Header.Set("X-Forwarded-For", "2001:db8::1234")
		resp := httptest.NewRecorder()
		handler.ServeHTTP(resp, req)
		return resp.Code, resp.Body.String(), resp.Header().Get("Location")
	}
	for _, tt := range []struct {
		target   string
		redirect string
	}{
		{"/OAUTH/AUTHORIZE", ""},
		{"/oauth/authorize/", ""},
		{"/oauth//authorize", "/oauth/authorize"},
		{"/oauth/%61uthorize", ""},
	} {
		status, body, location := send(tt.target, true)
		if tt.redirect != "" {
			if status != http.StatusFound || location != tt.redirect {
				t.Errorf("canonical path %s = %d location %q, want a redirect to %s", tt.target, status, location, tt.redirect)
			}
			continue
		}
		if status != http.StatusForbidden || !strings.Contains(body, "Network not allowed") {
			t.Errorf("browser authorize path %s = %d %s, want the network refusal", tt.target, status, body)
		}
	}
	for _, tt := range []struct {
		target   string
		redirect string
	}{
		{"/.WELL-KNOWN/OAUTH-AUTHORIZATION-SERVER", ""},
		{"/.well-known/oauth-authorization-server/", ""},
		{"/.well-known//oauth-authorization-server", "/.well-known/oauth-authorization-server"},
		{"/.well-known/oauth-%61uthorization-server", ""},
	} {
		status, body, location := send(tt.target, false)
		if tt.redirect != "" {
			if status != http.StatusFound || location != tt.redirect {
				t.Errorf("canonical metadata path %s = %d location %q, want a redirect to %s", tt.target, status, location, tt.redirect)
			}
			continue
		}
		if status == http.StatusForbidden && strings.Contains(body, "network_not_allowed") {
			t.Errorf("OAuth metadata path %s got the network refusal", tt.target)
		}
	}
}

func TestOAuthNetworkAccessTokenExchangeIsAProgramsRequest(t *testing.T) {
	pool := testdb.Open(t)
	store := netaccess.NewStore(pool, nil)
	if _, err := store.Save(t.Context(), "on", []netaccess.NetworkInput{
		{ID: "people", Name: "People", Range: "203.0.113.0/24", Use: "all"},
		{ID: "proxy", Name: "Proxy", Range: "192.0.2.0/24", Use: "all"},
		{ID: "ci", Name: "CI", Range: "198.51.100.0/24", Use: "tokens"},
	}, uuid.Nil, uuid.Nil, "203.0.113.1", nil); err != nil {
		t.Fatal(err)
	}
	follower := netaccess.NewFollower(store, nil)
	if err := follower.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	api := httpapi.New(httpapi.Deps{NetworkAccess: follower, NetworkKey: "network-test-key"})
	door, err := sitecache.NewApp(sitecache.Config{
		Origin: "http://renderer.invalid", APIOrigin: "http://api.invalid",
		OAuthAPITransport: sitecache.NewInProcessAPITransport(api), NetworkAccess: follower, NetworkKey: "network-test-key",
		Cache: sitecache.NewMemoryStore(1 << 20), Timeout: time.Second, TrustedProxies: []string{"192.0.2.1/32"},
	})
	if err != nil {
		t.Fatal(err)
	}
	handler := adaptor.FiberApp(door)
	for _, tt := range []struct {
		forwarded, bearer string
		want              int
	}{
		{"198.51.100.4", "", 400},
		{"198.51.100.4", "Bearer made-up", 400},
		{"100.64.0.4", "Bearer made-up", 403},
		// The proxy was trusted after its range was allowed.
		{"unknown", "", 403},
	} {
		req := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader("grant_type=nonsense"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("X-Forwarded-For", tt.forwarded)
		if tt.bearer != "" {
			req.Header.Set("Authorization", tt.bearer)
		}
		resp := httptest.NewRecorder()
		handler.ServeHTTP(resp, req)
		if resp.Code != tt.want {
			t.Errorf("%s with %q = %d %s, want %d", tt.forwarded, tt.bearer, resp.Code, resp.Body.String(), tt.want)
		}
	}
}
