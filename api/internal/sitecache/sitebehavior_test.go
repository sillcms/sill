package sitecache

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func newBehaviorDoor(t *testing.T, behavior *SiteBehavior, readErr error, configure ...func(*Config)) (func(method, path string) (*http.Response, string), *atomic.Int32) {
	t.Helper()
	var renders atomic.Int32
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		renders.Add(1)
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, "rendered "+r.URL.Path)
	}))
	t.Cleanup(origin.Close)
	cfg := Config{
		Origin:  origin.URL,
		Cache:   NewMemoryStore(1 << 20),
		Timeout: time.Second,
		SiteBehavior: func(context.Context) (SiteBehavior, error) {
			return *behavior, readErr
		},
	}
	for _, edit := range configure {
		edit(&cfg)
	}
	app, err := NewApp(cfg)
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	return func(method, path string) (*http.Response, string) {
		t.Helper()
		resp, err := app.Test(httptest.NewRequest(method, path, nil))
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		return resp, string(body)
	}, &renders
}

func TestMaintenanceModeServes503WithoutRendering(t *testing.T) {
	behavior := &SiteBehavior{}
	do, renders := newBehaviorDoor(t, behavior, nil)

	if resp, body := do(http.MethodGet, "/about/"); resp.StatusCode != http.StatusOK || body != "rendered /about/" {
		t.Fatalf("before maintenance = %d %q, want the rendered page", resp.StatusCode, body)
	}

	behavior.MaintenanceMode = true
	before := renders.Load()
	for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodPost} {
		resp, _ := do(method, "/about/")
		if resp.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("%s during maintenance = %d, want 503", method, resp.StatusCode)
		}
		if resp.Header.Get("Retry-After") == "" || resp.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("%s maintenance headers = %v, want Retry-After and no-store", method, resp.Header)
		}
	}
	if renders.Load() != before {
		t.Fatalf("maintenance requests reached the renderer %d times", renders.Load()-before)
	}
	if resp, body := do(http.MethodGet, "/robots.txt"); resp.StatusCode != http.StatusOK || body != "rendered /robots.txt" {
		t.Fatalf("robots.txt during maintenance = %d %q, want the rendered file", resp.StatusCode, body)
	}

	behavior.MaintenanceMode = false
	if resp, body := do(http.MethodGet, "/about/"); resp.StatusCode != http.StatusOK || body != "rendered /about/" {
		t.Fatalf("after maintenance = %d %q, want the page again", resp.StatusCode, body)
	}
}

func TestRobotsTxtOverride(t *testing.T) {
	behavior := &SiteBehavior{}
	do, renders := newBehaviorDoor(t, behavior, nil)

	if _, body := do(http.MethodGet, "/robots.txt"); body != "rendered /robots.txt" {
		t.Fatalf("robots.txt without an override = %q, want the renderer's file", body)
	}

	behavior.RobotsTxt = "User-agent: *\nDisallow: /private/\n"
	behavior.MaintenanceMode = true
	before := renders.Load()
	resp, body := do(http.MethodGet, "/robots.txt")
	if resp.StatusCode != http.StatusOK || body != behavior.RobotsTxt {
		t.Fatalf("robots.txt override = %d %q, want 200 with the stored text", resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/plain; charset=utf-8" {
		t.Fatalf("robots.txt content type = %q", ct)
	}
	if resp, body := do(http.MethodHead, "/robots.txt"); resp.StatusCode != http.StatusOK || body != "" {
		t.Fatalf("HEAD robots.txt = %d %q, want 200 with no body", resp.StatusCode, body)
	}
	if renders.Load() != before {
		t.Fatal("robots.txt override reached the renderer")
	}
}

func TestNoindexWinsOverStoredRobotsTxt(t *testing.T) {
	behavior := &SiteBehavior{RobotsTxt: "User-agent: *\nAllow: /\n"}
	do, renders := newBehaviorDoor(t, behavior, nil, func(cfg *Config) { cfg.Noindex = true })

	before := renders.Load()
	resp, body := do(http.MethodGet, "/robots.txt")
	if resp.StatusCode != http.StatusOK || body != "User-agent: *\nDisallow: /\n" {
		t.Fatalf("robots.txt with noindex = %d %q, want 200 with all crawling blocked", resp.StatusCode, body)
	}
	if got := resp.Header.Get("X-Robots-Tag"); got != "noindex, nofollow" {
		t.Fatalf("robots.txt X-Robots-Tag = %q, want noindex, nofollow", got)
	}
	if renders.Load() != before {
		t.Fatal("noindex robots.txt reached the renderer")
	}
}

// The renderer behind this door sends no X-Robots-Tag, as one without its own
// SITE_NOINDEX does.
func TestNoindexMarksEveryResponse(t *testing.T) {
	outputDir, _ := staticSite(t, staticFixtureFiles())
	for name, static := range map[string]bool{"live": false, "static": true} {
		t.Run(name, func(t *testing.T) {
			for _, on := range []bool{true, false} {
				do, _ := newBehaviorDoor(t, &SiteBehavior{Static: static}, nil, func(cfg *Config) {
					cfg.Noindex = on
					cfg.Cache = NewMemoryStore(1 << 20)
					if static {
						cfg.StaticDir = outputDir
					}
				})
				want := ""
				if on {
					want = "noindex, nofollow"
				}
				// The second read of a page comes from the cache.
				for _, path := range []string{"/", "/", "/missing/"} {
					if resp, _ := do(http.MethodGet, path); resp.Header.Get("X-Robots-Tag") != want {
						t.Errorf("noindex %v: %s = %d with X-Robots-Tag %q, want %q", on, path, resp.StatusCode, resp.Header.Get("X-Robots-Tag"), want)
					}
				}
			}
		})
	}
}

func TestNoindexBlocksGeneratedRobotsTxt(t *testing.T) {
	files := staticFixtureFiles()
	files["robots.txt"] = "User-agent: *\nAllow: /\n"
	outputDir, _ := staticSite(t, files)

	tests := []struct {
		name     string
		behavior SiteBehavior
		readErr  error
	}{
		{name: "no stored file", behavior: SiteBehavior{Static: true}},
		{name: "settings read fails", readErr: errors.New("settings unavailable")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			behavior := tt.behavior
			do, _ := newBehaviorDoor(t, &behavior, tt.readErr, func(cfg *Config) {
				cfg.Noindex = true
				cfg.StaticDir = outputDir
			})

			for _, method := range []string{http.MethodGet, http.MethodHead} {
				resp, body := do(method, "/robots.txt")
				want := "User-agent: *\nDisallow: /\n"
				if method == http.MethodHead {
					want = ""
				}
				if resp.StatusCode != http.StatusOK || body != want {
					t.Fatalf("%s robots.txt with noindex = %d %q, want 200 %q", method, resp.StatusCode, body, want)
				}
				if got := resp.Header.Get("X-Robots-Tag"); got != "noindex, nofollow" {
					t.Fatalf("%s robots.txt X-Robots-Tag = %q, want noindex, nofollow", method, got)
				}
			}
		})
	}
}

