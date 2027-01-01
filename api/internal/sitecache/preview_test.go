package sitecache

import (
	"bytes"
	"context"
	"gocms/api/internal/logging"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const testPreviewToken = "pv_0123456789abcdef"

func TestPreviewIsRenderedEveryTimeAndNeverShared(t *testing.T) {
	var renders atomic.Int64
	var paths []string
	cache := NewMemoryStore(1 << 20)
	app, _ := newTestDoor(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		renders.Add(1)
		paths = append(paths, r.URL.Path)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "public, s-maxage=60")
		w.Header().Set("X-Cache-Tags", "entry:1")
		w.Header().Set("ETag", `"draft"`)
		_, _ = w.Write([]byte("<h1>Draft</h1>"))
	}), cache, nil)

	for _, path := range []string{"/preview/" + testPreviewToken, "/preview/" + testPreviewToken + "/"} {
		status, header, body := request(t, app, http.MethodGet, path, nil)
		if status != http.StatusOK || string(body) != "<h1>Draft</h1>" {
			t.Fatalf("GET %s = %d %q", path, status, body)
		}
		if got := header.Get("Cache-Control"); got != "private, no-store" {
			t.Errorf("Cache-Control = %q, want private, no-store", got)
		}
		if header.Get("X-Cache-Tags") != "" || header.Get("ETag") != "" {
			t.Errorf("cache headers leaked: %v", header)
		}
		if header.Get("X-Robots-Tag") != "noindex, nofollow" || header.Get("Referrer-Policy") != "no-referrer" {
			t.Errorf("privacy headers = %v", header)
		}
	}
	if renders.Load() != 2 {
		t.Fatalf("renders = %d, want one per request", renders.Load())
	}
	for _, path := range paths {
		if path != "/preview/"+testPreviewToken+"/" {
			t.Errorf("renderer asked for %q", path)
		}
	}
	if _, ok, _ := cache.Get(t.Context(), "/preview/"+testPreviewToken+"/"); ok {
		t.Fatal("preview stored in the page cache")
	}
}

func TestPreviewSectionIsRenderedEveryTimeAndNeverShared(t *testing.T) {
	var paths []string
	cache := NewMemoryStore(1 << 20)
	app, _ := newTestDoor(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "public, s-maxage=60")
		if r.Header.Get("Origin") == "null" {
			w.Header().Set("Access-Control-Allow-Origin", "null")
		}
		_, _ = w.Write([]byte("<section>Hero</section>"))
	}), cache, nil)

	path := "/preview/lp_0123456789abcdef/section/hero"
	for range 2 {
		status, header, body := request(t, app, http.MethodGet, path, map[string]string{"Origin": "null"})
		if status != http.StatusOK || string(body) != "<section>Hero</section>" {
			t.Fatalf("GET %s = %d %q", path, status, body)
		}
		if got := header.Get("Cache-Control"); got != "private, no-store" {
			t.Errorf("Cache-Control = %q, want private, no-store", got)
		}
		if got := header.Get("Access-Control-Allow-Origin"); got != "null" {
			t.Errorf("Access-Control-Allow-Origin = %q, want the renderer's", got)
		}
	}
	status, header, _ := request(t, app, http.MethodGet, path, map[string]string{"Origin": "https://other.example"})
	if status != http.StatusOK || header.Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("GET with another Origin = %d ACAO %q, want 200 with none", status, header.Get("Access-Control-Allow-Origin"))
	}
	if len(paths) != 3 || paths[0] != path+"/" {
		t.Fatalf("renderer asked for %q, want %s/ once per request", paths, path)
	}
	if _, ok, _ := cache.Get(t.Context(), path+"/"); ok {
		t.Fatal("section stored in the page cache")
	}
}

func TestThemePreviewPagesAreNeverShared(t *testing.T) {
	var paths []string
	cache := NewMemoryStore(1 << 20)
	app, _ := newTestDoor(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.EscapedPath())
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "public, s-maxage=60")
		w.Header().Set("X-Cache-Tags", "site")
		_, _ = w.Write([]byte("<h1>Page</h1>"))
	}), cache, nil)

	base := "/preview/lp_0123456789abcdef/site/"
	asked := []string{base, base, base + "blog/hello/", base + "%D7%A9%D7%9C%D7%95%D7%9D"}
	for _, path := range asked {
		status, header, body := request(t, app, http.MethodGet, path, nil)
		if status != http.StatusOK || string(body) != "<h1>Page</h1>" {
			t.Fatalf("GET %s = %d %q", path, status, body)
		}
		if header.Get("Cache-Control") != "private, no-store" || header.Get("X-Robots-Tag") != "noindex, nofollow" || header.Get("Referrer-Policy") != "no-referrer" || header.Get("X-Cache-Tags") != "" {
			t.Errorf("GET %s headers = %v, want a page that is not stored or indexed", path, header)
		}
	}
	want := []string{base, base, base + "blog/hello/", base + "%D7%A9%D7%9C%D7%95%D7%9D/"}
	if !slices.Equal(paths, want) {
		t.Fatalf("renderer asked for %q, want %q", paths, want)
	}
	for _, path := range want {
		if _, ok, _ := cache.Get(t.Context(), path); ok {
			t.Errorf("%s is stored in the page cache", path)
		}
	}
}

