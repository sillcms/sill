package content_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"gocms/api/internal/redirects"
	"gocms/api/internal/sitecache"
	"gocms/api/internal/testdb"
)

// The links list and the front door read an address with ".." and a slash
// written another way as the same page.
func TestLinksReadDotSegmentsAsTheFrontDoor(t *testing.T) {
	f := newLinksFixture(t)
	target, _ := publishedEntry(t, f.Store, f.editor, "target")
	var rendered atomic.Value
	origin := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { rendered.Store(r.URL.EscapedPath()) }))
	defer origin.Close()
	rules, err := sitecache.NewRedirectCache(t.Context(), redirects.NewStore(f.pool, &testdb.Notifier{}))
	if err != nil {
		t.Fatal(err)
	}
	door, err := sitecache.NewApp(sitecache.Config{Origin: origin.URL, Cache: sitecache.NewMemoryStore(1), Redirects: rules, Timeout: time.Second,
		SiteBehavior: func(context.Context) (sitecache.SiteBehavior, error) { return sitecache.SiteBehavior{}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	// visit returns the path the renderer gets for a visitor who opens path.
	visit := func(path string) string {
		rendered.Store("")
		for range 3 {
			res, err := door.Test(httptest.NewRequest(http.MethodGet, path, nil))
			if err != nil {
				t.Fatal(err)
			}
			_ = res.Body.Close()
			location, err := url.Parse(res.Header.Get("Location"))
			if err != nil || res.Header.Get("Location") == "" {
				break
			}
			path = (&url.URL{Path: "/"}).ResolveReference(location).EscapedPath()
		}
		return rendered.Load().(string)
	}
	leads := 0
	paths := []string{
		"/blog/%2F/../target/", "/blog/%5C/../target/", "/blog/%2F../target/", "/blog/%5C..%2Ftarget/",
		"/blog//../target/", "/x/%2F../blog/y/../target/", "/blog/x%2Fy/%2E%2E/target/", "/blog/%2F/%2F/../../target/",
		"/blog/%09%2F../target/", "/blog/%09/..%2Ftarget/",
		"/%09/other.example/../blog/target/", "/%09/blog/x/../target/", "/%0A/%0d/blog/target/x/../",
	}
	for i, path := range paths {
		e := f.create(t, linking("door-"+string(rune('a'+i)), linkText(path)))
		page := visit(path)
		if page == "" {
			t.Fatalf("%s reached no page", path)
		}
		got := f.links(t, e.ID).Data[0]
		if want := page == "/blog/target/"; want != (got.EntryID != nil && *got.EntryID == target.ID) {
			t.Errorf("a visitor of %s gets %s, the links list has %s %s", path, page, got.State, got.Path)
		} else if want {
			leads++
		}
	}
	if leads == 0 || leads == len(paths) {
		t.Errorf("%d of %d addresses lead to the target, want some of each", leads, len(paths))
	}
}
