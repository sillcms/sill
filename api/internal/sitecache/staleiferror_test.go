package sitecache

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestCacheControlStaleIfErrorPerKind(t *testing.T) {
	var mu sync.Mutex
	renders := map[string]int{}
	var down atomic.Bool
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if down.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		mu.Lock()
		renders[r.URL.Path]++
		mu.Unlock()
		switch r.URL.Path {
		case "/blog/":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("X-Cache-Tags", "list:post:en, lang:en, site")
		case "/hello/":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("X-Cache-Tags", "entry:one, lang:en, site")
		case "/hello.md":
			w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
			w.Header().Set("X-Cache-Tags", "entry:one, lang:en, site")
		case "/sitemap-index.xml":
			w.Header().Set("Content-Type", "application/xml; charset=utf-8")
			w.Header().Set("X-Cache-Tags", "site")
		case "/sitemap-en.xml":
			w.Header().Set("Content-Type", "application/xml; charset=utf-8")
			w.Header().Set("X-Cache-Tags", "list:post:en, list:page:en, lang:en, site")
		default:
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = io.WriteString(w, "body of "+r.URL.Path)
	})
	server := httptest.NewServer(origin)
	t.Cleanup(server.Close)
	base := time.Now()
	var now atomic.Int64
	now.Store(base.UnixNano())
	app, err := NewApp(Config{
		Origin:  server.URL,
		Cache:   NewMemoryStore(1 << 20),
		Timeout: time.Second,
		Now:     func() time.Time { return time.Unix(0, now.Load()) },
	})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}

	const page = "public, s-maxage=60, stale-while-revalidate=600, stale-if-error=86400"
	const entry = "public, s-maxage=60, stale-while-revalidate=600, stale-if-error=604800"
	tests := []struct {
		name, path, accept, want string
	}{
		{"listing page", "/blog/", "", page},
		{"entry", "/hello/", "", entry},
		{"entry markdown mirror", "/hello/", "text/markdown", entry},
		{"sitemap index", "/sitemap-index.xml", "", entry},
		{"language sitemap", "/sitemap-en.xml", "", entry},
	}
	for _, test := range tests {
		headers := map[string]string{}
		if test.accept != "" {
			headers["Accept"] = test.accept
		}
		// A miss, a hit and, with the renderer down, the stale copy all carry it.
		for _, phase := range []string{"miss", "hit", "stale"} {
			if phase == "stale" {
				down.Store(true)
				now.Store(base.Add(2 * defaultCacheTTL).UnixNano())
			}
			status, header, _ := request(t, app, http.MethodGet, test.path, headers)
			if status != http.StatusOK {
				t.Fatalf("%s %s: status %d, want 200", test.name, phase, status)
			}
			if got := header.Get("Cache-Control"); got != test.want {
				t.Fatalf("%s %s: Cache-Control = %q, want %q", test.name, phase, got, test.want)
			}
		}
		down.Store(false)
		now.Store(base.UnixNano())
	}
	mu.Lock()
	defer mu.Unlock()
	if n := renders["/sitemap-en.xml"]; n != 1 {
		t.Fatalf("language sitemap rendered %d times, want 1 cached render", n)
	}
}
