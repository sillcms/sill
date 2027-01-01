package httpapi

import (
	"bytes"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/netaccess"
	"gocms/api/internal/oneadmin"
	"gocms/api/internal/testdb"
)

// adminPort is the one-container admin listener with the real API behind it.
func adminPort(t *testing.T, app *fiber.App) http.Handler {
	t.Helper()
	return adminPortWithProxies(t, app, nil)
}

func adminPortWithProxies(t *testing.T, app *fiber.App, trustedProxies []*net.IPNet) http.Handler {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	served := make(chan error, 1)
	go func() { served <- app.Listener(ln, fiber.ListenConfig{DisableStartupMessage: true}) }()
	t.Cleanup(func() {
		if err := app.Shutdown(); err != nil {
			t.Error(err)
		}
		if err := <-served; err != nil {
			t.Error(err)
		}
	})
	origin := "http://" + ln.Addr().String()
	awaitServing(t, origin)
	return oneadmin.NewHandler(oneadmin.Config{Root: t.TempDir(), APIOrigin: origin, TrustedProxies: trustedProxies})
}

// awaitServing returns once the API answers. Shutdown before Fiber serves does
// nothing, and the cleanup would then wait for ever.
func awaitServing(t *testing.T, origin string) {
	t.Helper()
	client := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	res, err := client.Get(origin + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
}

func throughAdminPort(h http.Handler, method, target, body string, header http.Header) (*http.Response, string) {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	for name, values := range header {
		req.Header[name] = values
	}
	res := httptest.NewRecorder()
	h.ServeHTTP(res, req)
	out, _ := io.ReadAll(res.Body)
	return res.Result(), string(out)
}

func TestAdminPortRefusesTheRestOfTheAPI(t *testing.T) {
	f := newDeployNamesApp(t)
	port := adminPort(t, f.app)

	for _, tc := range []struct{ method, target string }{
		{http.MethodGet, "/api/public/v1/redirects"},
		{http.MethodGet, "/api/public/v1/entries?lang=en"},
		{http.MethodGet, "/api/public/v1/globals/en"},
		{http.MethodPost, "/api/public/v1/settings"},
		{http.MethodHead, "/api/public/v1/settings"},
		{http.MethodGet, "/api/public/v1/settings/"},
		{http.MethodGet, "/api/internal/comments/form/0b0e7f5e-2f0a-4d8e-9d55-0f6f3a1f2b10"},
		{http.MethodGet, "/api/v1/openapi.json"},
		{http.MethodGet, "/api/v1/administrators"},
		{http.MethodGet, "/api"},
		{http.MethodGet, "/api/../mcp"},
		{http.MethodGet, "/api/%2e%2e/mcp"},
		{http.MethodGet, "/api/../healthz"},
		{http.MethodGet, "/api/%2e%2e/healthz"},
		{http.MethodGet, "/api/../.well-known/oauth-authorization-server"},
		{http.MethodGet, "/api/v1/admin/../../public/v1/redirects"},
		{http.MethodGet, "/api/v1/admin/%2E%2E/%2E%2E/public/v1/redirects"},
		{http.MethodGet, "/api/v1/admin/.%2e/.%2e/public/v1/redirects"},
		{http.MethodGet, "/api/v1/admin/%2e/session"},
		{http.MethodGet, "/api/v1/admin%2Fsession"},
		{http.MethodGet, "/api/v1/admin/..%2f..%2f..%2fmcp"},
	} {
		res, body := throughAdminPort(port, tc.method, tc.target, "", nil)
		// The listener's own 404, so the request never reached the API.
		if res.StatusCode != http.StatusNotFound || body != "404 page not found\n" {
			t.Errorf("%s %s = %d %.60q, want the listener's 404", tc.method, tc.target, res.StatusCode, body)
		}
	}
}

func TestAdminPortServesWhatTheAdminCalls(t *testing.T) {
	f := newDeployNamesApp(t)
	const email, password = "oneport@example.test", "a long enough password"
	store := auth.NewStore(f.pool)
	if _, err := store.CreateUser(t.Context(), email, "Person", auth.RoleEditor); err != nil {
		t.Fatal(err)
	}
	token, _, err := store.CreateResetToken(t.Context(), email)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.ResetPassword(t.Context(), token, password); err != nil {
		t.Fatal(err)
	}
	port := adminPort(t, f.app)

	res, body := throughAdminPort(port, http.MethodPost, "/api/v1/admin/session",
		`{"email":"`+email+`","password":"`+password+`"}`,
		http.Header{"Content-Type": {"application/json"}, auth.CSRFHeader: {"1"}})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("sign-in = %d %s, want 200", res.StatusCode, body)
	}
	signedIn := http.Header{}
	for _, c := range res.Cookies() {
		signedIn.Add("Cookie", c.Name+"="+c.Value)
	}

	if res, body := throughAdminPort(port, http.MethodGet, "/api/v1/admin/session", "", signedIn); res.StatusCode != http.StatusOK || !strings.Contains(body, email) {
		t.Errorf("admin read = %d %s, want 200 with %s", res.StatusCode, body, email)
	}

	var upload bytes.Buffer
	w := multipart.NewWriter(&upload)
	part, err := w.CreateFormFile("file", "photo.png")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write(namesPNG(t))
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	header := signedIn.Clone()
	header.Set("Content-Type", w.FormDataContentType())
	header.Set(auth.CSRFHeader, "1")
	if res, body := throughAdminPort(port, http.MethodPost, "/api/v1/admin/media", upload.String(), header); res.StatusCode != http.StatusCreated {
		t.Errorf("upload = %d %s, want 201", res.StatusCode, body)
	}

	// The single sign-on callback is under /api/v1/admin; without a provider the
	// API answers it, so the body is not the listener's own 404.
	if res, body := throughAdminPort(port, http.MethodGet, "/api/v1/admin/session/oidc/callback?state=x", "", nil); body == "404 page not found\n" {
		t.Errorf("sign-on callback = %d, refused by the listener", res.StatusCode)
	}

	if res, body := throughAdminPort(port, http.MethodGet, "/api/public/v1/settings", "", nil); res.StatusCode != http.StatusOK || !strings.Contains(body, `"data"`) {
		t.Errorf("settings read = %d %s, want 200 with data", res.StatusCode, body)
	}
}

