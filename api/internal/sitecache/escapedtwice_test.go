package sitecache

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"gocms/api/internal/deploy"
	"gocms/api/internal/logging"
	"gocms/api/internal/redirects"
)

func TestAnAddressEscapedTwiceIsNotFound(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	outputDir, _ := staticSite(t, staticFixtureFiles())
	rules, err := NewRedirectCache(t.Context(), &fakeRedirectTable{items: []redirects.Redirect{
		{SourcePath: "/about/", Target: "/", Status: http.StatusUnavailableForLegalReasons},
		{SourcePath: "/%2561bout/", Target: "/", Status: http.StatusFound},
	}})
	if err != nil {
		t.Fatal(err)
	}
	for _, static := range []bool{false, true} {
		logs.Reset()
		origin, cache, notFound, hits := &readingOrigin{}, NewMemoryStore(1<<20), &fakeNotFound{}, &HitCounter{}
		site := httptest.NewServer(origin)
		t.Cleanup(site.Close)
		app, err := NewApp(Config{
			Origin: site.URL, Cache: cache, Redirects: rules, NotFound: notFound, Timeout: time.Second, LogRequests: logging.RequestLogAll, StaticDir: outputDir, Hits: hits,
			SiteBehavior: func(context.Context) (SiteBehavior, error) { return SiteBehavior{Static: static}, nil },
		})
		if err != nil {
			t.Fatal(err)
		}
		sent := 0
		for _, path := range []string{
			"/%2561bout/", "/abou%2574/", "/about%2509/", "/abou%25%37%34/", "/abou%25%0974/", "/%%36%31bout/", "/a%252561/", "/%252e%252e/about/",
			"/previe%2577/" + testPreviewToken + "/", "/preview%252F" + testPreviewToken + "/", "/%255Fimage/", "/media/%2561.jpg", "/api/v1/%2561",
		} {
			for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodPost} {
				if status, header, _ := rawRequest(t, app, method, path, nil); status != http.StatusNotFound || header.Get("Location") != "" {
					t.Errorf("static %v, %s %s = %d Location %q, want 404", static, method, path, status, header.Get("Location"))
				}
				sent++
			}
			postBeacon(t, app, `{"path":"`+path+`"}`, map[string]string{"X-Forwarded-For": path})
		}
		if got := origin.renders.Load(); got != 0 || len(cache.entries) != 0 || len(notFound.paths) != 0 {
			t.Errorf("static %v: %d renders, %d copies, logged paths %q; want none", static, got, len(cache.entries), notFound.paths)
		}
		records := 0
		for line := range strings.Lines(logs.String()) {
			if strings.Contains(line, `"path":"`+notFoundBeaconPath+`"`) {
				continue
			}
			records++
			if !strings.Contains(line, `"path":"/[escaped twice]/"`) || !strings.Contains(line, `"status":404`) || strings.Contains(line, testPreviewToken) {
				t.Errorf("static %v: the request log has %s", static, line)
				break
			}
		}
		counted := int64(0)
		for _, count := range hits.counts.load()[0] {
			counted += count
		}
		if records != sent || counted == 0 {
			t.Errorf("static %v: %d records and %d counted page requests for %d requests", static, records, counted, sent)
		}
		if status, _, _ := rawRequest(t, app, http.MethodGet, "/%61bout/", nil); status != http.StatusUnavailableForLegalReasons {
			t.Errorf("static %v, GET /%%61bout/ = %d, want the rule's 451", static, status)
		}
	}
}

// randomPath joins a few parts that are each spelled in more than one way, or
// spells one of addresses at random.
func randomPath(r *rand.Rand, addresses ...string) string {
	if n := r.IntN(2 * len(addresses)); n < len(addresses)*2-1 {
		return respell(r, addresses[n%len(addresses)])
	}
	parts := []string{
		"a", "%61", "b", "%62", "1", "%31", "6", "%36", "/", "/", "/", ".", "..", "%2e", "%2E", "%09", "%0a", "%", "%", "%6", "%25", "%2561",
		"ש", "%d7%a9", "%D7%A9", ",", "%2C", "%2c", "%2F", "%5c", "%FF", "|", "%7c", "%00", "%20",
	}
	for {
		path := "/"
		for range 1 + r.IntN(5) {
			path += parts[r.IntN(len(parts))]
		}
		if !strings.HasPrefix(path, "//") {
			return path + "/"
		}
	}
}

