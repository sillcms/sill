package sitecache

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/valyala/fasthttp/fasthttputil"

	"gocms/api/internal/auth"
	"gocms/api/internal/storage"
)

var cdnCacheHeaders = []string{"Cache-Tag", "CDN-Cache-Control", "Surrogate-Key", "Edge-Cache-Tag"}

// cdnOverrideHeaders are the Fastly, Cloudflare and Akamai headers that
// override Cache-Control at the edge.
var cdnOverrideHeaders = []string{"Surrogate-Control", "Cloudflare-CDN-Cache-Control", "Edge-Control"}

// taggedOrigin renders every path as a cacheable, tagged page, except
// /missing/, which is a tagged 404.
func taggedOrigin(renders *atomic.Int64) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		renders.Add(1)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("X-Cache-Tags", "entry:1, site")
		w.Header().Set("Cache-Tag", "upstream")
		w.Header().Set("CDN-Cache-Control", "max-age=3600")
		w.Header().Set("Surrogate-Key", "upstream")
		if r.URL.Path == "/missing/" {
			w.WriteHeader(http.StatusNotFound)
		}
		_, _ = w.Write([]byte("<html>page</html>"))
	})
}

func newPrivateTestDoor(t *testing.T, cache Store) (*fiber.App, *atomic.Int64) {
	t.Helper()
	var renders atomic.Int64
	origin := httptest.NewServer(taggedOrigin(&renders))
	t.Cleanup(origin.Close)
	if cache == nil {
		cache = NewMemoryStore(1 << 20)
	}
	app, err := NewApp(Config{Origin: origin.URL, Cache: cache, Timeout: time.Second, CDNTagHeader: "Edge-Cache-Tag"})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	return app, &renders
}

func assertPrivate(t *testing.T, header http.Header) {
	t.Helper()
	if got := header.Values("Cache-Control"); len(got) != 1 || got[0] != privateCacheControl {
		t.Fatalf("Cache-Control fields = %q, want exactly [%q]", got, privateCacheControl)
	}
	for _, name := range append(append([]string{}, cdnCacheHeaders...), cdnOverrideHeaders...) {
		if got := header.Values(name); len(got) != 0 {
			t.Fatalf("%s = %q, want none", name, got)
		}
	}
}

func assertPublic(t *testing.T, header http.Header) {
	t.Helper()
	if got := header.Get("Cache-Control"); got != purgedEntryControl {
		t.Fatalf("Cache-Control = %q, want %q", got, purgedEntryControl)
	}
	for _, name := range cdnCacheHeaders {
		if header.Get(name) == "" {
			t.Fatalf("response has no %s", name)
		}
	}
}

func TestCredentialedResponsesArePrivate(t *testing.T) {
	app, _ := newPrivateTestDoor(t, nil)

	// Without credentials the page is public and tagged, so each case below
	// proves the rule removed something.
	_, header, _ := request(t, app, http.MethodGet, "/about/", nil)
	assertPublic(t, header)

	cases := []struct {
		name    string
		path    string
		headers map[string]string
	}{
		{"session", "/about/", map[string]string{"Cookie": auth.SessionCookieName + "=abc"}},
		{"empty session cookie", "/about/", map[string]string{"Cookie": "theme=dark; " + auth.SessionCookieName + "="}},
		{"api token", "/about/", map[string]string{"Authorization": "Bearer cms_abc"}},
		{"empty authorization", "/about/", map[string]string{"Authorization": ""}},
		{"preview token", "/preview/abc/", nil},
		{"mixed-case preview", "/PreView/abc", nil},
		{"theme preview", "/preview/abc/site/", nil},
		{"theme preview of a page", "/preview/abc/site/blog/", nil},
		{"mixed-case theme preview", "/preview/abc/Site/blog/hello", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, header, _ := request(t, app, http.MethodGet, tc.path, tc.headers)
			if status != http.StatusOK {
				t.Fatalf("status = %d, want 200", status)
			}
			assertPrivate(t, header)
		})
	}
}

func TestPreviewRuleMatchesTheRouter(t *testing.T) {
	app, _ := newPrivateTestDoor(t, nil)
	// The router sends neither path to the preview handler, so an anonymous
	// request for either is an ordinary public page.
	for _, path := range []string{"/preview/", "/preview/abc/def/", "/about/", "/previewabc/"} {
		_, header, _ := request(t, app, http.MethodGet, path, map[string]string{"Cookie": "theme=dark"})
		assertPublic(t, header)
	}
}

