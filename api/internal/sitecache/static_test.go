package sitecache

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/redirects"
	"gocms/api/internal/storage"
)

func staticSite(t *testing.T, files map[string]string) (string, string) {
	t.Helper()
	outputDir := t.TempDir()
	buildDir := filepath.Join(outputDir, "builds", "build-one")
	for name, body := range files {
		path := filepath.Join(buildDir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", name, err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	if err := os.MkdirAll(filepath.Dir(buildDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(buildDir, filepath.Join(outputDir, "current")); err != nil {
		t.Fatalf("current symlink: %v", err)
	}
	return outputDir, buildDir
}

func staticFixtureFiles() map[string]string {
	return map[string]string{
		"index.html":              "<h1>home</h1>",
		"about/index.html":        "<h1>about</h1>",
		"blog/hello.md":           "# Hello\n",
		"robots.txt":              "User-agent: *\n",
		"llms.txt":                "# Example\n",
		"llms-full.txt":           "# Full\n",
		"sitemap.md":              "# Sitemap\n",
		"AGENTS.md":               "# Example\n\n## Setup\n",
		"sitemap-index.xml":       "<?xml version=\"1.0\"?><sitemapindex/>\n",
		"assets/site.css":         "body{color:black}",
		".well-known/tdmrep.json": "{\"tdm\":false}",
		"404.html":                "<h1>custom missing</h1>",
	}
}

func newStaticTestApp(t *testing.T, outputDir string, redirectMap map[string]redirects.Redirect, mediaDriver storage.Driver, cache Store) (*fiber.App, *fakeNotFound) {
	t.Helper()
	notFound := &fakeNotFound{}
	app, err := NewApp(Config{
		Origin:    "http://renderer.invalid",
		Cache:     cache,
		Redirects: fakeRedirects{byPath: redirectMap},
		NotFound:  notFound,
		Timeout:   100 * time.Millisecond,
		Media:     mediaDriver,
		StaticDir: outputDir,
	})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	return app, notFound
}

func TestStaticServesFilesWithTypesAndValidators(t *testing.T) {
	outputDir, _ := staticSite(t, staticFixtureFiles())
	app, _ := newStaticTestApp(t, outputDir, nil, nil, nil)

	tests := []struct {
		path        string
		body        string
		contentType string
	}{
		{"/", "<h1>home</h1>", "text/html; charset=utf-8"},
		{"/about/", "<h1>about</h1>", "text/html; charset=utf-8"},
		{"/blog/hello.md", "# Hello\n", "text/markdown; charset=utf-8"},
		{"/robots.txt", "User-agent: *\n", "text/plain; charset=utf-8"},
		{"/llms.txt", "# Example\n", "text/plain; charset=utf-8"},
		{"/llms-full.txt", "# Full\n", "text/plain; charset=utf-8"},
		{"/sitemap.md", "# Sitemap\n", "text/markdown; charset=utf-8"},
		{"/AGENTS.md", "# Example\n\n## Setup\n", "text/markdown; charset=utf-8"},
		{"/sitemap-index.xml", "<?xml version=\"1.0\"?><sitemapindex/>\n", "application/xml; charset=utf-8"},
		{"/assets/site.css", "body{color:black}", "text/css; charset=utf-8"},
		{"/.well-known/tdmrep.json", "{\"tdm\":false}", "application/json"},
	}
	for _, tt := range tests {
		status, header, body := request(t, app, http.MethodGet, tt.path, nil)
		if status != http.StatusOK || string(body) != tt.body {
			t.Fatalf("GET %s = %d %q, want 200 %q", tt.path, status, body, tt.body)
		}
		if got := header.Get("Content-Type"); got != tt.contentType {
			t.Fatalf("GET %s Content-Type = %q, want %q", tt.path, got, tt.contentType)
		}
		if got := header.Get("Cache-Control"); got != "public, max-age=60" {
			t.Fatalf("GET %s Cache-Control = %q", tt.path, got)
		}
		if header.Get("ETag") == "" {
			t.Fatalf("GET %s has no ETag", tt.path)
		}
	}

	_, header, _ := request(t, app, http.MethodGet, "/about/", nil)
	etag := header.Get("ETag")
	status, _, body := request(t, app, http.MethodGet, "/about/", map[string]string{"If-None-Match": etag})
	if status != http.StatusNotModified || len(body) != 0 {
		t.Fatalf("conditional static response = %d %q, want 304 empty", status, body)
	}
	status, header, body = request(t, app, http.MethodHead, "/about/", nil)
	if status != http.StatusOK || len(body) != 0 || header.Get("ETag") == "" {
		t.Fatalf("HEAD static response = %d body %q etag %q", status, body, header.Get("ETag"))
	}
}

func TestStaticRejectsMethodsOtherThanGetAndHead(t *testing.T) {
	outputDir, _ := staticSite(t, staticFixtureFiles())
	app, _ := newStaticTestApp(t, outputDir, nil, nil, nil)

	status, header, _ := request(t, app, http.MethodPost, "/about/", nil)
	if status != http.StatusMethodNotAllowed || header.Get("Allow") != "GET, HEAD" {
		t.Fatalf("static POST = %d allow %q, want 405 GET, HEAD", status, header.Get("Allow"))
	}
}

func TestStaticMissingPathServesBuilt404AndRecordsHit(t *testing.T) {
	outputDir, _ := staticSite(t, staticFixtureFiles())
	app, notFound := newStaticTestApp(t, outputDir, nil, nil, nil)

	status, header, body := request(t, app, http.MethodGet, "/missing/", map[string]string{
		"Referer": "https://example.com/links", "User-Agent": "Mozilla/5.0 (Macintosh)",
	})
	if status != http.StatusNotFound || string(body) != "<h1>custom missing</h1>" {
		t.Fatalf("static 404 = %d %q", status, body)
	}
	if got := header.Get("Content-Type"); got != "text/html; charset=utf-8" {
		t.Fatalf("static 404 Content-Type = %q", got)
	}
	want := redirects.NotFoundHit{Path: "/missing/", Referrer: "https://example.com/links"}
	if len(notFound.hits) != 1 || notFound.hits[0] != want {
		t.Fatalf("recorded hits = %+v, want %+v", notFound.hits, want)
	}
}

func TestStaticRedirectAppliesBeforeFiles(t *testing.T) {
	files := staticFixtureFiles()
	files["old/index.html"] = "<h1>old file</h1>"
	outputDir, _ := staticSite(t, files)
	app, _ := newStaticTestApp(t, outputDir, map[string]redirects.Redirect{
		"/old/": {SourcePath: "/old/", Target: "/new/", Status: 301},
	}, nil, nil)

	status, header, body := request(t, app, http.MethodGet, "/old/", nil)
	if status != http.StatusMovedPermanently || header.Get("Location") != "/new/" {
		t.Fatalf("static redirect = %d location %q body %q", status, header.Get("Location"), body)
	}
}

func TestStaticRejectsTraversalDotfilesAndEscapingSymlinks(t *testing.T) {
	outputDir, buildDir := staticSite(t, staticFixtureFiles())
	if err := os.WriteFile(filepath.Join(buildDir, ".env"), []byte("secret-env"), 0o644); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("outside-secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(buildDir, "leak")); err != nil {
		t.Fatal(err)
	}
	app, _ := newStaticTestApp(t, outputDir, nil, nil, nil)

	for _, path := range []string{
		"/%2e%2e/secret.txt",
		"/../secret.txt",
		"/assets/../index.html",
		"/.env",
		"/assets/.secret",
		"/leak",
	} {
		status, _, body := request(t, app, http.MethodGet, path, nil)
		if status != http.StatusNotFound {
			t.Fatalf("GET %s = %d %q, want 404", path, status, body)
		}
		if strings.Contains(string(body), "secret") {
			t.Fatalf("GET %s exposed secret content: %q", path, body)
		}
	}
	status, header, _ := request(t, app, http.MethodGet, "/..%2fsecret.txt", nil)
	if status != http.StatusFound || header.Get("Location") != "/../secret.txt" {
		t.Fatalf("GET /..%%2fsecret.txt = %d Location %q, want 302 to the refused /../secret.txt", status, header.Get("Location"))
	}
}

func TestStaticAllowsSymlinkInsideBuild(t *testing.T) {
	outputDir, buildDir := staticSite(t, staticFixtureFiles())
	if err := os.Symlink(filepath.Join(buildDir, "about", "index.html"), filepath.Join(buildDir, "local-link")); err != nil {
		t.Fatal(err)
	}
	app, _ := newStaticTestApp(t, outputDir, nil, nil, nil)

	status, _, body := request(t, app, http.MethodGet, "/local-link", nil)
	if status != http.StatusOK || string(body) != "<h1>about</h1>" {
		t.Fatalf("internal symlink = %d %q", status, body)
	}
}

func TestStaticMediaRouteStillUsesMediaDriver(t *testing.T) {
	outputDir, _ := staticSite(t, staticFixtureFiles())
	mediaDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(mediaDir, "hello.txt"), []byte("media file"), 0o644); err != nil {
		t.Fatal(err)
	}
	mediaDriver, err := storage.NewLocal(mediaDir)
	if err != nil {
		t.Fatal(err)
	}
	app, _ := newStaticTestApp(t, outputDir, nil, mediaDriver, nil)

	status, header, body := request(t, app, http.MethodGet, "/media/hello.txt", nil)
	if status != http.StatusOK || string(body) != "media file" {
		t.Fatalf("static media response = %d %q", status, body)
	}
	if got := header.Get("Cache-Control"); got != "public, max-age=0, must-revalidate" {
		t.Fatalf("media Cache-Control = %q", got)
	}
}

