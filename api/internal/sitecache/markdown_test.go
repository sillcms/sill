package sitecache

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"gocms/api/internal/deploy"
)

func markdownOrigin(paths *[]string, mu *sync.Mutex) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		*paths = append(*paths, r.URL.Path)
		mu.Unlock()
		w.Header().Set("X-Cache-Tags", "entry:hello, group:hello, lang:en, site")
		switch r.URL.Path {
		case "/blog/hello/":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(w, "<html>hello</html>")
		case "/blog/hello.md":
			w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
			_, _ = io.WriteString(w, "---\ntitle: Hello\n---\n\nHello\n")
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
}

func TestMarkdownNegotiationUsesMirrorAndSeparateCacheEntries(t *testing.T) {
	var mu sync.Mutex
	paths := []string{}
	cache := NewMemoryStore(1 << 20)
	app, _ := newTestDoor(t, markdownOrigin(&paths, &mu), cache, nil)

	status, _, body := request(t, app, http.MethodGet, "/blog/hello/", nil)
	if status != http.StatusOK || string(body) != "<html>hello</html>" {
		t.Fatalf("HTML response = %d %q", status, body)
	}
	status, header, body := request(t, app, http.MethodGet, "/blog/hello/", map[string]string{"Accept": "text/markdown"})
	if status != http.StatusOK || !strings.Contains(string(body), "title: Hello") {
		t.Fatalf("markdown response = %d %q", status, body)
	}
	if got := header.Get("Content-Type"); !strings.HasPrefix(got, "text/markdown") {
		t.Fatalf("markdown Content-Type = %q", got)
	}

	_, _, _ = request(t, app, http.MethodGet, "/blog/hello/", nil)
	_, _, _ = request(t, app, http.MethodGet, "/blog/hello/", map[string]string{"Accept": "text/markdown"})
	mu.Lock()
	gotPaths := append([]string(nil), paths...)
	mu.Unlock()
	if len(gotPaths) != 2 || gotPaths[0] != "/blog/hello/" || gotPaths[1] != "/blog/hello.md" {
		t.Fatalf("origin paths = %v, want one HTML and one mirror render", gotPaths)
	}
	if _, ok, _ := cache.Get(context.Background(), "/blog/hello/"); !ok {
		t.Fatal("HTML representation was not cached under the HTML path")
	}
	if _, ok, _ := cache.Get(context.Background(), "/blog/hello.md"); !ok {
		t.Fatal("markdown representation was not cached under the mirror path")
	}
}

func TestEntryResponsesCarryMarkdownAlternateAndVaryHeaders(t *testing.T) {
	var mu sync.Mutex
	paths := []string{}
	app, _ := newTestDoor(t, markdownOrigin(&paths, &mu), nil, nil)
	wantLink := `</blog/hello.md>; rel="alternate"; type="text/markdown"`

	_, htmlHeader, _ := request(t, app, http.MethodGet, "/blog/hello/", nil)
	if got := htmlHeader.Get("Link"); got != wantLink {
		t.Fatalf("HTML Link = %q, want %q", got, wantLink)
	}
	if got := htmlHeader.Get("Vary"); got != "Accept" {
		t.Fatalf("HTML Vary = %q, want Accept", got)
	}

	_, markdownHeader, _ := request(t, app, http.MethodGet, "/blog/hello.md", nil)
	if got := markdownHeader.Get("Link"); got != wantLink {
		t.Fatalf("markdown Link = %q, want %q", got, wantLink)
	}
	if got := markdownHeader.Get("Vary"); got != "Accept" {
		t.Fatalf("markdown Vary = %q, want Accept", got)
	}
}

func TestMarkdownPreferenceRespectQualityAndWildcardStaysHTML(t *testing.T) {
	var mu sync.Mutex
	paths := []string{}
	app, _ := newTestDoor(t, markdownOrigin(&paths, &mu), nil, nil)

	for _, test := range []struct {
		accept string
		want   string
	}{
		{"*/*", "<html>hello</html>"},
		{"text/html;q=0.9, text/markdown;q=0.8", "<html>hello</html>"},
		{"text/markdown;q=0", "<html>hello</html>"},
		{"text/html;q=0.7, text/markdown;q=0.8", "title: Hello"},
		{"text/markdown;q=0.1, */*", "<html>hello</html>"},
		{"text/markdown, */*;q=0.5", "title: Hello"},
		{"text/markdown;q=0.5, text/*;q=0.1, */*;q=0.9", "title: Hello"},
	} {
		_, _, body := request(t, app, http.MethodGet, "/blog/hello/?representation=test", map[string]string{"Accept": test.accept})
		if !strings.Contains(string(body), test.want) {
			t.Fatalf("Accept %q body = %q, want it to contain %q", test.accept, body, test.want)
		}
	}
}

