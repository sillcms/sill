package sitecache

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/cachelifetime"
	"gocms/api/internal/redirects"
)

// unpurgedControl is the header of a page while no CDN purge by tag is set up.
func unpurgedControl(staleIfError time.Duration) string {
	return cacheControlValue(cachelifetime.Archives, cachelifetime.UnpurgedCDN, staleIfError)
}

// purgedEntryControl is the header of an entry page while a CDN is purged by tag.
const purgedEntryControl = "public, s-maxage=3600, stale-while-revalidate=600, stale-if-error=604800"

const searchKind = "/search/?q=hello"

// kindPages has one address of every kind the door caches, with the headers the
// renderer or the API gives it.
var kindPages = []struct {
	path, contentType, tags, cacheControl string
}{
	{"/", "text/html; charset=utf-8", "entry:home, group:home, lang:en, site", ""},
	{"/de/", "text/html; charset=utf-8", "list:post:de, lang:de, site", ""},
	{"/hello/", "text/html; charset=utf-8", "entry:one, group:one, lang:en, site", ""},
	{"/hello.md", "text/markdown; charset=utf-8", "entry:one, group:one, lang:en, site", ""},
	{"/blog/", "text/html; charset=utf-8", "list:post:en, lang:en, site", ""},
	{"/blog/page/2/", "text/html; charset=utf-8", "list:post:en, lang:en, site", ""},
	{"/category/news/", "text/html; charset=utf-8", "term:news, list:post:en, lang:en, site", ""},
	{"/rss-en.xml", "application/rss+xml; charset=utf-8", "list:post:en, lang:en, site", ""},
	{"/sitemap-en.xml", "application/xml; charset=utf-8", "list:post:en, lang:en, site", ""},
	{"/llms.txt", "text/plain; charset=utf-8", "list:post:en, lang:en, site", ""},
	{"/AGENTS.md", "text/markdown; charset=utf-8", "list:post:en, lang:en, site", ""},
	{"/robots.txt", "text/plain; charset=utf-8", "site", ""},
	{"/custom/", "text/html; charset=utf-8", "", ""},
	{searchKind, "text/html; charset=utf-8", "", "no-store"},
	{"/api/public/v1/entries?lang=en", "application/json", "", ""},
}

// kindDoor serves kindPages, each body with a render count of its own, and a
// managed redirect at /old/.
type kindDoor struct {
	t       *testing.T
	app     *fiber.App
	clock   atomic.Int64
	down    atomic.Bool
	build   atomic.Pointer[string]
	renders atomic.Int64
}