func TestPreviewStatesFromTheRenderer(t *testing.T) {
	status := http.StatusGone
	app, _ := newTestDoor(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(status)
		_, _ = w.Write([]byte("<h1>Expired</h1>"))
	}), nil, nil)

	got, _, body := request(t, app, http.MethodGet, "/preview/"+testPreviewToken+"/", nil)
	if got != http.StatusGone || string(body) != "<h1>Expired</h1>" {
		t.Fatalf("expired link = %d %q, want the renderer's 410 page", got, body)
	}

	status = http.StatusBadGateway
	got, header, body := request(t, app, http.MethodGet, "/preview/"+testPreviewToken+"/", nil)
	if got != http.StatusServiceUnavailable || !strings.Contains(string(body), "not ready") {
		t.Fatalf("renderer failure = %d %q, want the not-ready page", got, body)
	}
	if header.Get("Retry-After") == "" || header.Get("Cache-Control") != "private, no-store" {
		t.Fatalf("not-ready headers = %v", header)
	}
}

func TestPreviewTokenStaysOutOfRequestLogs(t *testing.T) {
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("<h1>Draft</h1>"))
	}))
	t.Cleanup(server.Close)
	outputDir, _ := staticSite(t, staticFixtureFiles())
	for _, static := range []bool{false, true} {
		app, err := NewApp(Config{
			Origin: server.URL, Timeout: time.Second, LogRequests: logging.RequestLogAll, StaticDir: outputDir,
			SiteBehavior: func(context.Context) (SiteBehavior, error) { return SiteBehavior{Static: static}, nil },
		})
		if err != nil {
			t.Fatalf("NewApp: %v", err)
		}
		for _, path := range []string{
			"/preview/" + testPreviewToken + "/", "/PREVIEW/" + testPreviewToken, "/preview%2F" + testPreviewToken + "/", "/previe%77/" + testPreviewToken + "/",
			"/%50review%5c" + testPreviewToken + "/section/a", "//preview//" + testPreviewToken + "/", "/a/%2e%2e/pre%09view/" + testPreviewToken + "/",
			"/preview/" + testPreviewToken + "%/",
		} {
			logs.Reset()
			rawRequest(t, app, http.MethodGet, path, nil)
			if strings.Contains(strings.ToLower(logs.String()), strings.ToLower(testPreviewToken)) {
				t.Errorf("static %v, %s: token in logs: %s", static, path, logs.String())
			}
			if !strings.Contains(logs.String(), `"path":"/preview/[redacted]/"`) {
				t.Errorf("static %v, %s: no redacted request record: %s", static, path, logs.String())
			}
		}
	}
}

func TestPreviewSampleIsRenderedEveryTimeAndNeverShared(t *testing.T) {
	var paths []string
	cache := NewMemoryStore(1 << 20)
	app, _ := newTestDoor(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "public, s-maxage=60")
		_, _ = w.Write([]byte("<section>Sample</section>"))
	}), cache, nil)

	for _, path := range []string{
		"/preview/lp_0123456789abcdef/sample/sectionHero/_default",
		"/preview/lp_0123456789abcdef/sample/_draft/hero",
	} {
		for range 2 {
			status, header, body := request(t, app, http.MethodGet, path, nil)
			if status != http.StatusOK || string(body) != "<section>Sample</section>" {
				t.Fatalf("GET %s = %d %q", path, status, body)
			}
			if got := header.Get("Cache-Control"); got != "private, no-store" {
				t.Errorf("Cache-Control = %q, want private, no-store", got)
			}
		}
		if _, ok, _ := cache.Get(t.Context(), path+"/"); ok {
			t.Fatalf("sample %s stored in the page cache", path)
		}
	}
	if len(paths) != 4 {
		t.Fatalf("renderer asked for %q, want one render per request", paths)
	}
	for i, path := range []string{
		"/preview/lp_0123456789abcdef/sample/sectionHero/_default",
		"/preview/lp_0123456789abcdef/sample/_draft/hero",
	} {
		if paths[2*i] != path+"/" || paths[2*i+1] != path+"/" {
			t.Errorf("renderer asked for %q, want %s/ once per request", paths, path)
		}
	}
}

func TestPreviewParamsMarkOnlyPreviewRoutes(t *testing.T) {
	for rest, want := range map[string]bool{
		"lp_a":                             true,
		"lp_a/section/hero":                true,
		"lp_a/sample/sectionHero/_default": true,
		"lp_a/sample/sectionHero":          false,
		"lp_a/sample//_default":            false,
		"lp_a/other/sectionHero/x":         false,
		"lp_a/sample/sectionHero/x/y":      false,
		"lp_a/site":                        true,
		"lp_a/site/blog/hello":             true,
		"/site/blog":                       false,
		"lp_a/sites/blog":                  false,
	} {
		if got := previewParams(rest); got != want {
			t.Errorf("previewParams(%q) = %v, want %v", rest, got, want)
		}
	}
}
