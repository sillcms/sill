package httpapi_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/httpapi"
	"gocms/api/internal/testdb"
)

type previewBody struct {
	Data struct {
		Kind      string            `json:"kind"`
		Path      string            `json:"path"`
		Status    int               `json:"status"`
		Error     string            `json:"error"`
		Body      string            `json:"body"`
		JSONLD    []json.RawMessage `json:"json_ld"`
		Truncated bool              `json:"truncated"`
	} `json:"data"`
}

// previewSite records every path the API asks for, raw as sent.
type previewSite struct {
	mu    sync.Mutex
	paths []string
}

func (s *previewSite) seen() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.paths...)
}

func newPreviewApp(t *testing.T, handler http.HandlerFunc) (*fiber.App, *pgxpool.Pool, *previewSite) {
	t.Helper()
	rec := &previewSite{}
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.mu.Lock()
		rec.paths = append(rec.paths, r.URL.RequestURI())
		rec.mu.Unlock()
		handler(w, r)
	}))
	t.Cleanup(site.Close)
	app, pool := newApp(t, func(d *httpapi.Deps) { d.SiteURL = site.URL + "/" })
	return app, pool, rec
}

func getPreview(t *testing.T, app *fiber.App, query string) previewBody {
	t.Helper()
	status, raw := request(t, app, http.MethodGet, "/api/v1/admin/agents/preview?"+query, adminToken, "")
	if status != http.StatusOK {
		t.Fatalf("preview %s = %d %s", query, status, raw)
	}
	var body previewBody
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	return body
}

const previewPage = `<!doctype html><html><head>
<script type="application/ld+json">{"@context":"https://schema.org","@graph":[{"@type":"WebSite"},{"@type":"BlogPosting"}]}</script>
<script type="module" src="/x.js"></script>
<script type="application/ld+json">not json</script>
</head><body>hi</body></html>`

