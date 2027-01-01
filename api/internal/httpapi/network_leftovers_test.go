package httpapi_test

import (
	"context"
	"fmt"
	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5/pgxpool"
	"gocms/api/internal/auth"
	"gocms/api/internal/testdb"
	"io"
	"net"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/netaccess"
)

func TestNetworkAccessCheckRefusesTrustedProxyAddress(t *testing.T) {
	var store *netaccess.Store
	app, _ := newApp(t, func(d *httpapi.Deps) {
		store = netaccess.NewStore(d.Pool, nil)
		d.NetworkAccessStore = store
		_, proxy, err := net.ParseCIDR("192.0.2.2/32")
		if err != nil {
			t.Fatal(err)
		}
		d.TrustedProxies = []*net.IPNet{proxy}
	})
	if _, err := store.Save(t.Context(), "watch", officeNetwork, uuid.Nil, uuid.Nil, "192.0.2.1", nil); err != nil {
		t.Fatal(err)
	}
	status, body := request(t, app, "POST", "/api/v1/admin/security/network-access/check", adminToken, `{"address":"192.0.2.2"}`)
	if status != 200 || !strings.Contains(string(body), `"allowed_for_people":false`) || !strings.Contains(string(body), `"allowed_for_tokens":false`) {
		t.Fatalf("check = %d %s, want both callers refused", status, body)
	}
}

func TestNetworkAccessReadBackHasDeadline(t *testing.T) {
	for _, confirm := range []bool{false, true} {
		t.Run(fmt.Sprint(confirm), func(t *testing.T) {
			pool := testdb.Open(t)
			cfg := pool.Config()
			cfg.MaxConns = 1
			reader, err := pgxpool.NewWithConfig(t.Context(), cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer reader.Close()
			held, err := reader.Acquire(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer held.Release()
			store := netaccess.NewStore(pool, nil)
			app, _ := newAppWithPool(t, pool, func(d *httpapi.Deps) {
				d.NetworkAccessStore = store
				d.NetworkAccess = netaccess.NewFollower(netaccess.NewStore(reader, nil), nil)
				d.NetworkAccessOff = true
			})
			personWithPassword(t, pool, "deadline@example.test")
			if _, err := pool.Exec(t.Context(), `UPDATE users SET role = 'administrator' WHERE email = 'deadline@example.test'`); err != nil {
				t.Fatal(err)
			}
			cookie := sessionCookie(t, login(t, app, "deadline@example.test", sessionPassword))
			method, path, body := "PUT", "/api/v1/admin/security/network-access", `{"mode":"off","networks":[]}`
			if confirm {
				state, err := store.Save(t.Context(), "on", []netaccess.NetworkInput{{ID: "local", Name: "Local", Range: "0.0.0.0/32", Use: "all"}}, uuid.Nil, uuid.Nil, "0.0.0.0", nil)
				if err != nil {
					t.Fatal(err)
				}
				method, path, body = "POST", path+"/confirm", `{"version":"`+state.Version.String()+`"}`
			}
			req := httptest.NewRequest(method, path, strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set(auth.CSRFHeader, "1")
			req.AddCookie(cookie)
			start := time.Now()
			resp, err := app.Test(req, fiber.TestConfig{Timeout: 6 * time.Second})
			if err != nil {
				t.Fatalf("read-back did not return 200 within six seconds: %v", err)
			}
			defer func() { _ = resp.Body.Close() }()
			if resp.StatusCode != 200 || time.Since(start) > 6*time.Second {
				t.Fatalf("read-back status = %d after %s", resp.StatusCode, time.Since(start))
			}
			state, err := store.Read(context.WithoutCancel(t.Context()))
			if err != nil {
				t.Fatal(err)
			}
			if state.Version == uuid.Nil || state.ConfirmBy != nil {
				t.Fatalf("saved state = %+v", state)
			}
		})
	}
}

func TestNetworkAccessConfirmRefusesTrustedProxyAddress(t *testing.T) {
	pool := testdb.Open(t)
	store := netaccess.NewStore(pool, nil)
	app, _ := newAppWithPool(t, pool, func(d *httpapi.Deps) {
		d.NetworkAccessStore = store
		d.NetworkAccessOff = true
		_, proxy, err := net.ParseCIDR("0.0.0.0/32")
		if err != nil {
			t.Fatal(err)
		}
		d.TrustedProxies = []*net.IPNet{proxy}
	})
	personWithPassword(t, pool, "confirm-proxy@example.test")
	if _, err := pool.Exec(t.Context(), `UPDATE users SET role='administrator' WHERE email='confirm-proxy@example.test'`); err != nil {
		t.Fatal(err)
	}
	cookie := sessionCookie(t, login(t, app, "confirm-proxy@example.test", sessionPassword))
	state, err := store.Save(t.Context(), "on", []netaccess.NetworkInput{{ID: "local", Name: "Local", Range: "0.0.0.0/32", Use: "all"}}, uuid.Nil, uuid.Nil, "0.0.0.0", nil)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/api/v1/admin/security/network-access/confirm", strings.NewReader(`{"version":"`+state.Version.String()+`"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(auth.CSRFHeader, "1")
	req.AddCookie(cookie)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 422 || !strings.Contains(string(body), `"code":"would_lock_out"`) {
		t.Fatalf("confirmation = %d %s, want would_lock_out", resp.StatusCode, body)
	}
	after, err := store.Read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if after.ConfirmBy == nil || after.Version != state.Version {
		t.Fatalf("refused confirmation changed state: %+v", after)
	}
}