func newKindDoor(t *testing.T, behavior *SiteBehavior, configure ...func(*Config)) *kindDoor {
	t.Helper()
	d := &kindDoor{t: t}
	d.clock.Store(time.Now().UnixNano())
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if d.down.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		for _, page := range kindPages {
			if path, _, _ := strings.Cut(page.path, "?"); path != r.URL.Path {
				continue
			}
			w.Header().Set("Content-Type", page.contentType)
			if page.tags != "" {
				w.Header().Set("X-Cache-Tags", page.tags)
			}
			if page.cacheControl != "" {
				w.Header().Set("Cache-Control", page.cacheControl)
			}
			if build := d.build.Load(); build != nil && !strings.HasPrefix(page.path, "/api/") {
				w.Header().Set("X-Sill-Build", *build)
			}
			_, _ = fmt.Fprintf(w, "render %d", d.renders.Add(1))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(origin.Close)
	cfg := Config{
		Origin: origin.URL, APIOrigin: origin.URL, Cache: NewMemoryStore(1 << 20), Timeout: time.Second,
		Redirects: fakeRedirects{byPath: map[string]redirects.Redirect{
			"/old/":  {ID: uuid.New(), SourcePath: "/old/", Target: "/hello/", Status: 301},
			"/gone/": {ID: uuid.New(), SourcePath: "/gone/", Status: 410},
		}},
		Now: func() time.Time { return time.Unix(0, d.clock.Load()) },
	}
	if behavior != nil {
		cfg.SiteBehavior = func(context.Context) (SiteBehavior, error) { return *behavior, nil }
	}
	for _, edit := range configure {
		edit(&cfg)
	}
	app, err := NewApp(cfg)
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	d.app = app
	return d
}

func (d *kindDoor) get(path string) (status int, header http.Header, body string) {
	d.t.Helper()
	status, header, raw := request(d.t, d.app, http.MethodGet, path, nil)
	return status, header, string(raw)
}

// checkOwnCopy fails unless the door serves its own copy of path for exactly
// want before it asks the renderer again.
func (d *kindDoor) checkOwnCopy(path string, want time.Duration) {
	d.t.Helper()
	_, _, first := d.get(path)
	start := d.clock.Load()
	d.clock.Store(start + int64(want-time.Second))
	if _, _, body := d.get(path); body != first {
		d.t.Errorf("%s: own copy is rendered again before %s", path, want)
	}
	d.clock.Store(start + int64(want))
	if _, _, body := d.get(path); body == first {
		d.t.Errorf("%s: own copy is still served after %s", path, want)
	}
}

func tagPurgedCDN(c *Config) { c.CDNTagHeader = "Cache-Tag" }

func TestEachKindHasItsOwnLifetime(t *testing.T) {
	const week, day = ", stale-if-error=604800", ", stale-if-error=86400"
	for _, tc := range []struct {
		path string
		own  time.Duration
		// The Cache-Control behind a CDN that is purged by tag, and behind any other.
		purged, unpurged string
	}{
		{"/", 5 * time.Minute, "public, s-maxage=300, stale-while-revalidate=600" + week, "public, s-maxage=60, stale-while-revalidate=600" + week},
		{"/de/", 5 * time.Minute, "public, s-maxage=300, stale-while-revalidate=600" + day, "public, s-maxage=60, stale-while-revalidate=600" + day},
		{"/hello/", time.Hour, "public, s-maxage=3600, stale-while-revalidate=600" + week, "public, s-maxage=60, stale-while-revalidate=600" + week},
		{"/hello.md", time.Hour, "public, s-maxage=3600, stale-while-revalidate=600" + week, "public, s-maxage=60, stale-while-revalidate=600" + week},
		{"/blog/", 10 * time.Minute, "public, s-maxage=600, stale-while-revalidate=600" + day, "public, s-maxage=60, stale-while-revalidate=600" + day},
		{"/blog/page/2/", 10 * time.Minute, "public, s-maxage=600, stale-while-revalidate=600" + day, "public, s-maxage=60, stale-while-revalidate=600" + day},
		{"/category/news/", 10 * time.Minute, "public, s-maxage=600, stale-while-revalidate=600" + day, "public, s-maxage=60, stale-while-revalidate=600" + day},
		{"/rss-en.xml", 5 * time.Minute, "public, s-maxage=300, stale-while-revalidate=600" + day, "public, s-maxage=60, stale-while-revalidate=600" + day},
		{"/sitemap-en.xml", time.Hour, "public, s-maxage=3600, stale-while-revalidate=600" + day, "public, s-maxage=60, stale-while-revalidate=600" + day},
		{"/llms.txt", time.Hour, "public, s-maxage=3600, stale-while-revalidate=600" + day, "public, s-maxage=60, stale-while-revalidate=600" + day},
		{"/AGENTS.md", time.Hour, "public, s-maxage=3600, stale-while-revalidate=600" + day, "public, s-maxage=60, stale-while-revalidate=600" + day},
		{"/robots.txt", 5 * time.Minute, "public, s-maxage=300, stale-while-revalidate=600" + day, "public, s-maxage=60, stale-while-revalidate=600" + day},
		{"/custom/", time.Minute, "public, s-maxage=60, stale-while-revalidate=600" + day, "public, s-maxage=60, stale-while-revalidate=600" + day},
		{searchKind, time.Minute, "no-store", "no-store"},
		{"/api/public/v1/entries?lang=en", time.Minute, "public, max-age=60, stale-while-revalidate=300", "public, max-age=60, stale-while-revalidate=300"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			behavior := &SiteBehavior{LanguageRoots: []string{"/", "/de/"}}
			purged := newKindDoor(t, behavior, tagPurgedCDN)
			purged.checkOwnCopy(tc.path, tc.own)
			if _, header, _ := purged.get(tc.path); header.Get("Cache-Control") != tc.purged {
				t.Errorf("Cache-Control behind a CDN purged by tag = %q, want %q", header.Get("Cache-Control"), tc.purged)
			}
			unpurged := newKindDoor(t, behavior)
			if _, header, _ := unpurged.get(tc.path); header.Get("Cache-Control") != tc.unpurged {
				t.Errorf("Cache-Control without a CDN purge = %q, want %q", header.Get("Cache-Control"), tc.unpurged)
			}
			unpurged.checkOwnCopy(tc.path, tc.own)
		})
	}
}

