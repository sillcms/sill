package sitecache

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"gocms/api/internal/redirects"
	"gocms/api/internal/storage"
)

func TestFaviconIcoFallsBackToTheStaticBuildWhenSettingsCannotBeRead(t *testing.T) {
	files := staticFixtureFiles()
	files["favicon.ico"] = "built icon"
	outputDir, _ := staticSite(t, files)
	app, err := NewApp(Config{
		Origin: "http://renderer.invalid", Cache: NewMemoryStore(1 << 20), Timeout: time.Second, StaticDir: outputDir,
		Redirects:    fakeRedirects{byPath: map[string]redirects.Redirect{"/favicon.ico": {Target: "/missing-icon/", Status: 302, OnlyWhenMissing: true}}},
		SiteBehavior: func(context.Context) (SiteBehavior, error) { return SiteBehavior{}, errors.New("settings unavailable") },
	})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/favicon.ico", nil))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != "built icon" {
		t.Fatalf("/favicon.ico with an unreadable settings snapshot = %d %q, want the built file", resp.StatusCode, body)
	}
}

type publicURLDriver struct {
	storage.Driver
}

func (publicURLDriver) PublicURL(key string) string { return "https://media.example.test/" + key }

func TestFaviconIcoServesTheIconWhenMediaHasAPublicURL(t *testing.T) {
	local, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	driver := publicURLDriver{Driver: local}
	png := append([]byte("\x89PNG\r\n\x1a\n"), []byte("site icon bytes")...)
	key := "0b6f8a4e-6d1c-4c8e-9a51-3f2a1d7c9e10.png"
	if err := driver.Put(context.Background(), key, bytes.NewReader(png), int64(len(png)), "image/png"); err != nil {
		t.Fatal(err)
	}
	app, err := NewApp(Config{
		Origin: "http://renderer.invalid", Cache: NewMemoryStore(1 << 20), Media: driver, Timeout: time.Second,
		SiteBehavior: func(context.Context) (SiteBehavior, error) {
			return SiteBehavior{SiteIcon: SiteIcon{URL: "/media/" + key, Version: "01234567"}}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/favicon.ico", nil))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !bytes.Equal(body, png) {
		t.Fatalf("/favicon.ico with a public media URL = %d %q, want the PNG bytes", resp.StatusCode, body)
	}
}

func TestFaviconIcoServesTheSiteIcon(t *testing.T) {
	driver, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	png := append([]byte("\x89PNG\r\n\x1a\n"), []byte("site icon bytes")...)
	if err := driver.Put(context.Background(), "0b6f8a4e-6d1c-4c8e-9a51-3f2a1d7c9e10.png", bytes.NewReader(png), int64(len(png)), "image/png"); err != nil {
		t.Fatal(err)
	}
	behavior := &SiteBehavior{}
	app, err := NewApp(Config{
		Origin: "http://renderer.invalid", Cache: NewMemoryStore(1 << 20), Media: driver, Timeout: time.Second, CDNTagHeader: "Cache-Tag",
		SiteBehavior: func(context.Context) (SiteBehavior, error) { return *behavior, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	get := func() (*http.Response, []byte) {
		t.Helper()
		resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/favicon.ico", nil))
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		return resp, body
	}

	if resp, _ := get(); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("/favicon.ico without a site icon = %d, want 404", resp.StatusCode)
	}
	behavior.SiteIcon = SiteIcon{URL: "/media/0b6f8a4e-6d1c-4c8e-9a51-3f2a1d7c9e10.png", Version: "01234567"}
	resp, body := get()
	if resp.StatusCode != http.StatusOK || !bytes.Equal(body, png) || resp.Header.Get("Content-Type") != "image/png" {
		t.Fatalf("/favicon.ico = %d %q %q, want the PNG bytes as image/png", resp.StatusCode, resp.Header.Get("Content-Type"), body)
	}
	if tags := resp.Header.Get("Cache-Tag"); !strings.Contains(tags, "site") || !strings.Contains(tags, "media:0b6f8a4e-6d1c-4c8e-9a51-3f2a1d7c9e10") {
		t.Fatalf("/favicon.ico cache tags = %q, want site and the icon's media tag", tags)
	}

	redirectApp, err := NewApp(Config{
		Origin: "http://renderer.invalid", Cache: NewMemoryStore(1 << 20), Media: driver, Timeout: time.Second,
		Redirects:    fakeRedirects{byPath: map[string]redirects.Redirect{"/favicon.ico": {Target: "/ico/", Status: 302}}},
		SiteBehavior: func(context.Context) (SiteBehavior, error) { return *behavior, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	redirectResp, err := redirectApp.Test(httptest.NewRequest(http.MethodGet, "/favicon.ico", nil))
	if err != nil {
		t.Fatal(err)
	}
	_ = redirectResp.Body.Close()
	if redirectResp.StatusCode != http.StatusFound || redirectResp.Header.Get("Location") != "/ico/" {
		t.Fatalf("/favicon.ico with an editor redirect = %d %q, want the redirect", redirectResp.StatusCode, redirectResp.Header.Get("Location"))
	}

	fallbackApp, err := NewApp(Config{
		Origin: "http://renderer.invalid", Cache: NewMemoryStore(1 << 20), Media: driver, Timeout: time.Second,
		Redirects:    fakeRedirects{byPath: map[string]redirects.Redirect{"/favicon.ico": {Target: "/ico/", Status: 302, OnlyWhenMissing: true}}},
		SiteBehavior: func(context.Context) (SiteBehavior, error) { return *behavior, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	fallbackResp, err := fallbackApp.Test(httptest.NewRequest(http.MethodGet, "/favicon.ico", nil))
	if err != nil {
		t.Fatal(err)
	}
	fallbackBody, _ := io.ReadAll(fallbackResp.Body)
	_ = fallbackResp.Body.Close()
	if fallbackResp.StatusCode != http.StatusOK || !bytes.Equal(fallbackBody, png) {
		t.Fatalf("/favicon.ico with a when-missing redirect and an icon = %d %q, want the icon", fallbackResp.StatusCode, fallbackBody)
	}
}