func TestAdminPortAppliesNetworkAccessToForwardedVisitor(t *testing.T) {
	pool := testdb.Open(t)
	store := netaccess.NewStore(pool, nil)
	if _, err := store.Save(t.Context(), "on", []netaccess.NetworkInput{{ID: "office", Name: "Office", Range: "203.0.113.0/24", Use: "all"}}, uuid.Nil, uuid.Nil, "203.0.113.1", nil); err != nil {
		t.Fatal(err)
	}
	follower := netaccess.NewFollower(store, nil)
	if err := follower.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	_, operatorProxy, _ := net.ParseCIDR("192.0.2.1/32")
	_, loopback, _ := net.ParseCIDR("127.0.0.1/32")
	app := New(Deps{
		Pool: pool, Auth: auth.NewStore(pool), NetworkAccess: follower,
		TrustedProxies: []*net.IPNet{loopback, operatorProxy},
	})
	port := adminPortWithProxies(t, app, []*net.IPNet{operatorProxy})
	send := func(visitor string) (int, string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/users", nil)
		req.RemoteAddr = "192.0.2.1:4444"
		req.Header.Set("X-Forwarded-For", visitor)
		res := httptest.NewRecorder()
		port.ServeHTTP(res, req)
		out, _ := io.ReadAll(res.Body)
		return res.Code, string(out)
	}
	status, body := send("203.0.113.9")
	if status != http.StatusUnauthorized || strings.Contains(body, "network_not_allowed") {
		t.Fatalf("allowed visitor = %d %s, want the API's unauthenticated 401", status, body)
	}
	status, body = send("198.51.100.9")
	if status != http.StatusForbidden || !strings.Contains(body, `"code":"network_not_allowed"`) {
		t.Fatalf("outside visitor = %d %s, want network refusal", status, body)
	}
}
