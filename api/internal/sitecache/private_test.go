package sitecache

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"gocms/api/internal/auth"
)

var cdnCacheHeaders = []string{"Cache-Tag", "CDN-Cache-Control", "Surrogate-Key", "Edge-Cache-Tag"}

func TestCredentialedResponsesArePrivate(t *testing.T) {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("X-Cache-Tags", "entry:1, site")
		w.Header().Set("Cache-Tag", "upstream")
		w.Header().Set("CDN-Cache-Control", "max-age=3600")
		w.Header().Set("Surrogate-Key", "upstream")
		_, _ = w.Write([]byte("<html>page</html>"))
	}))
	t.Cleanup(origin.Close)
	app, err := NewApp(Config{Origin: origin.URL, Cache: NewMemoryStore(1 << 20), Timeout: time.Second, CDNTagHeader: "Edge-Cache-Tag"})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}

	// Without credentials the page is public and tagged, so each case below
	// proves the rule removed something.
	_, header, _ := request(t, app, http.MethodGet, "/about/", nil)
	if got := header.Get("Cache-Control"); got != cacheControlValue(defaultCacheTTL) {
		t.Fatalf("anonymous Cache-Control = %q", got)
	}
	for _, name := range cdnCacheHeaders {
		if header.Get(name) == "" {
			t.Fatalf("anonymous response has no %s", name)
		}
	}

	cases := []struct {
		name    string
		path    string
		headers map[string]string
	}{
		{"session", "/about/", map[string]string{"Cookie": auth.SessionCookieName + "=abc"}},
		{"api token", "/about/", map[string]string{"Authorization": "Bearer cms_abc"}},
		{"preview token", "/preview/abc/", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, header, _ := request(t, app, http.MethodGet, tc.path, tc.headers)
			if status != http.StatusOK {
				t.Fatalf("status = %d, want 200", status)
			}
			if got := header.Get("Cache-Control"); got != "private, no-store" {
				t.Fatalf("Cache-Control = %q, want private, no-store", got)
			}
			for _, name := range cdnCacheHeaders {
				if got := header.Get(name); got != "" {
					t.Fatalf("%s = %q, want none", name, got)
				}
			}
		})
	}
}