func TestAgentPreviewFetchesTheEntrysPublicFiles(t *testing.T) {
	app, pool, site := newPreviewApp(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/blog/hello/":
			_, _ = w.Write([]byte(previewPage))
		case "/blog/hello.md":
			_, _ = w.Write([]byte("# Hello\n"))
		case "/llms.txt":
			_, _ = w.Write([]byte("# Site\n\n## English\n"))
		default:
			http.NotFound(w, r)
		}
	})
	id := seoEntry(t, pool, "post", "hello", "published", `{}`, `[]`).String()
	off := seoEntry(t, pool, "post", "off", "published", `{}`, `[]`).String()
	if _, err := pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix) VALUES ('fr', 'fr') ON CONFLICT (code) DO UPDATE SET active = true`); err != nil {
		t.Fatal(err)
	}

	ld := getPreview(t, app, "kind=jsonld&entry="+id).Data
	if ld.Path != "/blog/hello/" || ld.Status != http.StatusOK || ld.Body != "" {
		t.Errorf("jsonld = %+v, want path /blog/hello/, status 200, no body", ld)
	}
	if len(ld.JSONLD) != 1 || !strings.Contains(string(ld.JSONLD[0]), `"BlogPosting"`) {
		t.Errorf("json_ld = %s, want the one valid block", ld.JSONLD)
	}

	md := getPreview(t, app, "kind=markdown&entry="+id).Data
	if md.Path != "/blog/hello.md" || md.Status != http.StatusOK || md.Body != "# Hello\n" {
		t.Errorf("markdown = %+v", md)
	}
	// A switched-off copy is the site's 404, reported as data.
	if got := getPreview(t, app, "kind=markdown&entry="+off).Data; got.Status != http.StatusNotFound || got.Error != "" {
		t.Errorf("switched-off markdown = %+v, want status 404 and no error", got)
	}

	for _, lang := range []string{"", "en", "fr"} {
		got := getPreview(t, app, "kind=llms&lang="+lang).Data
		if got.Path != "/llms.txt" || got.Status != http.StatusOK || !strings.HasPrefix(got.Body, "# Site") {
			t.Errorf("llms lang=%q = %+v", lang, got)
		}
	}
	for _, p := range site.seen() {
		if p != "/blog/hello/" && p != "/blog/hello.md" && p != "/blog/off.md" && p != "/llms.txt" {
			t.Errorf("site was asked for %q", p)
		}
	}
}

func TestAgentPreviewRefusals(t *testing.T) {
	app, pool, site := newPreviewApp(t, func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("ok")) })
	published := seoEntry(t, pool, "post", "live", "published", `{}`, `[]`).String()
	draft := seoEntry(t, pool, "post", "draft", "draft", `{}`, `[]`).String()
	scheduled := seoEntry(t, pool, "post", "later", "scheduled", `{}`, `[]`).String()
	if _, err := pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix, active) VALUES ('zu', 'zu', false) ON CONFLICT (code) DO UPDATE SET active = false`); err != nil {
		t.Fatal(err)
	}
	inactive := seoEntryIn(t, pool, "zu", "post", "zulu", nil, "published", `{}`, `[]`).String()
	pageless := seoEntry(t, pool, "retired-type", "ada", "published", `{}`, `[]`).String()

	editor := tokenForRole(t, pool, "editor")
	if status, body := request(t, app, http.MethodGet, "/api/v1/admin/agents/preview?kind=jsonld&entry="+published, editor, ""); status != http.StatusForbidden {
		t.Errorf("editor = %d %s, want 403", status, body)
	}

	cases := []struct {
		name, query string
		want        int
	}{
		{"bad kind", "kind=html&entry=" + published, http.StatusBadRequest},
		{"no kind", "entry=" + published, http.StatusBadRequest},
		{"unknown entry", "kind=jsonld&entry=00000000-0000-0000-0000-000000000001", http.StatusNotFound},
		{"draft entry", "kind=jsonld&entry=" + draft, http.StatusUnprocessableEntity},
		{"scheduled entry", "kind=markdown&entry=" + scheduled, http.StatusUnprocessableEntity},
		{"entry in an inactive language", "kind=jsonld&entry=" + inactive, http.StatusUnprocessableEntity},
		{"entry of a type without pages", "kind=jsonld&entry=" + pageless, http.StatusUnprocessableEntity},
		{"unknown language", "kind=llms&lang=nope", http.StatusNotFound},
		{"inactive language", "kind=llms&lang=zu", http.StatusNotFound},
		{"language naming a path", "kind=llms&lang=../admin", http.StatusNotFound},
		{"entry naming a host", "kind=jsonld&entry=//evil.example/x", http.StatusBadRequest},
		{"entry naming a path", "kind=markdown&entry=/admin/secret", http.StatusBadRequest},
		{"url parameter", "kind=jsonld&entry=" + published + "&url=http://evil.example/", http.StatusBadRequest},
		{"path parameter", "kind=llms&path=/admin", http.StatusBadRequest},
		{"lang with an entry kind", "kind=jsonld&entry=" + published + "&lang=en", http.StatusBadRequest},
		{"entry with llms", "kind=llms&entry=" + published, http.StatusBadRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if status, body := request(t, app, http.MethodGet, "/api/v1/admin/agents/preview?"+tc.query, adminToken, ""); status != tc.want {
				t.Errorf("%s = %d %s, want %d", tc.query, status, body, tc.want)
			}
		})
	}
	if seen := site.seen(); len(seen) != 0 {
		t.Errorf("refused requests reached the site: %v", seen)
	}
}

func TestAgentPreviewRefusesWithoutSiteURL(t *testing.T) {
	app, pool := newApp(t, func(d *httpapi.Deps) { d.SiteURL = "" })
	id := seoEntry(t, pool, "post", "hello", "published", `{}`, `[]`).String()
	if status, body := request(t, app, http.MethodGet, "/api/v1/admin/agents/preview?kind=jsonld&entry="+id, adminToken, ""); status != http.StatusConflict {
		t.Errorf("no SITE_URL = %d %s, want 409", status, body)
	}
}