func TestMarkdownPreferenceOnPageWithoutMirrorServesHTML(t *testing.T) {
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/blog/" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("X-Cache-Tags", "list:post:en, site")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, "<html>blog</html>")
	})
	app, notFound := newTestDoor(t, origin, nil, nil)

	for range 2 {
		status, _, body := request(t, app, http.MethodGet, "/blog/", map[string]string{"Accept": "text/markdown, text/html;q=0.9"})
		if status != http.StatusOK || string(body) != "<html>blog</html>" {
			t.Fatalf("markdown-preferring GET /blog/ = %d %q, want the HTML page", status, body)
		}
	}
	if notFound.recorded("/blog/") {
		t.Fatalf("/blog/ was logged as not found")
	}
}

func TestMarkdownFallbackIsNotCachedUnderTheMirrorURL(t *testing.T) {
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/blog/" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("X-Cache-Tags", "list:post:en, site")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, "<html>blog</html>")
	})
	app, _ := newTestDoor(t, origin, nil, nil)

	request(t, app, http.MethodGet, "/blog/", map[string]string{"Accept": "text/markdown"})
	if status, _, body := request(t, app, http.MethodGet, "/blog.md", nil); status != http.StatusNotFound {
		t.Fatalf("GET /blog.md after a negotiated /blog/ = %d %q, want 404", status, body)
	}
}

func TestMarkdownPreferenceOnPageWithoutMirrorUsesCachedHTML(t *testing.T) {
	var mu sync.Mutex
	renders := 0
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		renders++
		mu.Unlock()
		if r.URL.Path != "/blog/" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("X-Cache-Tags", "list:post:en, site")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, "<html>blog</html>")
	})
	app, _ := newTestDoor(t, origin, nil, nil)

	for range 3 {
		request(t, app, http.MethodGet, "/blog/", map[string]string{"Accept": "text/markdown"})
	}
	if renders != 2 {
		t.Fatalf("origin renders = %d, want 2 (one missing mirror, one HTML page)", renders)
	}
}

func TestIndexSlugHasNoMirror(t *testing.T) {
	if got := markdownMirrorPath("/index/"); got != "" {
		t.Fatalf("markdownMirrorPath(/index/) = %q, want none: /index.md is the home page", got)
	}
}

func TestAgentFilesKeepTheirTypeAndAreNotNegotiated(t *testing.T) {
	var mu sync.Mutex
	renders := map[string]int{}
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		renders[r.URL.Path]++
		mu.Unlock()
		w.Header().Set("X-Cache-Tags", "site, list:post:en, list:page:en")
		switch r.URL.Path {
		case "/llms.txt", "/llms-full.txt":
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_, _ = io.WriteString(w, "# Example\n")
		case "/robots.txt":
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_, _ = io.WriteString(w, "User-agent: *\n")
		case "/.well-known/tdmrep.json":
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			_, _ = io.WriteString(w, "[]")
		case "/rss-en.xml":
			w.Header().Set("Content-Type", "application/rss+xml; charset=utf-8")
			_, _ = io.WriteString(w, "<rss version=\"2.0\"></rss>\n")
		case "/sitemap.md":
			w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
			_, _ = io.WriteString(w, "# Sitemap\n")
		case "/AGENTS.md":
			w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
			_, _ = io.WriteString(w, "# Example\n\n## Setup\n")
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	cache := NewMemoryStore(1 << 20)
	app, _ := newTestDoor(t, origin, cache, nil)

	for _, test := range []struct {
		path        string
		contentType string
	}{
		{"/llms.txt", "text/plain; charset=utf-8"},
		{"/llms-full.txt", "text/plain; charset=utf-8"},
		{"/robots.txt", "text/plain; charset=utf-8"},
		{"/.well-known/tdmrep.json", "application/json; charset=utf-8"},
		{"/rss-en.xml", "application/rss+xml; charset=utf-8"},
		{"/sitemap.md", "text/markdown; charset=utf-8"},
		{"/AGENTS.md", "text/markdown; charset=utf-8"},
	} {
		for range 2 {
			status, header, body := request(t, app, http.MethodGet, test.path, map[string]string{"Accept": "text/markdown"})
			if status != http.StatusOK || len(body) == 0 {
				t.Fatalf("GET %s = %d %q, want a cached agent file", test.path, status, body)
			}
			if got := header.Get("Content-Type"); got != test.contentType {
				t.Fatalf("GET %s Content-Type = %q, want %q", test.path, got, test.contentType)
			}
		}
		mu.Lock()
		count := renders[test.path]
		mu.Unlock()
		if count != 1 {
			t.Fatalf("GET %s rendered %d times, want 1 cached render", test.path, count)
		}
		if err := cache.PurgeTags(context.Background(), []string{"list:post:en"}); err != nil {
			t.Fatal(err)
		}
		request(t, app, http.MethodGet, test.path, nil)
		mu.Lock()
		count = renders[test.path]
		mu.Unlock()
		if count != 2 {
			t.Fatalf("GET %s rendered %d times after a tag purge, want 2", test.path, count)
		}
	}
}

func TestUntaggedPlainTextPassesThrough(t *testing.T) {
	var mu sync.Mutex
	renders := 0
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		renders++
		mu.Unlock()
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, "User-agent: *\n")
	})
	app, _ := newTestDoor(t, origin, NewMemoryStore(1<<20), nil)

	for range 2 {
		status, _, body := request(t, app, http.MethodGet, "/robots.txt", nil)
		if status != http.StatusOK || string(body) != "User-agent: *\n" {
			t.Fatalf("GET /robots.txt = %d %q", status, body)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if renders != 2 {
		t.Fatalf("/robots.txt rendered %d times, want 2 because untagged plain text is not cached", renders)
	}
}

// A markdown mirror entry is shared by its own address and the page negotiated
// to markdown; purging either address drops it, whichever request filled it.
func TestMarkdownMirrorEntryPurgedByEitherAddress(t *testing.T) {
	for _, test := range []struct {
		name, fill, fillAccept, purge string
	}{
		{"direct fill, page purge", "/blog/hello.md", "", "/blog/hello"},
		{"negotiated fill, mirror purge", "/blog/hello/", "text/markdown", "/blog/hello.md"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var mu sync.Mutex
			paths := []string{}
			cache := NewMemoryStore(1 << 20)
			app, _ := newTestDoor(t, markdownOrigin(&paths, &mu), cache, nil)
			var header map[string]string
			if test.fillAccept != "" {
				header = map[string]string{"Accept": test.fillAccept}
			}
			_, _, _ = request(t, app, http.MethodGet, test.fill, header)
			if err := cache.PurgeTags(context.Background(), []string{deploy.PathTag(test.purge)}); err != nil {
				t.Fatal(err)
			}
			if entry, ok, err := cache.Get(context.Background(), "/blog/hello.md"); err != nil || !ok || !entry.Purged {
				t.Fatalf("mirror entry after purging %s = %+v, %v, %v; want purged", test.purge, entry, ok, err)
			}
		})
	}
}

