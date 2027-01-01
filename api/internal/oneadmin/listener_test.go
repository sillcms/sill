package oneadmin

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMediaProxyBoundsTheFrontDoorDial(t *testing.T) {
	before := mediaFrontDoorDialer.Timeout
	mediaFrontDoorDialer.Timeout = 50 * time.Millisecond
	t.Cleanup(func() { mediaFrontDoorDialer.Timeout = before })
	handler := NewHandler(Config{SiteOrigin: "http://192.0.2.1:81"})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	type result struct {
		elapsed time.Duration
		code    int
	}
	done := make(chan result, 1)
	go func() {
		start := time.Now()
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/media/photo.png", nil).WithContext(ctx))
		done <- result{elapsed: time.Since(start), code: res.Code}
	}()

	select {
	case got := <-done:
		if got.elapsed > 450*time.Millisecond {
			t.Errorf("dial answer took %s, want the shortened dial limit, not the caller's cancellation", got.elapsed)
		}
		if got.code != http.StatusBadGateway {
			t.Errorf("status = %d, want 502", got.code)
		}
	case <-time.After(500 * time.Millisecond):
		cancel()
		<-done
		t.Fatal("an unreachable front door held the request past its dial limit")
	}
}

func TestUnknownNonFilePathFallsBackToIndexWithoutCache(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "index.html"), "<html>admin</html>")
	handler := NewHandler(Config{Root: root, APIOrigin: "http://127.0.0.1:8795"})

	req := httptest.NewRequest(http.MethodGet, "/entries/entry-1", nil)
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)

	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", res.Code)
	}
	if got := res.Body.String(); got != "<html>admin</html>" {
		t.Errorf("body = %q, want index.html", got)
	}
	if got := res.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
	wantCSP := "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob: https: http:; font-src 'self'; connect-src 'self'; form-action 'self'; frame-src https: http:; object-src 'none'; base-uri 'none'; frame-ancestors 'none'"
	if got := res.Header().Get("Content-Security-Policy"); got != wantCSP {
		t.Errorf("Content-Security-Policy = %q, want %q", got, wantCSP)
	}
	for name, want := range map[string]string{
		"X-Content-Type-Options":     "nosniff",
		"X-Frame-Options":            "DENY",
		"Referrer-Policy":            "no-referrer",
		"Cross-Origin-Opener-Policy": "same-origin",
	} {
		if got := res.Header().Get(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestStaticFileCacheAndMissingFile(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "index.html"), "index")
	writeFile(t, filepath.Join(root, "assets", "index-a1b2c3d4.js"), "hashed")
	writeFile(t, filepath.Join(root, "assets", "plain.js"), "plain")
	handler := NewHandler(Config{Root: root, APIOrigin: "http://127.0.0.1:8795"})

	for _, tc := range []struct {
		path  string
		cache string
	}{
		{"/assets/index-a1b2c3d4.js", "public, max-age=31536000, immutable"},
		{"/assets/plain.js", "no-cache"},
	} {
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if res.Code != http.StatusOK {
			t.Fatalf("%s status = %d, want 200", tc.path, res.Code)
		}
		if got := res.Header().Get("Cache-Control"); got != tc.cache {
			t.Errorf("%s Cache-Control = %q, want %q", tc.path, got, tc.cache)
		}
	}

	res := httptest.NewRecorder()
	handler.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/assets/missing.js", nil))
	if res.Code != http.StatusNotFound {
		t.Fatalf("missing file status = %d, want 404", res.Code)
	}
	if strings.Contains(res.Body.String(), "index") {
		t.Error("missing file fell back to index.html")
	}
}

func TestSymlinkOutsideRootIsNotServed(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	writeFile(t, filepath.Join(root, "index.html"), "index")
	writeFile(t, filepath.Join(outside, "secret.txt"), "outside secret")
	if err := os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(root, "linked.txt")); err != nil {
		t.Fatalf("link outside file: %v", err)
	}
	handler := NewHandler(Config{Root: root, APIOrigin: "http://127.0.0.1:8795"})

	res := httptest.NewRecorder()
	handler.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/linked.txt", nil))
	if res.Code != http.StatusNotFound {
		t.Fatalf("linked file status = %d, want 404", res.Code)
	}
	if strings.Contains(res.Body.String(), "outside secret") {
		t.Fatal("linked file served content outside the admin root")
	}
}