func TestRenderModeSwitchesBetweenRendererAndStaticBuild(t *testing.T) {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, "rendered "+r.URL.Path)
	}))
	t.Cleanup(origin.Close)
	outputDir, _ := staticSite(t, staticFixtureFiles())
	behavior := &SiteBehavior{}
	app, err := NewApp(Config{
		Origin:    origin.URL,
		Cache:     NewMemoryStore(1 << 20),
		Timeout:   time.Second,
		StaticDir: outputDir,
		SiteBehavior: func(context.Context) (SiteBehavior, error) {
			return *behavior, nil
		},
	})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	get := func(path string) (int, string) {
		t.Helper()
		resp, err := app.Test(httptest.NewRequest(http.MethodGet, path, nil))
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		return resp.StatusCode, string(body)
	}

	if status, body := get("/about/"); status != http.StatusOK || body != "rendered /about/" {
		t.Fatalf("live mode = %d %q, want the rendered page", status, body)
	}
	if status, body := get("/preview/token/"); status != http.StatusOK || body != "rendered /preview/token/" {
		t.Fatalf("live preview = %d %q, want the rendered preview", status, body)
	}

	behavior.Static = true
	if status, body := get("/about/"); status != http.StatusOK || body != "<h1>about</h1>" {
		t.Fatalf("static mode = %d %q, want the built page", status, body)
	}
	if status, body := get("/preview/token/"); status != http.StatusNotFound || strings.Contains(body, "rendered") {
		t.Fatalf("static preview = %d %q, want the static 404 without rendering", status, body)
	}

	if err := os.Remove(filepath.Join(outputDir, "current")); err != nil {
		t.Fatal(err)
	}
	if status, body := get("/about/"); status != http.StatusOK || body != "rendered /about/" {
		t.Fatalf("static mode before the first build = %d %q, want the rendered page", status, body)
	}
	if status, body := get("/preview/token/"); status != http.StatusNotFound || strings.Contains(body, "rendered") {
		t.Fatalf("static preview before the first build = %d %q, want 404 without rendering", status, body)
	}
}

func TestSiteBehaviorReadErrorWithStaticDir(t *testing.T) {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "rendered "+r.URL.Path)
	}))
	t.Cleanup(origin.Close)
	outputDir, _ := staticSite(t, staticFixtureFiles())
	app, err := NewApp(Config{
		Origin:    origin.URL,
		Cache:     NewMemoryStore(1 << 20),
		Timeout:   time.Second,
		StaticDir: outputDir,
		SiteBehavior: func(context.Context) (SiteBehavior, error) {
			return SiteBehavior{}, errors.New("settings unavailable")
		},
	})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	get := func() string {
		t.Helper()
		resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/about/", nil))
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		return string(body)
	}
	if body := get(); body != "<h1>about</h1>" {
		t.Fatalf("failed read with a static build = %q, want the built page", body)
	}
	if err := os.Remove(filepath.Join(outputDir, "current")); err != nil {
		t.Fatal(err)
	}
	if body := get(); body != "rendered /about/" {
		t.Fatalf("failed read without a static build = %q, want the rendered page", body)
	}
}

func TestSiteBehaviorReadErrorServesSite(t *testing.T) {
	do, _ := newBehaviorDoor(t, &SiteBehavior{MaintenanceMode: true}, errors.New("settings unavailable"))
	if resp, body := do(http.MethodGet, "/about/"); resp.StatusCode != http.StatusOK || body != "rendered /about/" {
		t.Fatalf("with a failed settings read = %d %q, want the rendered page", resp.StatusCode, body)
	}
}