func TestStaticModePreviewIsPrivate(t *testing.T) {
	files := staticFixtureFiles()
	files["PreView/abc/index.html"] = "<h1>static</h1>"
	outputDir, _ := staticSite(t, files)
	app, err := NewApp(Config{Origin: "http://renderer.invalid", StaticDir: outputDir, Timeout: 100 * time.Millisecond, CDNTagHeader: "Cache-Tag"})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	// The anonymous control: a static page carries the site and address tags.
	if _, header, _ := request(t, app, http.MethodGet, "/about/", nil); header.Get("Cache-Tag") != "site,path:/about,path:/about.md" {
		t.Fatalf("static /about/ Cache-Tag = %q, want site with the address tags", header.Get("Cache-Tag"))
	}
	status, header, _ := request(t, app, http.MethodGet, "/PreView/abc/", nil)
	if status != http.StatusOK {
		t.Fatalf("static preview status = %d, want 200", status)
	}
	assertPrivate(t, header)
	status, header, _ = request(t, app, http.MethodGet, "/preview/abc/site/blog/", nil)
	if status != http.StatusNotFound {
		t.Fatalf("static theme preview status = %d, want 404", status)
	}
	assertPrivate(t, header)
}

func TestCredentialedErrorResponsesArePrivate(t *testing.T) {
	session := map[string]string{"Cookie": auth.SessionCookieName + "=abc"}

	t.Run("front door 404", func(t *testing.T) {
		app, _ := newPrivateTestDoor(t, nil)
		status, header, _ := request(t, app, http.MethodGet, "/missing/", nil)
		if status != http.StatusNotFound || header.Get("Cache-Tag") == "" {
			t.Fatalf("anonymous 404 = %d, Cache-Tag %q; want a tagged 404", status, header.Get("Cache-Tag"))
		}
		status, header, _ = request(t, app, http.MethodGet, "/missing/", session)
		if status != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", status)
		}
		assertPrivate(t, header)
	})

	t.Run("unknown method 501", func(t *testing.T) {
		// Fiber answers an unknown method before any route or middleware runs.
		app, _ := newPrivateTestDoor(t, nil)
		status, header, _ := request(t, app, "FROB", "/about/", session)
		if status != http.StatusNotImplemented {
			t.Fatalf("status = %d, want 501", status)
		}
		assertPrivate(t, header)
	})

	// A handler that set public, tagged headers and then failed: the error
	// handler and the recoverer must not bring them back.
	tagged := func(c fiber.Ctx) {
		c.Set(fiber.HeaderCacheControl, "public, max-age=60")
		for _, name := range cdnCacheHeaders {
			c.Set(name, "tag")
		}
	}
	app := fiber.New(fiber.Config{ErrorHandler: errorHandler})
	server := app.Server()
	server.Handler = privateBoundary(server.Handler, "Edge-Cache-Tag")
	app.Use(recoverMiddleware())
	app.Get("/fail", func(c fiber.Ctx) error {
		tagged(c)
		return errors.New("boom")
	})
	app.Get("/panic", func(c fiber.Ctx) error {
		tagged(c)
		panic("boom")
	})
	for _, path := range []string{"/fail", "/panic"} {
		t.Run("handler "+path, func(t *testing.T) {
			if _, header, _ := request(t, app, http.MethodGet, path, nil); header.Get("Cache-Tag") != "tag" {
				t.Fatalf("anonymous Cache-Tag = %q, want tag", header.Get("Cache-Tag"))
			}
			status, header, _ := request(t, app, http.MethodGet, path, session)
			if status != http.StatusInternalServerError {
				t.Fatalf("status = %d, want 500", status)
			}
			assertPrivate(t, header)
		})
	}

	t.Run("front door panic", func(t *testing.T) {
		app, _ := newPrivateTestDoor(t, panickingStore{Store: NewMemoryStore(1 << 20), key: "/boom/"})
		status, header, _ := request(t, app, http.MethodGet, "/boom/", session)
		if status != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", status)
		}
		assertPrivate(t, header)
	})
}

type countingStore struct {
	Store
	sets atomic.Int64
}

func (s *countingStore) Set(ctx context.Context, key string, entry Entry) error {
	s.sets.Add(1)
	return s.Store.Set(ctx, key, entry)
}

func TestPrivateRequestsAreNeverStored(t *testing.T) {
	cases := []struct {
		name    string
		path    string
		headers map[string]string
	}{
		{"session", "/page-a/", map[string]string{"Cookie": auth.SessionCookieName + "=abc"}},
		{"api token", "/page-b/", map[string]string{"Authorization": "Bearer cms_abc"}},
		{"empty authorization", "/page-c/", map[string]string{"Authorization": ""}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := &countingStore{Store: NewMemoryStore(1 << 20)}
			app, renders := newPrivateTestDoor(t, store)
			if status, _, _ := request(t, app, http.MethodGet, tc.path, tc.headers); status != http.StatusOK {
				t.Fatalf("credentialed status = %d, want 200", status)
			}
			if n := store.sets.Load(); n != 0 {
				t.Fatalf("credentialed request stored %d entries, want 0", n)
			}
			// The anonymous request that follows is a cold miss and is stored.
			if status, _, _ := request(t, app, http.MethodGet, tc.path, nil); status != http.StatusOK {
				t.Fatalf("anonymous status = %d, want 200", status)
			}
			if renders.Load() != 2 || store.sets.Load() != 1 {
				t.Fatalf("renders = %d, stores = %d; want 2 and 1", renders.Load(), store.sets.Load())
			}
		})
	}
}