func TestStaticDoesNotUsePageCacheAndPicksUpCurrentSwitch(t *testing.T) {
	outputDir, buildDir := staticSite(t, staticFixtureFiles())
	cache := NewMemoryStore(1 << 20)
	now := time.Now()
	if err := cache.Set(context.Background(), "/about/", Entry{
		Body: []byte("stale cached copy"), Header: map[string][]string{"Content-Type": {"text/html"}},
		ETag: `"stale"`, StoredAt: now, ExpiresAt: now.Add(time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	app, _ := newStaticTestApp(t, outputDir, nil, nil, cache)

	_, _, body := request(t, app, http.MethodGet, "/about/", nil)
	if string(body) != "<h1>about</h1>" {
		t.Fatalf("static response used page cache: %q", body)
	}

	secondBuild := filepath.Join(outputDir, "builds", "build-two")
	if err := os.MkdirAll(filepath.Join(secondBuild, "about"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(secondBuild, "about", "index.html"), []byte("<h1>new about</h1>"), 0o644); err != nil {
		t.Fatal(err)
	}
	nextLink := filepath.Join(outputDir, ".next-current")
	if err := os.Symlink(secondBuild, nextLink); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(nextLink, filepath.Join(outputDir, "current")); err != nil {
		t.Fatal(err)
	}
	_, _, body = request(t, app, http.MethodGet, "/about/", nil)
	if string(body) != "<h1>new about</h1>" {
		t.Fatalf("after current switch body = %q", body)
	}
	if _, err := os.Stat(filepath.Join(buildDir, "about", "index.html")); err != nil {
		t.Fatalf("first build fixture missing after switch: %v", err)
	}
}

func TestStaticSendsSiteHeadersLikeServerMode(t *testing.T) {
	files := staticFixtureFiles()
	files["_headers"] = "/*\n  Content-Signal: search=yes, ai-input=yes, ai-train=no\n  X-Robots-Tag: noindex, nofollow\n"
	outputDir, _ := staticSite(t, files)
	app, _ := newStaticTestApp(t, outputDir, nil, nil, nil)

	for _, tc := range []struct {
		path       string
		wantSignal bool
	}{
		{"/about/", true},
		{"/blog/hello.md", true},
		{"/missing/", true},
		{"/assets/site.css", false},
	} {
		_, header, _ := request(t, app, http.MethodGet, tc.path, nil)
		if got := header.Get("Content-Signal"); (got == "search=yes, ai-input=yes, ai-train=no") != tc.wantSignal {
			t.Errorf("%s Content-Signal = %q, want present=%v", tc.path, got, tc.wantSignal)
		}
		if got := header.Get("X-Robots-Tag"); got != "noindex, nofollow" {
			t.Errorf("%s X-Robots-Tag = %q", tc.path, got)
		}
	}
}

func TestStaticNotFoundIgnoresIfNoneMatch(t *testing.T) {
	outputDir, _ := staticSite(t, staticFixtureFiles())
	app, _ := newStaticTestApp(t, outputDir, nil, nil, nil)

	_, header, _ := request(t, app, http.MethodGet, "/missing/", nil)
	status, _, _ := request(t, app, http.MethodGet, "/missing/", map[string]string{"If-None-Match": header.Get("ETag")})
	if status != http.StatusNotFound {
		t.Fatalf("404 with matching If-None-Match = %d, want 404", status)
	}
}

func TestStaticHidesBuildOnlyFiles(t *testing.T) {
	files := staticFixtureFiles()
	files["_headers"] = "/*\n  X-Robots-Tag: noindex\n"
	files["_redirects"] = "/old /new 301\n"
	outputDir, _ := staticSite(t, files)
	app, _ := newStaticTestApp(t, outputDir, nil, nil, nil)

	for _, path := range []string{"/_headers", "/_redirects", "/404.html", "/_Headers", "/404.HTML"} {
		status, _, body := request(t, app, http.MethodGet, path, nil)
		if status != http.StatusNotFound || string(body) != "<h1>custom missing</h1>" {
			t.Errorf("%s = %d %q, want the built 404 page", path, status, body)
		}
	}
}

func TestStaticRedirectsPageWithoutTrailingSlash(t *testing.T) {
	outputDir, _ := staticSite(t, staticFixtureFiles())
	app, _ := newStaticTestApp(t, outputDir, nil, nil, nil)

	status, header, _ := request(t, app, http.MethodGet, "/about?ref=x", nil)
	if status != http.StatusMovedPermanently || header.Get("Location") != "/about/?ref=x" {
		t.Fatalf("/about = %d Location %q, want 301 to /about/?ref=x", status, header.Get("Location"))
	}
	if status, _, _ := request(t, app, http.MethodGet, "/blog/hello.md", nil); status != http.StatusOK {
		t.Fatalf("file without slash = %d, want 200", status)
	}
}

func TestStaticNegotiatesMarkdownMirror(t *testing.T) {
	files := staticFixtureFiles()
	files["blog/hello/index.html"] = "<h1>hello</h1>"
	outputDir, _ := staticSite(t, files)
	app, _ := newStaticTestApp(t, outputDir, nil, nil, nil)

	status, header, body := request(t, app, http.MethodGet, "/blog/hello/", map[string]string{"Accept": "text/markdown"})
	if status != http.StatusOK || string(body) != "# Hello\n" || !strings.HasPrefix(header.Get("Content-Type"), "text/markdown") {
		t.Fatalf("markdown request = %d %q %q", status, header.Get("Content-Type"), body)
	}
	status, header, body = request(t, app, http.MethodGet, "/blog/hello/", nil)
	if status != http.StatusOK || string(body) != "<h1>hello</h1>" {
		t.Fatalf("HTML request = %d %q", status, body)
	}
	if header.Get("Vary") != "Accept" || !strings.Contains(header.Get("Link"), "</blog/hello.md>") {
		t.Fatalf("entry headers Vary %q Link %q", header.Get("Vary"), header.Get("Link"))
	}
	_, header, _ = request(t, app, http.MethodGet, "/blog/hello.md", nil)
	if header.Get("Vary") != "Accept" || !strings.Contains(header.Get("Link"), "</blog/hello.md>") {
		t.Fatalf("direct mirror headers Vary %q Link %q, want them as in server mode", header.Get("Vary"), header.Get("Link"))
	}
	_, header, body = request(t, app, http.MethodGet, "/about/", map[string]string{"Accept": "text/markdown"})
	if string(body) != "<h1>about</h1>" || header.Get("Vary") != "" {
		t.Fatalf("page without mirror = %q Vary %q, want HTML and no Vary", body, header.Get("Vary"))
	}
	status, header, body = request(t, app, http.MethodGet, "/llms.txt", map[string]string{"Accept": "text/markdown"})
	if status != http.StatusOK || string(body) != "# Example\n" || !strings.HasPrefix(header.Get("Content-Type"), "text/plain") {
		t.Fatalf("llms.txt with markdown Accept = %d %q %q, want the plain-text file", status, header.Get("Content-Type"), body)
	}
	status, header, body = request(t, app, http.MethodGet, "/AGENTS.md", map[string]string{"Accept": "text/markdown"})
	if status != http.StatusOK || string(body) != "# Example\n\n## Setup\n" || !strings.HasPrefix(header.Get("Content-Type"), "text/markdown") {
		t.Fatalf("AGENTS.md with markdown Accept = %d %q %q, want the markdown file", status, header.Get("Content-Type"), body)
	}
}

func TestStaticBuiltImagesAreCachedLong(t *testing.T) {
	files := staticFixtureFiles()
	files["_astro/photo.Bx3k9_Zz.webp"] = "RIFF\x00\x00\x00\x00WEBPVP8 "
	outputDir, _ := staticSite(t, files)
	app, _ := newStaticTestApp(t, outputDir, nil, nil, nil)

	status, header, _ := request(t, app, http.MethodGet, "/_astro/photo.Bx3k9_Zz.webp", nil)
	if status != http.StatusOK || header.Get("Cache-Control") != "public, max-age=31536000, immutable" {
		t.Fatalf("built image = %d Cache-Control %q, want 200 immutable", status, header.Get("Cache-Control"))
	}
	if _, header, _ := request(t, app, http.MethodGet, "/about/", nil); header.Get("Cache-Control") != "public, max-age=60" {
		t.Fatalf("page Cache-Control = %q, want the short page lifetime", header.Get("Cache-Control"))
	}
}

type switchingRedirects struct {
	fakeRedirects
	during func()
}

func (r switchingRedirects) GetBySourcePath(ctx context.Context, path string) (redirects.Redirect, error) {
	r.during()
	return r.fakeRedirects.GetBySourcePath(ctx, path)
}

// The site goes live between the choice of the build and the file.
func TestStaticAnswersFromOneBuildWhenItIsRetiredDuringARequest(t *testing.T) {
	files := staticFixtureFiles()
	files["_headers"] = "/*\n  X-Robots-Tag: noindex\n"
	outputDir, _ := staticSite(t, files)
	retired := errors.New("not tried")
	app, err := NewApp(Config{
		Origin: "http://renderer.invalid", Timeout: 100 * time.Millisecond, StaticDir: outputDir,
		Redirects: switchingRedirects{during: func() { retired = os.Remove(filepath.Join(outputDir, "current")) }},
	})
	if err != nil {
		t.Fatal(err)
	}
	status, header, body := request(t, app, http.MethodGet, "/about/", nil)
	if retired != nil {
		t.Fatalf("retire the build during the request: %v", retired)
	}
	if status != http.StatusOK || string(body) != "<h1>about</h1>" || header.Get("X-Robots-Tag") != "noindex" {
		t.Errorf("page = %d %q with X-Robots-Tag %q, want the build's page and header", status, body, header.Get("X-Robots-Tag"))
	}
}
