package sitecache_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3/middleware/adaptor"
	"github.com/google/uuid"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/netaccess"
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