func TestPrivateReplacesEveryCacheControlField(t *testing.T) {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Add("Cache-Control", "no-transform")
		w.Header().Add("Cache-Control", "public, max-age=3600")
		_, _ = w.Write([]byte("<html>page</html>"))
	}))
	t.Cleanup(origin.Close)
	app, err := NewApp(Config{Origin: origin.URL, Cache: NewMemoryStore(1 << 20), Timeout: time.Second})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	_, header, _ := request(t, app, http.MethodGet, "/about/", map[string]string{"Cookie": auth.SessionCookieName + "=abc"})
	if got := header.Values("Cache-Control"); len(got) != 1 || got[0] != privateCacheControl {
		t.Fatalf("Cache-Control fields = %q, want exactly [%q]", got, privateCacheControl)
	}
}

func TestOversizedCredentialedBodyIsPrivate(t *testing.T) {
	app, _ := newPrivateTestDoor(t, nil)
	// fasthttp rejects the declared body size before Fiber routes the request,
	// so the response comes from the server's error handler. app.Test reports
	// that as an error, so the request goes over a real connection.
	ln := fasthttputil.NewInmemoryListener()
	go func() { _ = app.Server().Serve(ln) }()
	t.Cleanup(func() { _ = ln.Close() })
	conn, err := ln.Dial()
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = conn.Close() }()
	_, err = fmt.Fprintf(conn, "POST /about/ HTTP/1.1\r\nHost: example.test\r\nCookie: %s=abc\r\nContent-Length: %d\r\n\r\n", auth.SessionCookieName, bodyLimit+1)
	if err != nil {
		t.Fatalf("write: %v", err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413", resp.StatusCode)
	}
	assertPrivate(t, resp.Header)
}

func TestCredentialedResponsesDropCDNOverrideHeaders(t *testing.T) {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		for _, name := range cdnOverrideHeaders {
			w.Header().Set(name, "max-age=3600")
		}
		_, _ = w.Write([]byte("<html>page</html>"))
	}))
	t.Cleanup(origin.Close)
	app, err := NewApp(Config{Origin: origin.URL, Cache: NewMemoryStore(1 << 20), Timeout: time.Second})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}

	// Anonymous responses keep them, so the cases below prove the rule
	// removed something.
	_, header, _ := request(t, app, http.MethodGet, "/about/", nil)
	for _, name := range cdnOverrideHeaders {
		if got := header.Get(name); got != "max-age=3600" {
			t.Fatalf("anonymous %s = %q, want max-age=3600", name, got)
		}
	}
	for _, tc := range []struct {
		name    string
		path    string
		headers map[string]string
	}{
		{"session", "/about/", map[string]string{"Cookie": auth.SessionCookieName + "=abc"}},
		{"api token", "/about/", map[string]string{"Authorization": "Bearer cms_abc"}},
		{"preview token", "/preview/abc/", nil},
		{"theme preview of a page", "/preview/abc/site/blog/", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, header, _ := request(t, app, http.MethodGet, tc.path, tc.headers)
			if status != http.StatusOK {
				t.Fatalf("status = %d, want 200", status)
			}
			assertPrivate(t, header)
		})
	}
}

// Media and resized images are public for a year, so a credentialed request
// for one must still get a private answer.
func TestCredentialedMediaAndImagesArePrivate(t *testing.T) {
	driver, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	body := []byte("%PDF-1.4\nmedia")
	if err := driver.Put(context.Background(), "2026/12/file.pdf", bytes.NewReader(body), int64(len(body)), "application/pdf"); err != nil {
		t.Fatal(err)
	}
	mediaApp, err := NewApp(Config{Origin: "http://renderer.invalid", Media: driver})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	imageApp := newImageTestDoor(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/webp")
		_, _ = w.Write([]byte("image bytes"))
	}), nil)
	const imagePath = "/_image/?href=%2Fmedia%2F2026%2F12%2F0b6f8a4e-6d1c-4c8e-9a51-3f2a1d7c9e10.png&w=640&f=webp&q=85"

	for _, target := range []struct {
		name string
		app  *fiber.App
		path string
	}{
		{"media", mediaApp, "/media/2026/12/file.pdf"},
		{"image", imageApp, imagePath},
	} {
		t.Run(target.name, func(t *testing.T) {
			status, header, _ := request(t, target.app, http.MethodGet, target.path, nil)
			if status != http.StatusOK || !strings.HasPrefix(header.Get("Cache-Control"), "public") {
				t.Fatalf("anonymous = %d, Cache-Control %q; want a public 200", status, header.Get("Cache-Control"))
			}
			for _, headers := range []map[string]string{
				{"Cookie": auth.SessionCookieName + "=abc"},
				{"Authorization": "Bearer cms_abc"},
			} {
				status, header, _ := request(t, target.app, http.MethodGet, target.path, headers)
				if status != http.StatusOK {
					t.Fatalf("credentialed status = %d, want 200", status)
				}
				assertPrivate(t, header)
			}
		})
	}
}
