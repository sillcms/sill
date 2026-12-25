package sitecache

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gocms/api/internal/deploy"
	"gocms/api/internal/redirects"
	"gocms/api/internal/storage"
)

func TestFrontDoorSendsPageTagsToCDN(t *testing.T) {
	cases := []struct {
		header, want string
	}{
		{"Cache-Tag", "entry:1,lang:en,site,path:/about,path:/about.md"},
		{"Surrogate-Key", "entry:1 lang:en site path:/about path:/about.md"},
	}
	for _, tc := range cases {
		t.Run(tc.header, func(t *testing.T) {
			var renders atomic.Int64
			server := httptest.NewServer(htmlOrigin(&renders, "entry:1, lang:en, site"))
			t.Cleanup(server.Close)
			app, err := NewApp(Config{Origin: server.URL, Cache: NewMemoryStore(1 << 20), Timeout: time.Second, CDNTagHeader: tc.header})
			if err != nil {
				t.Fatalf("NewApp: %v", err)
			}
			for _, state := range []string{"miss", "hit"} {
				status, header, _ := request(t, app, http.MethodGet, "/about/", nil)
				if status != http.StatusOK {
					t.Fatalf("%s status = %d, want 200", state, status)
				}
				if got := header.Get(tc.header); got != tc.want {
					t.Fatalf("%s %s = %q, want %q", state, tc.header, got, tc.want)
				}
			}
			if renders.Load() != 1 {
				t.Fatalf("renders = %d, want 1", renders.Load())
			}
		})
	}
}

func TestFrontDoorSendsNoCDNTagsByDefault(t *testing.T) {
	var renders atomic.Int64
	app, _ := newTestDoor(t, htmlOrigin(&renders, "entry:1, site"), nil, nil)
	_, header, _ := request(t, app, http.MethodGet, "/about/", nil)
	if got := header.Get("Cache-Tag"); got != "" {
		t.Fatalf("Cache-Tag = %q without a CDN tag header configured", got)
	}
}

func TestEveryCDNCacheableResponseCarriesPurgeTags(t *testing.T) {
	const id = "0b6f8a4e-6d1c-4c8e-9a51-3f2a1d7c9e10"
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/_image/":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte("png"))
		case strings.HasPrefix(r.URL.Path, "/api/public/"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[]}`))
		default:
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("X-Cache-Tags", "entry:1, site")
			_, _ = w.Write([]byte("<html>page</html>"))
		}
	}))
	t.Cleanup(origin.Close)
	driver, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	png := []byte("\x89PNG\r\n\x1a\nimage")
	if err := driver.Put(t.Context(), "2026/12/"+id+".png", bytes.NewReader(png), int64(len(png)), "image/png"); err != nil {
		t.Fatal(err)
	}
	app, err := NewApp(Config{
		Origin: origin.URL, APIOrigin: origin.URL, Cache: NewMemoryStore(1 << 20), Timeout: time.Second,
		Media:        driver,
		Redirects:    fakeRedirects{byPath: map[string]redirects.Redirect{"/old/": {SourcePath: "/old/", Target: "/new/", Status: 301}}},
		SiteBehavior: func(context.Context) (SiteBehavior, error) { return SiteBehavior{RobotsTxt: "User-agent: *\n"}, nil },
		CDNTagHeader: "Cache-Tag",
	})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	cases := []struct{ path, want string }{
		{"/_image/?href=%2Fmedia%2F2026%2F12%2F" + id + ".png&w=640&f=webp&q=85", "media:" + id},
		{"/api/public/v1/entries?lang=en", "public-api"},
		{"/media/2026/12/" + id + ".png", "media:" + id},
		{"/robots.txt", "site"},
		{"/old/", "redirects,site"},
		{"/about/?page=2", "entry:1,site," + deploy.PathTag("/about") + "," + deploy.PathTag("/about.md")},
	}
	for _, tc := range cases {
		// The second request is a front-door cache hit where the path is cached.
		for range 2 {
			_, header, _ := request(t, app, http.MethodGet, tc.path, nil)
			if got := header.Get("Cache-Tag"); got != tc.want {
				t.Fatalf("GET %s Cache-Tag = %q, want %q", tc.path, got, tc.want)
			}
		}
	}
}

func TestStaticFilesCarrySiteAndAddressTagsForCDN(t *testing.T) {
	files := staticFixtureFiles()
	files["blog/hello/index.html"] = "<h1>hello</h1>"
	outputDir, _ := staticSite(t, files)
	app, err := NewApp(Config{Origin: "http://renderer.invalid", StaticDir: outputDir, Timeout: 100 * time.Millisecond, CDNTagHeader: "Cache-Tag"})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	for _, tc := range []struct {
		path string
		want []string
	}{
		{"/blog/hello/", []string{"site", deploy.PathTag("/blog/hello"), deploy.PathTag("/blog/hello.md")}},
		{"/blog/hello.md", []string{"site", deploy.PathTag("/blog/hello.md"), deploy.PathTag("/blog/hello")}},
	} {
		status, header, _ := request(t, app, http.MethodGet, tc.path, nil)
		if status != http.StatusOK {
			t.Fatalf("GET %s = %d, want 200", tc.path, status)
		}
		got := parseTags(header.Get("Cache-Tag"))
		if len(got) != len(tc.want) {
			t.Fatalf("GET %s Cache-Tag = %q, want tags %v", tc.path, header.Get("Cache-Tag"), tc.want)
		}
		for _, tag := range tc.want {
			if !slices.Contains(got, tag) {
				t.Errorf("GET %s Cache-Tag = %q, missing %s", tc.path, header.Get("Cache-Tag"), tag)
			}
		}
	}
}

func TestCDNTagsOverBudgetFallBackToEveryPublish(t *testing.T) {
	tags := []string{"entry:0b6f8a4e-6d1c-4c8e-9a51-3f2a1d7c9e10", "site"}
	for i := range 400 {
		tags = append(tags, fmt.Sprintf("term:00000000-0000-4000-8000-%012d", i))
	}
	var renders atomic.Int64
	server := httptest.NewServer(htmlOrigin(&renders, strings.Join(tags, ", ")))
	t.Cleanup(server.Close)
	app, err := NewApp(Config{Origin: server.URL, Cache: NewMemoryStore(1 << 20), Timeout: time.Second, CDNTagHeader: "Cache-Tag"})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	for _, state := range []string{"miss", "hit"} {
		status, header, _ := request(t, app, http.MethodGet, "/tagged/", nil)
		if status != http.StatusOK {
			t.Fatalf("%s status = %d, want 200", state, status)
		}
		if got := header.Get("Cache-Tag"); got != CDNFallbackTag {
			t.Fatalf("%s Cache-Tag is %d bytes, want %q for a tag list over budget", state, len(got), CDNFallbackTag)
		}
	}
}
