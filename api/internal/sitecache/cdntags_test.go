package sitecache

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestFrontDoorSendsPageTagsToCDN(t *testing.T) {
	cases := []struct {
		header, want string
	}{
		{"Cache-Tag", "entry:1,lang:en,site"},
		{"Surrogate-Key", "entry:1 lang:en site"},
	}
	for _, tc := range cases {
		t.Run(tc.header, func(t *testing.T) {
			var renders atomic.Int64
			server := httptest.NewServer(htmlOrigin(&renders, "entry:1, lang:en, site"))
			t.Cleanup(server.Close)
			app, err := NewApp(Config{Origin: server.URL, Cache: NewMemoryStore(1 << 20), Timeout: time.Second, CDNTagHeader: tc.header})
			if err != nil {
				t.Fatalf("NewApp: %v", err)
			}
			for _, state := range []string{"miss", "hit"} {
				status, header, _ := request(t, app, http.MethodGet, "/about/", nil)
				if status != http.StatusOK {
					t.Fatalf("%s status = %d, want 200", state, status)
				}
				if got := header.Get(tc.header); got != tc.want {
					t.Fatalf("%s %s = %q, want %q", state, tc.header, got, tc.want)
				}
			}
			if renders.Load() != 1 {
				t.Fatalf("renders = %d, want 1", renders.Load())
			}
		})
	}
}

func TestFrontDoorSendsNoCDNTagsByDefault(t *testing.T) {
	var renders atomic.Int64
	app, _ := newTestDoor(t, htmlOrigin(&renders, "entry:1, site"), nil, nil)
	_, header, _ := request(t, app, http.MethodGet, "/about/", nil)
	if got := header.Get("Cache-Tag"); got != "" {
		t.Fatalf("Cache-Tag = %q without a CDN tag header configured", got)
	}
}
