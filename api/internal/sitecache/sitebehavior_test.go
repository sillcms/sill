package sitecache

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func newBehaviorDoor(t *testing.T, behavior *SiteBehavior, readErr error) (func(method, path string) (*http.Response, string), *atomic.Int32) {
	t.Helper()
	var renders atomic.Int32
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		renders.Add(1)
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, "rendered "+r.URL.Path)
	}))
	t.Cleanup(origin.Close)
	app, err := NewApp(Config{
		Origin:  origin.URL,
		Cache:   NewMemoryStore(1 << 20),
		Timeout: time.Second,
		SiteBehavior: func(context.Context) (SiteBehavior, error) {
			return *behavior, readErr
		},
	})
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

func TestSiteBehaviorReadErrorServesSite(t *testing.T) {
	do, _ := newBehaviorDoor(t, &SiteBehavior{MaintenanceMode: true}, errors.New("settings unavailable"))
	if resp, body := do(http.MethodGet, "/about/"); resp.StatusCode != http.StatusOK || body != "rendered /about/" {
		t.Fatalf("with a failed settings read = %d %q, want the rendered page", resp.StatusCode, body)
	}
}