func TestMarkdownCopiesOffServesHTMLWithoutLinkAndCachesIt(t *testing.T) {
	var mu sync.Mutex
	paths := []string{}
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		if r.URL.Path != "/blog/hello/" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("X-Cache-Tags", "entry:hello, group:hello, lang:en, site")
		w.Header().Set("X-Markdown-Copies", "off")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, "<html>hello</html>")
	})
	app, _ := newTestDoor(t, origin, NewMemoryStore(1<<20), nil)

	for range 2 {
		status, header, body := request(t, app, http.MethodGet, "/blog/hello/", map[string]string{"Accept": "text/markdown"})
		if status != http.StatusOK || string(body) != "<html>hello</html>" {
			t.Fatalf("negotiated response = %d %q, want the HTML", status, body)
		}
		if got := header.Values("Link"); len(got) != 0 {
			t.Fatalf("Link = %v, want none with Markdown copies off", got)
		}
		if got := header.Get("X-Markdown-Copies"); got != "" {
			t.Fatalf("X-Markdown-Copies reached the visitor: %q", got)
		}
	}
	status, _, _ := request(t, app, http.MethodGet, "/blog/hello.md", nil)
	if status != http.StatusNotFound {
		t.Fatalf("mirror status = %d, want 404", status)
	}

	mu.Lock()
	defer mu.Unlock()
	want := []string{"/blog/hello.md", "/blog/hello/", "/blog/hello.md"}
	if strings.Join(paths, " ") != strings.Join(want, " ") {
		t.Fatalf("origin paths = %v, want %v (the second negotiated request is a cache hit)", paths, want)
	}
}

func TestHasMarkdownLinkNeedsTheAlternateToTheMirror(t *testing.T) {
	const mirror = "/blog/hello.md"
	tests := []struct {
		name string
		link string
		want bool
	}{
		{"own mirror", `</blog/hello.md>; rel="alternate"; type="text/markdown"`, true},
		{"help link", `</docs/help.md>; rel="help"; type="text/markdown"`, false},
		{"alternate to another page", `</blog/other.md>; rel="alternate"; type="text/markdown"`, false},
		{"help link to the mirror", `</blog/hello.md>; rel="help"; type="text/markdown"`, false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			header := http.Header{}
			header.Add("Link", test.link)
			if got := hasMarkdownLink(header, mirror); got != test.want {
				t.Fatalf("hasMarkdownLink(%q) = %v, want %v", test.link, got, test.want)
			}
		})
	}
}
