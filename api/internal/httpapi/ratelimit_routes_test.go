package httpapi_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/adaptor"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/sitecache"
	"gocms/api/internal/testdb"
)

// searchCall sends a public search as client, a forwarded address.
func searchCall(t *testing.T, app *fiber.App, path, client string) (int, http.Header) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if client != "" {
		req.Header.Set("X-Forwarded-For", client)
	}
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode, resp.Header
}

func searchPath(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	code := "x" + strings.ReplaceAll(uuid.NewString(), "-", "")[:8]
	if _, err := pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix, is_default) VALUES ($1, $1, false)`, code); err != nil {
		t.Fatalf("insert language: %v", err)
	}
	return "/api/public/v1/search?lang=" + code + "&q=" + url.QueryEscape("zebra")
}

func TestPublicSearchIsLimitedPerClient(t *testing.T) {
	trusted, err := sitecache.ParseTrustedProxies([]string{"0.0.0.0/32"}) // app.Test connects from 0.0.0.0
	if err != nil {
		t.Fatal(err)
	}
	app, pool := newApp(t, func(d *httpapi.Deps) { d.PublicSearchRate = 60; d.TrustedProxies = trusted })
	path := searchPath(t, pool)
	send := func(client string) (int, http.Header) { return searchCall(t, app, path, client) }
	for i := range 60 {
		status, header := send("203.0.113.1")
		if status != http.StatusOK || header.Get("RateLimit-Remaining") != strconv.Itoa(59-i) {
			t.Fatalf("search %d = %d, RateLimit-Remaining %q, want 200 and %d", i+1, status, header.Get("RateLimit-Remaining"), 59-i)
		}
	}
	if status, header := send("203.0.113.1"); status != http.StatusTooManyRequests || header.Get("Retry-After") == "" {
		t.Fatalf("61st search = %d, Retry-After %q, want 429", status, header.Get("Retry-After"))
	}
	if status, _ := send("203.0.113.2"); status != http.StatusOK {
		t.Fatalf("second client = %d, want 200", status)
	}
}

func TestPublicSearchLimitZeroIsOff(t *testing.T) {
	app, pool := newApp(t)
	path := searchPath(t, pool)
	for i := range 70 {
		status, header := searchCall(t, app, path, "")
		if status != http.StatusOK || header.Get("RateLimit-Limit") != "" {
			t.Fatalf("search %d = %d headers %v, want 200 with the limit off", i+1, status, header)
		}
	}
}

func TestAdminSearchAndEntrySavesAreLimitedPerUser(t *testing.T) {
	app, pool := newApp(t, func(d *httpapi.Deps) { d.AdminSearchRate = 2; d.EntrySaveRate = 3 })
	// A search without q is a 422 after the limiter, so the test needs no media store.
	for i := range 2 {
		if status, _ := request(t, app, http.MethodGet, "/api/v1/admin/search", adminToken, ""); status != http.StatusUnprocessableEntity {
			t.Fatalf("admin search %d = %d, want 422", i+1, status)
		}
	}
	if status, _ := request(t, app, http.MethodGet, "/api/v1/admin/search", adminToken, ""); status != http.StatusTooManyRequests {
		t.Fatalf("third admin search = %d, want 429", status)
	}
	// Create, update and autosave share one count; an invalid body still counts.
	id := "00000000-0000-0000-0000-000000000001"
	// Each save without a valid body or If-Match fails after the limiter counts it.
	calls := []struct {
		method, path string
		want         int
	}{
		{http.MethodPost, "/api/v1/admin/entries", http.StatusUnprocessableEntity},
		{http.MethodPut, "/api/v1/admin/entries/" + id, http.StatusPreconditionRequired},
		{http.MethodPut, "/api/v1/admin/entries/" + id + "?autosave=1", http.StatusPreconditionRequired},
	}
	for _, call := range calls {
		if status, body := request(t, app, call.method, call.path, adminToken, `{}`); status != call.want {
			t.Fatalf("%s %s before the limit = %d %s, want %d", call.method, call.path, status, body, call.want)
		}
	}
	for _, call := range calls {
		if status, _ := request(t, app, call.method, call.path, adminToken, `{}`); status != http.StatusTooManyRequests {
			t.Fatalf("%s %s past the limit = %d, want 429", call.method, call.path, status)
		}
	}
	// A changed body does not reset the count.
	if status, _ := request(t, app, http.MethodPost, "/api/v1/admin/entries", adminToken, `{"title":"other"}`); status != http.StatusTooManyRequests {
		t.Fatalf("save with another body past the limit = %d, want 429", status)
	}
	// Another user has their own count.
	second, _, err := auth.NewStore(pool).CreateToken(t.Context(), testdb.User(t, pool, "administrator"), "second", nil)
	if err != nil {
		t.Fatal(err)
	}
	if status, _ := request(t, app, http.MethodGet, "/api/v1/admin/search", second, ""); status != http.StatusUnprocessableEntity {
		t.Fatalf("second user's admin search = %d, want 422 (not limited)", status)
	}
	valid := `{"type":"post","slug":"second-user-save","lang":"en","title":"Second user"}`
	if status, body := request(t, app, http.MethodPost, "/api/v1/admin/entries", second, valid); status != http.StatusCreated {
		t.Fatalf("second user's valid save = %d %s, want 201", status, body)
	}
	for _, call := range calls[1:] {
		if status, body := request(t, app, call.method, call.path, second, `{}`); status != call.want {
			t.Fatalf("second user's %s %s = %d %s, want %d (not limited)", call.method, call.path, status, body, call.want)
		}
	}
}

// frontDoorFor puts a front door in front of the API app. trusted lists the
// proxies whose X-Forwarded-For the front door believes.
func frontDoorFor(t *testing.T, app *fiber.App, trusted ...string) *fiber.App {
	t.Helper()
	api := httptest.NewServer(adaptor.FiberApp(app))
	t.Cleanup(api.Close)
	door, err := sitecache.NewApp(sitecache.Config{
		Origin:         "http://renderer.invalid",
		APIOrigin:      api.URL,
		Cache:          sitecache.NewMemoryStore(1 << 20),
		Timeout:        5 * time.Second,
		TrustedProxies: trusted,
	})
	if err != nil {
		t.Fatalf("front door: %v", err)
	}
	return door
}

// Every request the front door forwards comes from the front door's own
// address, so the API must count the visitor the front door resolved.
func TestPublicSearchBehindTheFrontDoorCountsEachVisitor(t *testing.T) {
	apiTrusted, err := sitecache.ParseTrustedProxies([]string{"127.0.0.1/32"}) // the front door's address as the API sees it
	if err != nil {
		t.Fatal(err)
	}
	app, pool := newApp(t, func(d *httpapi.Deps) { d.PublicSearchRate = 2; d.TrustedProxies = apiTrusted })
	base := searchPath(t, pool)
	n := 0
	search := func(door *fiber.App, visitor string) int {
		t.Helper()
		n++ // a new query each time, so the front door's cache never answers
		req := httptest.NewRequest(http.MethodGet, base+"x"+strconv.Itoa(n), nil)
		if visitor != "" {
			req.Header.Set("X-Forwarded-For", visitor)
		}
		resp, err := door.Test(req, fiber.TestConfig{Timeout: 10 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}

	// app.Test connects from 0.0.0.0, which this front door trusts.
	door := frontDoorFor(t, app, "0.0.0.0/32")
	for _, visitor := range []string{"203.0.113.1", "203.0.113.2"} {
		for i := range 2 {
			if status := search(door, visitor); status != http.StatusOK {
				t.Fatalf("visitor %s search %d = %d, want 200: visitors must not share a bucket", visitor, i+1, status)
			}
		}
	}
	if status := search(door, "203.0.113.1"); status != http.StatusTooManyRequests {
		t.Fatalf("visitor 1's third search = %d, want 429", status)
	}

	// A front door that trusts no proxy ignores X-Forwarded-For from its
	// client, so a spoofed address does not buy a new bucket.
	open := frontDoorFor(t, app)
	for i := range 2 {
		if status := search(open, fmt.Sprintf("198.51.100.%d", i+1)); status != http.StatusOK {
			t.Fatalf("untrusted client search %d = %d, want 200", i+1, status)
		}
	}
	if status := search(open, "198.51.100.99"); status != http.StatusTooManyRequests {
		t.Fatalf("third search with a fresh spoofed address = %d, want 429", status)
	}
}

const testSiteKey = "test-site-key"

// defaultSite is the shipped setup: an API with TRUSTED_PROXIES empty, its
// front door and a renderer that searches the way web/src/lib/cms.ts does,
// passing on the site key the door sent it. The door trusts app.Test's address
// (0.0.0.0) so each test visitor arrives as a different client, as real
// visitors do.
func defaultSite(t *testing.T, rate int) (door *fiber.App, apiURL, base string) {
	t.Helper()
	app, pool := newApp(t, func(d *httpapi.Deps) { d.PublicSearchRate = rate; d.SiteKey = testSiteKey })
	base = searchPath(t, pool)
	api := httptest.NewServer(adaptor.FiberApp(app))
	t.Cleanup(api.Close)
	renderer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, api.URL+base+url.QueryEscape(r.URL.Query().Get("q")), nil)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if key := r.Header.Get(sitecache.SiteKeyHeader); key != "" {
			req.Header.Set(sitecache.SiteKeyHeader, key)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		_ = resp.Body.Close()
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(resp.StatusCode)
	}))
	t.Cleanup(renderer.Close)
	door, err := sitecache.NewApp(sitecache.Config{
		Origin:         renderer.URL,
		APIOrigin:      api.URL,
		Cache:          sitecache.NewMemoryStore(1 << 20),
		Timeout:        5 * time.Second,
		TrustedProxies: []string{"0.0.0.0/32"},
		SiteKey:        testSiteKey,
	})
	if err != nil {
		t.Fatalf("front door: %v", err)
	}
	return door, api.URL, base
}

// visit sends one request to the front door as visitor, with extra headers.
func visit(t *testing.T, door *fiber.App, path, visitor string, header ...string) int {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("X-Forwarded-For", visitor)
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	resp, err := door.Test(req, fiber.TestConfig{Timeout: 10 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode
}

// In the shipped setup the API sees every visitor's search from one address:
// the front door's or the renderer's. Those requests carry the site key and
// are limited per visitor at the door, so the API's per-client limit of 2
// must not put two visitors in one bucket.
func TestPublicSearchByDefaultNeverSharesABucketAcrossVisitors(t *testing.T) {
	door, _, base := defaultSite(t, 2)
	n := 0
	for _, visitor := range []string{"203.0.113.1", "203.0.113.2"} {
		for i := range 3 {
			n++ // a new query each time, so the front door's cache never answers
			if status := visit(t, door, base+"x"+strconv.Itoa(n), visitor); status != http.StatusOK {
				t.Fatalf("visitor %s search %d through the front door = %d, want 200", visitor, i+1, status)
			}
			if status := visit(t, door, "/search/?q=page"+strconv.Itoa(n), visitor); status != http.StatusOK {
				t.Fatalf("visitor %s search page %d through the renderer = %d, want 200", visitor, i+1, status)
			}
		}
	}
}

// Without the site key the API's own per-client limit applies, keyed on the
// connecting address: a forwarded address from an untrusted peer and a guessed
// site key buy no new bucket.
func TestPublicSearchByDefaultLimitsDirectCallersWithoutSpoofing(t *testing.T) {
	_, apiURL, base := defaultSite(t, 2)
	direct := func(n int, header ...string) int {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, apiURL+base+"d"+strconv.Itoa(n), nil)
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i+1 < len(header); i += 2 {
			req.Header.Set(header[i], header[i+1])
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	for i := range 2 {
		if status := direct(i, "X-Forwarded-For", "198.51.100.1"); status != http.StatusOK {
			t.Fatalf("direct search %d = %d, want 200", i+1, status)
		}
	}
	for i, header := range [][]string{
		{"X-Forwarded-For", "198.51.100.2"},
		{sitecache.SiteKeyHeader, "guessed"},
		{sitecache.SiteKeyHeader, ""},
	} {
		if status := direct(10+i, header...); status != http.StatusTooManyRequests {
			t.Fatalf("direct search past the limit with %s %q = %d, want 429", header[0], header[1], status)
		}
	}
}

// A visitor cannot pass its own site key through the front door: the door
// sends its key upstream and drops the visitor's.
func TestFrontDoorSendsOnlyItsOwnSiteKey(t *testing.T) {
	var got []string
	renderer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, strings.Join(r.Header.Values(sitecache.SiteKeyHeader), ","))
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("ok"))
	}))
	t.Cleanup(renderer.Close)
	door, err := sitecache.NewApp(sitecache.Config{
		Origin:  renderer.URL,
		Cache:   sitecache.NewMemoryStore(1 << 20),
		Timeout: 5 * time.Second,
		SiteKey: testSiteKey,
	})
	if err != nil {
		t.Fatalf("front door: %v", err)
	}
	if status := visit(t, door, "/search/?q=spoof", "203.0.113.9", sitecache.SiteKeyHeader, "visitor-key"); status != http.StatusOK {
		t.Fatalf("search page = %d, want 200", status)
	}
	if len(got) != 1 || got[0] != testSiteKey {
		t.Fatalf("renderer got site keys %q, want only the door's", got)
	}
}

// searchUntilLimited sends distinct searches as visitor until the door answers
// 429, and returns how many were allowed first.
func searchUntilLimited(t *testing.T, door *fiber.App, visitor, tag string, path func(q string) string) int {
	t.Helper()
	for i := range 200 {
		status := visit(t, door, path(tag+strconv.Itoa(i)), visitor)
		if status == http.StatusTooManyRequests {
			return i
		}
		if status != http.StatusOK {
			t.Fatalf("visitor %s search %d = %d, want 200 or 429", visitor, i+1, status)
		}
	}
	t.Fatalf("visitor %s was never limited by the door", visitor)
	return 0
}

// Visitor A runs into the door's search limit; visitor B still searches. With
// the API's own limit at 2 a shared API bucket would have refused B, so this
// fails if the site key stops reaching the API's search through the door.
func TestFrontDoorSearchLimitIsPerVisitorThroughTheRenderer(t *testing.T) {
	door, _, _ := defaultSite(t, 2)
	if n := searchUntilLimited(t, door, "203.0.113.21", "a", func(q string) string { return "/search/?q=" + q }); n < 3 {
		t.Fatalf("visitor A was limited after %d searches, want more than the API's 2", n)
	}
	if status := visit(t, door, "/search/?q=fresh", "203.0.113.22"); status != http.StatusOK {
		t.Fatalf("visitor B search page = %d, want 200", status)
	}
}

func TestFrontDoorSearchLimitIsPerVisitorThroughTheProxiedAPI(t *testing.T) {
	door, _, base := defaultSite(t, 2)
	if n := searchUntilLimited(t, door, "203.0.113.31", "a", func(q string) string { return base + q }); n < 3 {
		t.Fatalf("visitor A was limited after %d searches, want more than the API's 2", n)
	}
	if status := visit(t, door, base+"fresh", "203.0.113.32"); status != http.StatusOK {
		t.Fatalf("visitor B proxied search = %d, want 200", status)
	}
}

// Only the search page render and the proxied search carry the site key. An
// ordinary page reaches the renderer without it, even when the visitor sends one.
func TestFrontDoorSendsNoSiteKeyOnOrdinaryRenders(t *testing.T) {
	var got []string
	renderer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, strings.Join(r.Header.Values(sitecache.SiteKeyHeader), ","))
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("ok"))
	}))
	t.Cleanup(renderer.Close)
	door, err := sitecache.NewApp(sitecache.Config{
		Origin:  renderer.URL,
		Cache:   sitecache.NewMemoryStore(1 << 20),
		Timeout: 5 * time.Second,
		SiteKey: testSiteKey,
	})
	if err != nil {
		t.Fatalf("front door: %v", err)
	}
	for i, header := range [][]string{nil, {sitecache.SiteKeyHeader, "visitor-key"}} {
		if status := visit(t, door, "/about"+strconv.Itoa(i)+"/", "203.0.113.41", header...); status != http.StatusOK {
			t.Fatalf("ordinary page = %d, want 200", status)
		}
	}
	if len(got) != 2 || got[0] != "" || got[1] != "" {
		t.Fatalf("renderer got site keys %q on ordinary pages, want none", got)
	}
}

func TestAgentPreviewIsLimitedPerUser(t *testing.T) {
	var fetched atomic.Int64
	app, pool, _ := newPreviewApp(t, func(http.ResponseWriter, *http.Request) { fetched.Add(1) })
	other, _, err := auth.NewStore(pool).CreateToken(t.Context(), testdb.User(t, pool, "administrator"), "second", nil)
	if err != nil {
		t.Fatal(err)
	}
	const path = "/api/v1/admin/agents/preview?kind=llms"
	for i := range 30 {
		if status, raw := request(t, app, http.MethodGet, path, adminToken, ""); status != http.StatusOK {
			t.Fatalf("preview %d = %d %s, want 200", i+1, status, raw)
		}
	}
	if status, raw := request(t, app, http.MethodGet, path, adminToken, ""); status != http.StatusTooManyRequests {
		t.Fatalf("31st preview = %d %s, want 429", status, raw)
	}
	if got := fetched.Load(); got != 30 {
		t.Errorf("site requests = %d, want 30: a refused preview reached the site", got)
	}
	if status, raw := request(t, app, http.MethodGet, path, other, ""); status != http.StatusOK {
		t.Errorf("another administrator = %d %s, want 200", status, raw)
	}
}

func TestSeoCheckIsLimitedPerUser(t *testing.T) {
	app, pool := newApp(t)
	_, editor := shellUser(t, pool, "editor")
	const path = "/api/v1/admin/seo-check"
	for i := range 30 {
		if status, raw := request(t, app, http.MethodGet, path, editor, ""); status != http.StatusOK {
			t.Fatalf("check %d = %d %s, want 200", i+1, status, raw)
		}
	}
	// A filter or page is the same full scan, so it counts too.
	if status, raw := request(t, app, http.MethodGet, path+"?limit=1&offset=30", editor, ""); status != http.StatusTooManyRequests {
		t.Fatalf("31st check = %d %s, want 429", status, raw)
	}
	if status, raw := request(t, app, http.MethodGet, path, adminToken, ""); status != http.StatusOK {
		t.Errorf("another user = %d %s, want 200", status, raw)
	}
}