// Slugs are held to [a-z0-9-] by the database, but a language prefix is free
// text: one holding "//", "@", "?" or "#" stays part of the path on SITE_URL's
// host. TestPreviewURLKeepsTheSiteHost covers the same for crafted slugs.
func TestAgentPreviewStaysOnTheSiteHost(t *testing.T) {
	app, pool, site := newPreviewApp(t, func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("ok")) })
	cases := []struct{ code, prefix, want string }{
		{"xa", "@evil.example", "/@evil.example/blog/a/"},
		{"xb", "//evil.example", "///evil.example/blog/a/"},
		{"xc", "evil.example?u=http://evil.example#f", "/evil.example%3Fu=http://evil.example%23f/blog/a/"},
	}
	t.Cleanup(func() { testdb.RemoveLanguages(t, pool, "xa", "xb", "xc") })
	for _, tc := range cases {
		if _, err := pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix) VALUES ($1, $2)`, tc.code, tc.prefix); err != nil {
			t.Fatal(err)
		}
		id := seoEntryIn(t, pool, tc.code, "post", "a", nil, "published", `{}`, `[]`).String()
		got := getPreview(t, app, "kind=jsonld&entry="+id).Data
		if got.Status != http.StatusOK {
			t.Errorf("prefix %q = %+v, want the site's 200", tc.prefix, got)
		}
		seen := site.seen()
		if len(seen) == 0 || seen[len(seen)-1] != tc.want {
			t.Errorf("prefix %q requested %v, want %q last", tc.prefix, seen, tc.want)
		}
	}
}

func TestAgentPreviewCapsTheBody(t *testing.T) {
	const limit = 256 << 10
	app, pool, _ := newPreviewApp(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("a", limit+100)))
	})
	id := seoEntry(t, pool, "post", "big", "published", `{}`, `[]`).String()
	got := getPreview(t, app, "kind=markdown&entry="+id).Data
	if !got.Truncated || len(got.Body) != limit {
		t.Errorf("truncated = %v, body %d bytes; want true and %d", got.Truncated, len(got.Body), limit)
	}
	app2, pool2, _ := newPreviewApp(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("a", limit)))
	})
	id2 := seoEntry(t, pool2, "post", "fits", "published", `{}`, `[]`).String()
	if got := getPreview(t, app2, "kind=markdown&entry="+id2).Data; got.Truncated || len(got.Body) != limit {
		t.Errorf("exactly %d bytes: truncated = %v, body %d", limit, got.Truncated, len(got.Body))
	}
}

// The site is asked for exactly the escaped base path of SITE_URL, and a
// language prefix of ".." is refused before any request leaves.
func TestAgentPreviewSendsTheEscapedBasePathAndRefusesDotSegments(t *testing.T) {
	rec := &previewSite{}
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.mu.Lock()
		rec.paths = append(rec.paths, r.RequestURI)
		rec.mu.Unlock()
		_, _ = w.Write([]byte("ok"))
	}))
	t.Cleanup(site.Close)
	app, pool := newApp(t, func(d *httpapi.Deps) { d.SiteURL = site.URL + "/a%2Fb/" })
	t.Cleanup(func() { testdb.RemoveLanguages(t, pool, "xd") })

	id := seoEntry(t, pool, "post", "hello", "published", `{}`, `[]`).String()
	if got := getPreview(t, app, "kind=markdown&entry="+id).Data; got.Status != http.StatusOK {
		t.Errorf("preview = %+v, want 200", got)
	}
	if seen := rec.seen(); len(seen) != 1 || seen[0] != "/a%2Fb/blog/hello.md" {
		t.Errorf("site was asked for %v, want [/a%%2Fb/blog/hello.md]", seen)
	}

	if _, err := pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix) VALUES ('xd', '..')`); err != nil {
		t.Fatal(err)
	}
	dotted := seoEntryIn(t, pool, "xd", "post", "a", nil, "published", `{}`, `[]`).String()
	if status, body := request(t, app, http.MethodGet, "/api/v1/admin/agents/preview?kind=jsonld&entry="+dotted, adminToken, ""); status != http.StatusUnprocessableEntity {
		t.Errorf("prefix .. = %d %s, want 422", status, body)
	}
	if seen := rec.seen(); len(seen) != 1 {
		t.Errorf("a dot-segment path reached the site: %v", seen)
	}
}
