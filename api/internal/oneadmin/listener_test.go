package oneadmin

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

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