func TestCDNGetsLongLifetimesOnlyWhilePublishesPurgeItByTag(t *testing.T) {
	short := unpurgedControl(entryStaleIfError)
	for _, tc := range []struct {
		name      string
		behavior  SiteBehavior
		configure func(*Config)
		want      string
	}{
		{"purged by tag", SiteBehavior{}, tagPurgedCDN, purgedEntryControl},
		{"no purge", SiteBehavior{}, func(*Config) {}, short},
		{"purged by address", SiteBehavior{}, func(c *Config) { tagPurgedCDN(c); c.CDNPurgesByURL = true }, short},
		{"purging turned off in the admin", SiteBehavior{CDNPurgeOff: true}, tagPurgedCDN, short},
		{"a saved lifetime without a purge", SiteBehavior{CacheLifetimes: cachelifetime.Seconds{cachelifetime.Entries: 7200}}, func(*Config) {}, short},
		{"PAGE_CACHE_TTL without a purge", SiteBehavior{}, func(c *Config) { c.PageTTL = 30 * time.Minute },
			"public, s-maxage=1800, stale-while-revalidate=600, stale-if-error=604800"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, header, _ := newKindDoor(t, &tc.behavior, tc.configure).get("/hello/")
			if got := header.Get("Cache-Control"); got != tc.want {
				t.Errorf("Cache-Control = %q, want %q", got, tc.want)
			}
		})
	}
	t.Run("settings that cannot be read", func(t *testing.T) {
		door := newKindDoor(t, nil, tagPurgedCDN, func(c *Config) {
			c.SiteBehavior = func(context.Context) (SiteBehavior, error) { return SiteBehavior{}, context.DeadlineExceeded }
		})
		if _, header, _ := door.get("/hello/"); header.Get("Cache-Control") != short {
			t.Errorf("Cache-Control = %q, want %q", header.Get("Cache-Control"), short)
		}
	})
}

func TestManagedRedirectLifetime(t *testing.T) {
	behavior := &SiteBehavior{}
	for _, tc := range []struct {
		name      string
		lifetimes cachelifetime.Seconds
		configure func(*Config)
		want      string
	}{
		{"behind a CDN purged by tag", nil, tagPurgedCDN, "public, s-maxage=300"},
		{"without a CDN purge", nil, func(*Config) {}, "public, s-maxage=60"},
		{"saved", cachelifetime.Seconds{cachelifetime.Redirects: 900}, tagPurgedCDN, "public, s-maxage=900"},
		{"zero", cachelifetime.Seconds{cachelifetime.Redirects: 0}, tagPurgedCDN, revalidateCacheControl},
	} {
		t.Run(tc.name, func(t *testing.T) {
			behavior.CacheLifetimes = tc.lifetimes
			door := newKindDoor(t, behavior, tc.configure)
			if status, header, _ := door.get("/old/"); status != http.StatusMovedPermanently || header.Get("Cache-Control") != tc.want {
				t.Errorf("/old/ = %d, Cache-Control %q, want 301 and %q", status, header.Get("Cache-Control"), tc.want)
			}
			if status, header, _ := door.get("/gone/"); status != http.StatusGone || header.Get("Cache-Control") != "" {
				t.Errorf("/gone/ = %d, Cache-Control %q, want 410 without one", status, header.Get("Cache-Control"))
			}
		})
	}
}

