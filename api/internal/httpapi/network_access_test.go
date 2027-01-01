package httpapi_test

import (
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/netaccess"
	"gocms/api/internal/testdb"
)

func TestNetworkAccessRefusesBeforeCredentials(t *testing.T) {
	pool := testdb.Open(t)
	store := netaccess.NewStore(pool, nil)
	_, err := store.Save(t.Context(), "on", []netaccess.NetworkInput{{ID: "office", Name: "Office", Range: "192.0.2.0/24", Use: "all"}}, uuid.Nil, uuid.Nil, "192.0.2.1", nil)
	if err != nil {
		t.Fatal(err)
	}
	follower := netaccess.NewFollower(store, nil)
	app, _ := newAppWithPool(t, pool, func(d *httpapi.Deps) { d.NetworkAccess = follower })
	resp, err := app.Test(httptest.NewRequest("GET", "/api/v1/admin/me", nil))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 503 {
		t.Fatalf("uninitialized status = %d", resp.StatusCode)
	}
	if err := follower.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{
		"/api/v1/admin/me", "/api/v1/admin/login", "/API/V1/ADMIN/login", "/api/v1/admin/login/",
		"/api//v1/admin/login", "/api/v1/%61dmin/login", "/mcp", "/MCP/", "/oauth/token", "/oauth/authorize",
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
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode != 403 || resp.Header.Get("Cache-Control") != "no-store" {
				t.Fatalf("status = %d, headers = %v, body = %s", resp.StatusCode, resp.Header, body)
			}
			if path != "/oauth/authorize" && !strings.Contains(string(body), `"code":"network_not_allowed"`) {
				t.Fatalf("body = %s", body)
			}
			if strings.Contains(string(body), "Office") || strings.Contains(string(body), "secret") {
				t.Fatalf("private detail in %s", body)
			}
		})
	}
}
