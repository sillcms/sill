package content_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/content"
	"gocms/api/internal/redirects"
	"gocms/api/internal/sitecache"
	"gocms/api/internal/testdb"
)

// The links list and the front door read an address with "..", a slash written
// another way or an escaped tab or line break as the same page.
func TestLinksReadDotSegmentsAsTheFrontDoor(t *testing.T) {
	f := newLinksFixture(t)
	target, _ := publishedEntry(t, f.Store, f.editor, "target")
	moved := redirects.NewStore(f.pool, &testdb.Notifier{})
	for _, source := range []string{"/old/moved/", "/typo%09/"} {
		if _, err := moved.Create(t.Context(), redirects.Input{SourcePath: source, Target: "/blog/target/", Status: 301}, nil); err != nil {
			t.Fatal(err)
		}
	}
	var rendered atomic.Value
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.EscapedPath()
		if !strings.HasSuffix(path, "/") {
			// As the renderer does with trailingSlash "always".
			w.Header().Set("Location", path+"/")
			w.WriteHeader(http.StatusMovedPermanently)
			return
		}
		rendered.Store(path)
	}))
	defer origin.Close()
	rules, err := sitecache.NewRedirectCache(t.Context(), moved)
	if err != nil {
		t.Fatal(err)
	}
	door, err := sitecache.NewApp(sitecache.Config{Origin: origin.URL, Cache: sitecache.NewMemoryStore(1), Redirects: rules, Timeout: 5 * time.Second,
		SiteBehavior: func(context.Context) (sitecache.SiteBehavior, error) { return sitecache.SiteBehavior{}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	// visit returns the path the renderer gets for a visitor who opens path, or
	// "" when the front door answers that there is no page.
	visit := func(path string) string {
		rendered.Store("")
		path = strings.ReplaceAll(path, `\`, "/")
		for range 6 {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			// Sends a malformed escape as it is.
			req.URL.Opaque = path
			res, err := door.Test(req, fiber.TestConfig{Timeout: 5 * time.Second})
			if err != nil {
				t.Fatal(err)
			}
			_ = res.Body.Close()
			if path = res.Header.Get("Location"); path == "" {
				break
			}
		}
		return rendered.Load().(string)
	}
	paths := []string{
		"/blog/%2F/../target/", "/blog/%5C/../target/", "/blog/%2F../target/", "/blog/%5C..%2Ftarget/",
		"/blog//../target/", "/x/%2F../blog/y/../target/", "/blog/x%2Fy/%2E%2E/target/", "/blog/%2F/%2F/../../target/",
		"/blog/%09%2F../target/", "/blog/%09/..%2Ftarget/",
		"/%09/other.example/../blog/target/", "/%09/blog/x/../target/", "/%0A/%0d/blog/target/x/../",
		"/blog/target/..%0a/../", "/blog/target/.%09./%2E./", "/x/.%0D./blog/target/", "/x/%0A/..%2F../blog/target/",
		// No escaped tab is left out of a path with a malformed escape.
		"/50%/.%09./blog/target/", "/50%/%2F../blog/%09/target/",
		// Escaped twice, so there is no page.
		"/%2561/%2F../blog/target/",
		// Through a redirect, after the site's own ones.
		"/typo%09/", "/typo/", "/old//moved%09", "/x/../old//moved",
	}
	// The front door answers 404 for any other "%25" too, but only on a site that
	// is not static, so those say nothing about how it reads an address.
	paths = append(paths, slices.DeleteFunc(content.RandomPaths(2000), func(p string) bool { return strings.Contains(p, "%25") })...)
	page, err := f.EntryLinks(t.Context(), f.create(t, linking("door", linkText(paths...))), f.reader, len(paths), 0)
	if err != nil || len(page.Data) != len(paths) {
		t.Fatalf("links = %d, %v; want %d", len(page.Data), err, len(paths))
	}
	leads, wrong := 0, 0
	for i, path := range paths {
		at, got := visit(path), page.Data[i]
		if want := at == "/blog/target/"; want != (got.EntryID != nil && *got.EntryID == target.ID) {
			if wrong++; wrong <= 20 {
				t.Errorf("a visitor of %s gets %q, the links list has %s %s", path, at, got.State, got.Path)
			}
		} else if want {
			leads++
		}
	}
	if wrong > 20 {
		t.Errorf("%d of %d addresses are read as another page", wrong, len(paths))
	}
	if leads < 100 || leads > len(paths)-100 {
		t.Errorf("%d of %d addresses lead to the target, want many of each", leads, len(paths))
	}
}