func TestSavedLifetimeAppliesFromTheNextRequest(t *testing.T) {
	behavior := &SiteBehavior{}
	door := newKindDoor(t, behavior, tagPurgedCDN)
	behavior.CacheLifetimes = cachelifetime.Seconds{cachelifetime.Entries: 120, cachelifetime.PublicAPI: 600, cachelifetime.Search: 300}
	for path, want := range map[string]struct {
		own    time.Duration
		header string
	}{
		"/hello/":                        {2 * time.Minute, "public, s-maxage=120, stale-while-revalidate=20, stale-if-error=604800"},
		"/blog/":                         {10 * time.Minute, "public, s-maxage=600, stale-while-revalidate=600, stale-if-error=86400"},
		"/api/public/v1/entries?lang=en": {10 * time.Minute, "public, max-age=60, s-maxage=600, stale-while-revalidate=300"},
		searchKind:                       {5 * time.Minute, "no-store"},
	} {
		door.checkOwnCopy(path, want.own)
		if _, header, _ := door.get(path); header.Get("Cache-Control") != want.header {
			t.Errorf("%s: Cache-Control = %q, want %q", path, header.Get("Cache-Control"), want.header)
		}
	}
}

func TestZeroLifetimeRendersEachTimeAndStillCoversAnOutage(t *testing.T) {
	door := newKindDoor(t, &SiteBehavior{CacheLifetimes: cachelifetime.Seconds{cachelifetime.Entries: 0}}, tagPurgedCDN)
	_, _, first := door.get("/hello/")
	_, header, second := door.get("/hello/")
	if first == second {
		t.Errorf("second request got %q again, want a new render", second)
	}
	if got := header.Get("Cache-Control"); got != revalidateCacheControl {
		t.Errorf("Cache-Control = %q, want %q", got, revalidateCacheControl)
	}
	door.down.Store(true)
	if status, _, body := door.get("/hello/"); status != http.StatusOK || body != second {
		t.Errorf("with the renderer down = %d %q, want 200 and the last copy %q", status, body, second)
	}
}

// An installation that sets PAGE_CACHE_TTL keeps the headers and the lifetime it
// had for every page, until a value is saved for a kind.
func TestPageCacheTTLStaysTheLifetimeOfEveryPage(t *testing.T) {
	behavior := &SiteBehavior{LanguageRoots: []string{"/", "/de/"}, CacheLifetimes: cachelifetime.Seconds{cachelifetime.Archives: 1200}}
	door := newKindDoor(t, behavior, tagPurgedCDN, func(c *Config) { c.PageTTL = 90 * time.Second })
	for path, want := range map[string]struct {
		own    time.Duration
		header string
	}{
		"/":               {90 * time.Second, "public, s-maxage=90, stale-while-revalidate=600, stale-if-error=604800"},
		"/hello/":         {90 * time.Second, "public, s-maxage=90, stale-while-revalidate=600, stale-if-error=604800"},
		"/rss-en.xml":     {90 * time.Second, "public, s-maxage=90, stale-while-revalidate=600, stale-if-error=86400"},
		"/sitemap-en.xml": {90 * time.Second, "public, s-maxage=90, stale-while-revalidate=600, stale-if-error=86400"},
		"/custom/":        {90 * time.Second, "public, s-maxage=90, stale-while-revalidate=600, stale-if-error=86400"},
		"/blog/":          {20 * time.Minute, "public, s-maxage=1200, stale-while-revalidate=600, stale-if-error=86400"},
	} {
		door.checkOwnCopy(path, want.own)
		if _, header, _ := door.get(path); header.Get("Cache-Control") != want.header {
			t.Errorf("%s: Cache-Control = %q, want %q", path, header.Get("Cache-Control"), want.header)
		}
	}
}