func TestAPIProxyBelievesForwardedHeadersFromATrustedProxy(t *testing.T) {
	type seen struct {
		proto       string
		forwarded   []string
		cloudflare  []string
		googleIAP   []string
		unsignedCF  string
		unsignedGgl string
	}
	seenCh := make(chan seen, 2)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenCh <- seen{proto: r.Header.Get("X-Forwarded-Proto"), forwarded: r.Header.Values("X-Forwarded-For"), cloudflare: r.Header.Values("Cf-Access-Jwt-Assertion"), googleIAP: r.Header.Values("x-goog-iap-jwt-assertion"), unsignedCF: r.Header.Get("Cf-Access-Authenticated-User-Email"), unsignedGgl: r.Header.Get("x-goog-authenticated-user-email")}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer upstream.Close()
	_, trustedProxy, err := net.ParseCIDR("192.0.2.1/32")
	if err != nil {
		t.Fatalf("parse trusted proxy: %v", err)
	}
	handler := NewHandler(Config{Root: t.TempDir(), APIOrigin: upstream.URL, TrustedProxies: []*net.IPNet{trustedProxy}})

	for _, visitor := range []string{"203.0.113.9", "203.0.113.10"} {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/session", nil)
		req.Header.Set("X-Forwarded-Proto", "https")
		req.Header.Set("X-Forwarded-For", visitor)
		req.Header.Add("Cf-Access-Jwt-Assertion", "cf-one")
		req.Header.Add("Cf-Access-Jwt-Assertion", "cf-two")
		req.Header.Set("x-goog-iap-jwt-assertion", "iap-one")
		req.Header.Set("Cf-Access-Authenticated-User-Email", "person@example.test")
		req.Header.Set("x-goog-authenticated-user-email", "person@example.test")
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)

		if res.Code != http.StatusNoContent {
			t.Fatalf("status = %d, want 204", res.Code)
		}
		got := <-seenCh
		wantForwarded := visitor + ", 192.0.2.1"
		if len(got.forwarded) != 1 || got.forwarded[0] != wantForwarded {
			t.Errorf("upstream X-Forwarded-For = %#v, want %q", got.forwarded, wantForwarded)
		}
		if got.proto != "https" {
			t.Errorf("upstream X-Forwarded-Proto = %q, want https from the trusted proxy", got.proto)
		}
		if len(got.cloudflare) != 2 || got.cloudflare[0] != "cf-one" || got.cloudflare[1] != "cf-two" || len(got.googleIAP) != 1 || got.googleIAP[0] != "iap-one" {
			t.Errorf("upstream signed passes = Cloudflare %#v Google %#v, want both unchanged", got.cloudflare, got.googleIAP)
		}
		if got.unsignedCF != "person@example.test" || got.unsignedGgl != "person@example.test" {
			t.Errorf("upstream unsigned gateway headers = %q %q, want them passed unchanged to a listener that never trusts them", got.unsignedCF, got.unsignedGgl)
		}
	}
}

func TestAPIProxyReplacesForwardedHeadersFromAnUntrustedPeer(t *testing.T) {
	type seen struct {
		path      string
		host      string
		proto     string
		forwarded []string
	}
	seenCh := make(chan seen, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenCh <- seen{path: r.URL.String(), host: r.Host, proto: r.Header.Get("X-Forwarded-Proto"), forwarded: r.Header.Values("X-Forwarded-For")}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer upstream.Close()
	handler := NewHandler(Config{Root: t.TempDir(), APIOrigin: upstream.URL})

	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/session?x=1", nil)
	req.Host = "admin.example.test"
	req.Header.Set("X-Forwarded-Proto", "https")
	req.Header.Set("X-Forwarded-For", "203.0.113.9")
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)

	if res.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", res.Code)
	}
	got := <-seenCh
	if got.path != "/api/v1/admin/session?x=1" {
		t.Errorf("upstream path = %q", got.path)
	}
	if got.host != "admin.example.test" {
		t.Errorf("upstream Host = %q, want admin.example.test", got.host)
	}
	if got.proto != "http" {
		t.Errorf("upstream X-Forwarded-Proto = %q, want the observed http scheme, not the forged https", got.proto)
	}
	if len(got.forwarded) != 1 || got.forwarded[0] != "192.0.2.1" {
		t.Errorf("upstream X-Forwarded-For = %#v, want only the direct peer 192.0.2.1 so an untrusted peer cannot forge it", got.forwarded)
	}
}