func respell(r *rand.Rand, address string) string {
	var b strings.Builder
	for i := range len(address) {
		switch c := address[i]; {
		case c == '/':
			b.WriteByte(c)
			if i+1 < len(address) {
				b.WriteString([]string{"", "", "", "", "./", "x/../", "%2e/", "x/%2E%2e/", "%09"}[r.IntN(9)])
			}
		case c != '%' && r.IntN(3) == 0:
			fmt.Fprintf(&b, []string{"%%%02x", "%%%02X"}[r.IntN(2)], c)
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// escapedPercent reports a path that the live door answers 404 because the
// renderer could read its image endpoint in one with any escaped percent sign.
func escapedPercent(path string) bool {
	return strings.Contains(path, "%25") || strings.Contains(redirects.PagePath(path), "%25")
}

// The front door, a purge of an address and the checks on a saved redirect each
// read a path on their own. However it is spelled, they have to agree.
func TestFrontDoorAndPurgeReadEverySpellingTheSameWay(t *testing.T) {
	r := rand.New(rand.NewPCG(970, 1))
	origin := &readingOrigin{}
	cache := NewMemoryStore(16 << 20)
	app, _ := newTestDoor(t, origin, cache, nil)
	drawn, twice := 0, 0
	for range 4000 {
		path := randomPath(r, "/a/b/")
		page := redirects.PagePath(path)
		status, _, _ := rawRequest(t, app, http.MethodGet, path, nil)
		if redirects.EscapedTwice(page) {
			twice++
		}
		want := http.StatusOK
		switch {
		case escapedPercent(path):
			want = http.StatusNotFound
		case redirects.CleanPath(page) != page:
			want = http.StatusFound
		}
		if status != want {
			t.Fatalf("GET %s = %d, want %d", path, status, want)
		}
		if want != http.StatusOK {
			continue
		}
		drawn++
		before := origin.renders.Load()
		// settings.Store.PurgePaths writes this tag.
		if err := cache.PurgeTags(t.Context(), []string{deploy.PathTag(redirects.CleanPath(page))}); err != nil {
			t.Fatal(err)
		}
		rawRequest(t, app, http.MethodGet, path, nil)
		rawRequest(t, app, http.MethodGet, page, nil)
		if got := origin.renders.Load() - before; got != 1 {
			t.Fatalf("renders of %s and its page %s after a purge = %d, want 1", path, page, got)
		}
	}
	if drawn < 1000 || twice < 50 {
		t.Fatalf("%d pages and %d paths escaped twice, want at least 1000 and 50", drawn, twice)
	}
}

func TestSaveChecksFollowEverySpellingAsAVisitorDoes(t *testing.T) {
	r := rand.New(rand.NewPCG(970, 2))
	table := &fakeRedirectTable{}
	rules, err := NewRedirectCache(t.Context(), table)
	if err != nil {
		t.Fatal(err)
	}
	site := httptest.NewServer(&readingOrigin{})
	t.Cleanup(site.Close)
	app, err := NewApp(Config{Origin: site.URL, Cache: &OffStore{}, Redirects: rules, Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	path := func() string {
		for {
			if p := randomPath(r, "/a/", "/ש/", "/50%/a/"); !escapedPercent(p) {
				return p
			}
		}
	}
	chains, loops := 0, 0
	for range 4000 {
		table.items = nil
		saved := ""
		for range 2 + r.IntN(2) {
			rule := redirects.Redirect{SourcePath: path(), Target: path(), Status: http.StatusFound}
			table.items = append(table.items, rule)
			saved += rule.SourcePath + " to " + rule.Target + "\n"
		}
		if err := rules.Reload(t.Context()); err != nil {
			t.Fatal(err)
		}
		start := table.items[0].SourcePath
		hops, loop := redirects.NewTable(table.items).Follow(start)
		visited := []string{}
		for at := start; len(visited) <= len(hops); {
			_, header, _ := rawRequest(t, app, http.MethodGet, at, nil)
			if at = header.Get("Location"); at == "" {
				break
			}
			visited = append(visited, at)
		}
		same := len(visited) == len(hops) || loop && len(visited) > len(hops)
		for i := 0; same && i < len(hops); i++ {
			same = encodeLocationTarget(hops[i].Target) == visited[i]
		}
		if !same {
			t.Fatalf("rules\n%sa visitor to %s goes to %q, the save check to %+v, loop %v", saved, start, visited, hops, loop)
		}
		if len(hops) > 0 {
			chains++
		}
		if loop {
			loops++
		}
	}
	if chains < 1000 || loops < 50 {
		t.Fatalf("%d chains and %d loops, want at least 1000 and 50", chains, loops)
	}
}