// A page links to scripts and styles that only its own renderer build has, so it
// must not be served once another build answers.
func TestPageOfAnOlderRendererBuildIsRenderedAgain(t *testing.T) {
	door := newKindDoor(t, &SiteBehavior{})
	setBuild := func(build string) { door.build.Store(&build) }
	setBuild("one")
	_, header, first := door.get("/hello/")
	if got := header.Get("X-Sill-Build"); got != "" {
		t.Errorf("X-Sill-Build leaked to the visitor: %q", got)
	}
	_, _, feed := door.get("/rss-en.xml")
	_, _, api := door.get("/api/public/v1/entries?lang=en")
	if _, _, again := door.get("/hello/"); again != first {
		t.Fatalf("second request = %q, want the cached %q", again, first)
	}

	setBuild("two")
	door.get("/blog/")
	_, _, renewed := door.get("/hello/")
	if renewed == first {
		t.Errorf("a page of build one is still served after build two answered")
	}
	if _, _, again := door.get("/hello/"); again != renewed {
		t.Errorf("a page of the current build = %q, want the cached %q", again, renewed)
	}
	if _, _, again := door.get("/rss-en.xml"); again == feed {
		t.Errorf("the feed of build one is still served after build two answered")
	}
	if _, _, again := door.get("/api/public/v1/entries?lang=en"); again != api {
		t.Errorf("the API's answer = %q, want the cached %q", again, api)
	}

	setBuild("three")
	door.get("/blog/page/2/")
	door.down.Store(true)
	if status, _, body := door.get("/hello/"); status != http.StatusOK || body != renewed {
		t.Errorf("with the renderer down = %d %q, want 200 and the older copy %q", status, body, renewed)
	}
}

func TestResizedImageOutlivesARendererBuild(t *testing.T) {
	var renders atomic.Int64
	app := newImageTestDoor(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Sill-Build", fmt.Sprint(renders.Add(1)))
		if strings.HasPrefix(r.URL.Path, "/_image") {
			w.Header().Set("Content-Type", "image/webp")
		} else {
			w.Header().Set("Content-Type", "text/html")
		}
		_, _ = fmt.Fprintf(w, "render %d", renders.Load())
	}), nil)
	const image = "/_image/?href=%2Fmedia%2F2026%2F12%2F0b6f8a4e-6d1c-4c8e-9a51-3f2a1d7c9e10.jpg&w=640&f=webp&q=85"
	_, _, first := request(t, app, http.MethodGet, image, nil)
	request(t, app, http.MethodGet, "/hello/", nil)
	if _, _, again := request(t, app, http.MethodGet, image, nil); string(again) != string(first) {
		t.Errorf("image after a new renderer build = %q, want the cached %q", again, first)
	}
}

