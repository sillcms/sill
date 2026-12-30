package sitecache

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"gocms/api/internal/redirects"
	"gocms/api/internal/storage"
)

func TestSiteIconLinksReplaceAThemeIcon(t *testing.T) {
	behavior := &SiteBehavior{}
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("X-Cache-Tags", "site")
		_, _ = io.WriteString(w, `<!doctype html><html><head><link href="/theme.ico" rel="shortcut icon"><link sizes="180x180" href="/apple.png" rel="apple-touch-icon"><link rel="stylesheet" href="/site.css"></head><body>Page</body></html>`)
	}))
	defer origin.Close()
	app, err := NewApp(Config{
		Origin: origin.URL, Cache: NewMemoryStore(1 << 20), Timeout: time.Second,
		SiteBehavior: func(context.Context) (SiteBehavior, error) { return *behavior, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	get := func() string {
		t.Helper()
		resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/", nil))
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		return string(body)
	}

	before := get()
	if !strings.Contains(before, `rel="shortcut icon"`) || !strings.Contains(before, `rel="apple-touch-icon"`) {
		t.Fatalf("page without a site icon = %q, want the theme's own icon links", before)
	}

	behavior.SiteIcon = SiteIcon{URL: "/media/icon.png", Version: "01234567"}
	got := get()
	for _, unwanted := range []string{"/theme.ico", "/apple.png"} {
		if strings.Contains(got, unwanted) {
			t.Errorf("page with a site icon links %s: %q", unwanted, got)
		}
	}
	for _, want := range []string{
		`<link rel="icon" type="image/png" sizes="32x32" href="/_image/?href=%2Fmedia%2Ficon.png&amp;w=32&amp;q=85&amp;f=png&amp;v=01234567">`,
		`<link rel="apple-touch-icon" type="image/png" sizes="180x180" href="/_image/?href=%2Fmedia%2Ficon.png&amp;w=180&amp;q=85&amp;f=png&amp;v=01234567">`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("page with a site icon misses %s: %q", want, got)
		}
	}
	if !strings.Contains(got, `<link rel="stylesheet" href="/site.css">`) {
		t.Errorf("page with a site icon lost its stylesheet link: %q", got)
	}
}

func TestFaviconIcoServesTheSiteIcon(t *testing.T) {
	driver, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	png := append([]byte("\x89PNG\r\n\x1a\n"), []byte("site icon bytes")...)
	if err := driver.Put(context.Background(), "icon.png", bytes.NewReader(png), int64(len(png)), "image/png"); err != nil {
		t.Fatal(err)
	}
	behavior := &SiteBehavior{}
	app, err := NewApp(Config{
		Origin: "http://renderer.invalid", Cache: NewMemoryStore(1 << 20), Media: driver, Timeout: time.Second,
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
	behavior.SiteIcon = SiteIcon{URL: "/media/icon.png", Version: "01234567"}
	resp, body := get()
	if resp.StatusCode != http.StatusOK || !bytes.Equal(body, png) || resp.Header.Get("Content-Type") != "image/png" {
		t.Fatalf("/favicon.ico = %d %q %q, want the PNG bytes as image/png", resp.StatusCode, resp.Header.Get("Content-Type"), body)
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