// The renderer purges the answer's tags before it answers, as a publish that
// lands in the middle of a render does.
func TestAnswerPurgedWhileItRenderedIsNotKept(t *testing.T) {
	redis := func() (Store, *PurgeGate) {
		store := newRedisStore(newFakeRedis())
		store.purgeGate.trust(0)
		return store, store.purgeGate
	}
	memory := func() (Store, *PurgeGate) { return NewMemoryStore(1 << 20), nil }
	off := func() (Store, *PurgeGate) { return &OffStore{}, nil }
	const image = "/_image/?href=%2Fmedia%2F2026%2F12%2F0b6f8a4e-6d1c-4c8e-9a51-3f2a1d7c9e10.jpg&w=640&f=webp&q=85"
	for _, tc := range []struct {
		path, contentType, tags, purge string
		open                           func() (Store, *PurgeGate)
	}{
		{"/hello/", "text/html", "entry:one, site", "entry:one", memory},
		{"/hello/", "text/html", "entry:one, site", "entry:one", redis},
		{"/api/public/v1/entries?lang=en", "application/json", "", publicAPITag, memory},
		{"/api/public/v1/entries?lang=en", "application/json", "", publicAPITag, redis},
		{searchKind, "text/html", "site", publicAPITag, memory},
		{image, "image/webp", "", "media:0b6f8a4e-6d1c-4c8e-9a51-3f2a1d7c9e10", memory},
		{"/hello/", "text/html", "entry:one, site", "entry:one", off},
		{"/api/public/v1/entries?lang=en", "application/json", "", publicAPITag, off},
		{image, "image/webp", "", "media:0b6f8a4e-6d1c-4c8e-9a51-3f2a1d7c9e10", off},
	} {
		store, gate := tc.open()
		t.Run(fmt.Sprintf("%s %T", tc.path, store), func(t *testing.T) {
			var renders atomic.Int64
			origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if renders.Add(1) == 1 {
					if err := store.PurgeTags(context.Background(), []string{tc.purge}); err != nil {
						t.Errorf("purge: %v", err)
					}
				}
				w.Header().Set("Content-Type", tc.contentType)
				w.Header().Set("CDN-Cache-Control", "max-age=3600")
				if tc.tags != "" {
					w.Header().Set("X-Cache-Tags", tc.tags)
				}
				_, _ = fmt.Fprintf(w, "render %d", renders.Load())
			}))
			t.Cleanup(origin.Close)
			app, err := NewApp(Config{
				Origin: origin.URL, APIOrigin: origin.URL, Cache: store, PurgeGate: gate, Timeout: time.Second, CDNTagHeader: "Cache-Tag",
			})
			if err != nil {
				t.Fatal(err)
			}
			_, header, body := request(t, app, http.MethodGet, tc.path, nil)
			if string(body) != "render 1" || header.Get("Cache-Control") != "no-store" {
				t.Errorf("%q with Cache-Control %q, want the first render and no-store", body, header.Get("Cache-Control"))
			}
			for _, name := range []string{"Cache-Tag", "CDN-Cache-Control"} {
				if got := header.Get(name); got != "" {
					t.Errorf("%s = %q, want none", name, got)
				}
			}
			_, header, body = request(t, app, http.MethodGet, tc.path, nil)
			if string(body) != "render 2" || header.Get("Cache-Tag") == "" {
				t.Errorf("next request got %q with Cache-Tag %q, want a second render with its tags", body, header.Get("Cache-Tag"))
			}
		})
	}
}

func TestNoLifetimeCachesAPrivateOrFailedAnswer(t *testing.T) {
	day := int(cachelifetime.Max / time.Second)
	behavior := &SiteBehavior{CacheLifetimes: cachelifetime.Seconds{}}
	for kind := range cachelifetime.Defaults(0) {
		behavior.CacheLifetimes[kind] = day
	}
	for _, tc := range []struct {
		name, path   string
		request      map[string]string
		status       int
		answer       map[string]string
		cacheControl string
	}{
		{"signed in", "/hello/", map[string]string{"Cookie": "cms_session=x"}, 200, nil, privateCacheControl},
		{"preview", "/preview/" + testPreviewToken, nil, 200, nil, privateCacheControl},
		{"sets a cookie", "/hello/", nil, 200, map[string]string{"Set-Cookie": "a=b"}, ""},
		{"private", "/hello/", nil, 200, map[string]string{"Cache-Control": "private"}, "private"},
		{"not found", "/hello/", nil, 404, nil, ""},
		{"server error", "/hello/", nil, 500, nil, ""},
		{"API error", "/api/public/v1/entries", nil, 422, nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var renders atomic.Int64
			origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				renders.Add(1)
				w.Header().Set("Content-Type", "text/html")
				w.Header().Set("X-Cache-Tags", "entry:one, site")
				for name, value := range tc.answer {
					w.Header().Set(name, value)
				}
				w.WriteHeader(tc.status)
			}))
			t.Cleanup(origin.Close)
			app, err := NewApp(Config{
				Origin: origin.URL, APIOrigin: origin.URL, Cache: NewMemoryStore(1 << 20), Timeout: time.Second, CDNTagHeader: "Cache-Tag",
				SiteBehavior: func(context.Context) (SiteBehavior, error) { return *behavior, nil },
			})
			if err != nil {
				t.Fatal(err)
			}
			for range 2 {
				_, header, _ := request(t, app, http.MethodGet, tc.path, tc.request)
				if got := header.Get("Cache-Control"); got != tc.cacheControl {
					t.Errorf("Cache-Control = %q, want %q", got, tc.cacheControl)
				}
			}
			if got := renders.Load(); got != 2 {
				t.Errorf("renders for two requests = %d, want 2", got)
			}
		})
	}
}
