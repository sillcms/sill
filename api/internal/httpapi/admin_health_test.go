package httpapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/health"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/settings"
	"gocms/api/internal/testdb"
)

func healthApp(t *testing.T, static bool, cachePing health.Check) (*fiber.App, *pgxpool.Pool) {
	t.Helper()
	return newApp(t, func(d *httpapi.Deps) {
		s := settings.NewStore(d.Pool, &testdb.Notifier{})
		if static {
			s.StaticBuilds = true
			s.DefaultRenderMode = settings.RenderStatic
		}
		d.Settings = s
		d.CachePing = cachePing
		d.SiteURL = "https://example.com/"
	})
}

func healthChecks(t *testing.T, app *fiber.App) (map[string]health.Result, string) {
	t.Helper()
	status, raw := request(t, app, http.MethodGet, "/api/v1/admin/health", adminToken, "")
	if status != http.StatusOK {
		t.Fatalf("GET /health = %d %s", status, raw)
	}
	var body struct {
		Data struct {
			Checks []health.Result `json:"checks"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatal(err)
	}
	out := map[string]health.Result{}
	for _, c := range body.Data.Checks {
		out[c.Key] = c
	}
	if len(out) != 4 {
		t.Fatalf("checks = %s, want database, cache, jobs and sitemap", raw)
	}
	return out, string(raw)
}

func TestAdminHealthAllOK(t *testing.T) {
	app, _ := healthApp(t, true, func(context.Context) error { return nil })
	checks, raw := healthChecks(t, app)
	for _, key := range []string{"database", "cache", "jobs", "sitemap"} {
		if checks[key].Status != health.StatusOK {
			t.Errorf("%s = %+v, want ok (%s)", key, checks[key], raw)
		}
	}
}

func TestAdminHealthCacheUnreachableHidesTheError(t *testing.T) {
	app, _ := healthApp(t, false, func(context.Context) error {
		return errors.New("dial tcp 10.1.2.3:6380: connect: connection refused")
	})
	checks, raw := healthChecks(t, app)
	if got := checks["cache"]; got.Status != health.StatusProblem || got.Message != "Cache server unreachable" {
		t.Fatalf("cache = %+v, want problem: Cache server unreachable", got)
	}
	// Only the text fields: a checked_at timestamp's nanoseconds can contain "6380".
	var text strings.Builder
	for _, c := range checks {
		text.WriteString(c.Key + " " + c.Status + " " + c.Message + "\n")
	}
	for _, leak := range []string{"10.1.2.3", "6380", "dial", "refused"} {
		if strings.Contains(text.String(), leak) {
			t.Fatalf("response %s carries %q from the error", raw, leak)
		}
	}
}

func TestAdminHealthInMemoryCacheIsOK(t *testing.T) {
	app, _ := healthApp(t, false, nil)
	checks, _ := healthChecks(t, app)
	if got := checks["cache"]; got.Status != health.StatusOK || got.Message != "In-memory cache" {
		t.Fatalf("cache = %+v, want ok: In-memory cache", got)
	}
}

func TestAdminHealthCacheOff(t *testing.T) {
	app, _ := newApp(t, func(d *httpapi.Deps) {
		d.Settings = settings.NewStore(d.Pool, &testdb.Notifier{})
		d.CacheOff = true
	})
	checks, _ := healthChecks(t, app)
	if got := checks["cache"]; got.Status != health.StatusOK || got.Message != "Cache disabled" {
		t.Fatalf("cache = %+v, want ok: Cache disabled", got)
	}
}

func TestAdminHealthJobs(t *testing.T) {
	cases := []struct {
		name, insert, want string
	}{
		{"discarded an hour ago", `INSERT INTO river_job (kind, args, state, max_attempts, attempt, attempted_at, finalized_at)
			VALUES ('health_test', '{}', 'discarded', 1, 1, now() - interval '1 hour', now() - interval '1 hour')`, health.StatusProblem},
		{"discarded two days ago", `INSERT INTO river_job (kind, args, state, max_attempts, attempt, attempted_at, finalized_at)
			VALUES ('health_test', '{}', 'discarded', 1, 1, now() - interval '2 days', now() - interval '2 days')`, health.StatusOK},
		{"waiting 11 minutes", `INSERT INTO river_job (kind, args, state, max_attempts, scheduled_at)
			VALUES ('health_test', '{}', 'available', 1, now() - interval '11 minutes')`, health.StatusWarning},
		{"waiting 1 minute", `INSERT INTO river_job (kind, args, state, max_attempts, scheduled_at)
			VALUES ('health_test', '{}', 'available', 1, now() - interval '1 minute')`, health.StatusOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app, pool := healthApp(t, false, nil)
			if _, err := pool.Exec(t.Context(), tc.insert); err != nil {
				t.Fatal(err)
			}
			checks, _ := healthChecks(t, app)
			if got := checks["jobs"].Status; got != tc.want {
				t.Fatalf("jobs = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestAdminHealthSitemap(t *testing.T) {
	cases := []struct {
		name   string
		static bool
		setup  []string
		want   string
	}{
		{"static, a change waiting 40 minutes", true, []string{
			`INSERT INTO deploys (status, started_at, finished_at) VALUES ('succeeded', now() - interval '2 hours', now() - interval '2 hours')`,
			`INSERT INTO pending_publish_tags (tag, changed_at, pending_since) VALUES ('site', now() - interval '40 minutes', now() - interval '40 minutes')`,
		}, health.StatusWarning},
		// Two writes to one tag 20 minutes apart: the first, 31 minutes old,
		// still dates the change although changed_at moved to the second.
		{"static, a tag rewritten after its first change", true, []string{
			`INSERT INTO pending_publish_tags (tag, changed_at, pending_since) VALUES ('site', now() - interval '11 minutes', now() - interval '31 minutes')`,
		}, health.StatusWarning},
		// A manual deploy failing long ago with no content waiting is not
		// unpublished content.
		{"static, a failed manual deploy and nothing waiting", true, []string{
			`INSERT INTO deploys (status, started_at, finished_at) VALUES ('succeeded', now() - interval '2 hours', now() - interval '2 hours')`,
			`INSERT INTO deploys (status, started_at, finished_at) VALUES ('failed', now() - interval '40 minutes', now() - interval '39 minutes')`,
		}, health.StatusOK},
		{"static, a change waiting 5 minutes", true, []string{
			`INSERT INTO deploys (status, started_at, finished_at) VALUES ('failed', now() - interval '5 minutes', now() - interval '4 minutes')`,
			`INSERT INTO pending_publish_tags (tag, changed_at, pending_since) VALUES ('site', now() - interval '5 minutes', now() - interval '5 minutes')`,
		}, health.StatusOK},
		{"static, an old failure followed by a success", true, []string{
			`INSERT INTO deploys (status, started_at, finished_at) VALUES ('failed', now() - interval '2 hours', now() - interval '2 hours')`,
			`INSERT INTO deploys (status, started_at, finished_at) VALUES ('succeeded', now() - interval '1 hour', now() - interval '1 hour')`,
		}, health.StatusOK},
		{"server mode ignores waiting changes", false, []string{
			`INSERT INTO pending_publish_tags (tag, changed_at, pending_since) VALUES ('site', now() - interval '40 minutes', now() - interval '40 minutes')`,
		}, health.StatusOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app, pool := healthApp(t, tc.static, nil)
			for _, q := range tc.setup {
				if _, err := pool.Exec(t.Context(), q); err != nil {
					t.Fatal(err)
				}
			}
			checks, _ := healthChecks(t, app)
			if got := checks["sitemap"].Status; got != tc.want {
				t.Fatalf("sitemap = %q, want %q", got, tc.want)
			}
		})
	}
}

func insertPost(t *testing.T, pool *pgxpool.Pool, lang, status string, publishedAgo time.Duration) uuid.UUID {
	t.Helper()
	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO entries (id, type, slug, lang, translation_group, status, title, published_at)
		VALUES ($1, 'post', $2, $3, $4, $5, 'Post', now() - make_interval(secs => $6))`,
		id, "post-"+id.String()[:8], lang, uuid.New(), status, publishedAgo.Seconds()); err != nil {
		t.Fatal(err)
	}
	return id
}

func addHebrew(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix, direction) VALUES ('he', 'he', 'rtl')
		ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatal(err)
	}
}

func TestAdminSitemapStatus(t *testing.T) {
	app, pool := healthApp(t, true, nil)
	addHebrew(t, pool)
	var tagged uuid.UUID
	for range 3 {
		tagged = insertPost(t, pool, "en", "published", time.Hour)
	}
	insertPost(t, pool, "he", "published", time.Hour)
	insertPost(t, pool, "en", "draft", time.Hour)
	// One archive with a published entry is listed; the empty one is not.
	for _, slug := range []string{"news", "empty"} {
		termID := uuid.New()
		if _, err := pool.Exec(t.Context(), `INSERT INTO terms (id, taxonomy, lang, slug, name, translation_group)
			VALUES ($1, 'tag', 'en', $2, $2, $3)`, termID, slug, uuid.New()); err != nil {
			t.Fatal(err)
		}
		if slug == "news" {
			if _, err := pool.Exec(t.Context(), `INSERT INTO entry_terms (entry_id, term_id) VALUES ($1, $2)`, tagged, termID); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO deploys (status, started_at, finished_at, static_build)
		VALUES ('succeeded', now() - interval '1 hour', now() - interval '1 hour', true)`); err != nil {
		t.Fatal(err)
	}
	// A newer server-mode deploy built no sitemap.
	if _, err := pool.Exec(t.Context(), `INSERT INTO deploys (status, started_at, finished_at)
		VALUES ('succeeded', now() - interval '1 minute', now())`); err != nil {
		t.Fatal(err)
	}
	var langs int64
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM languages WHERE active`).Scan(&langs); err != nil {
		t.Fatal(err)
	}

	status, raw := request(t, app, http.MethodGet, "/api/v1/admin/sitemap", adminToken, "")
	if status != http.StatusOK {
		t.Fatalf("GET /sitemap = %d %s", status, raw)
	}
	var body struct {
		Data struct {
			URL         string     `json:"url"`
			PageCount   int64      `json:"page_count"`
			LastBuiltAt *time.Time `json:"last_built_at"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatal(err)
	}
	if body.Data.URL != "https://example.com/sitemap-index.xml" {
		t.Errorf("url = %q", body.Data.URL)
	}
	// 4 entries, a blog index per language and the one listed archive.
	if want := 4 + langs + 1; body.Data.PageCount != want {
		t.Errorf("page_count = %d, want %d", body.Data.PageCount, want)
	}
	if body.Data.LastBuiltAt == nil || time.Since(*body.Data.LastBuiltAt) < 50*time.Minute {
		t.Errorf("last_built_at = %v, want the deploy an hour ago", body.Data.LastBuiltAt)
	}
}

func sitemapPageCount(t *testing.T, app *fiber.App) int64 {
	t.Helper()
	status, raw := request(t, app, http.MethodGet, "/api/v1/admin/sitemap", adminToken, "")
	if status != http.StatusOK {
		t.Fatalf("GET /sitemap = %d %s", status, raw)
	}
	var body struct {
		Data struct {
			PageCount int64 `json:"page_count"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatal(err)
	}
	return body.Data.PageCount
}

// The count leaves out what web/src/lib/sitemap.ts leaves out: noindex
// entries and archives, by their own robots value or their type's default,
// and everything in an inactive language.
func TestAdminSitemapCountSkipsNoindexAndInactiveLanguages(t *testing.T) {
	app, pool := healthApp(t, false, nil)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(t.Context(), q, args...); err != nil {
			t.Fatal(err)
		}
	}
	addHebrew(t, pool)
	// A language no other test uses, so it stays inactive.
	exec(`INSERT INTO languages (code, url_prefix, active) VALUES ('zu', 'zu', false) ON CONFLICT (code) DO UPDATE SET active = false`)
	listed := insertPost(t, pool, "en", "published", time.Hour)
	ownNoindex := insertPost(t, pool, "en", "published", time.Hour)
	exec(`UPDATE entries SET seo = '{"robots": "NoIndex, follow"}' WHERE id = $1`, ownNoindex)
	insertPost(t, pool, "zu", "published", time.Hour)
	page := uuid.New()
	exec(`INSERT INTO entries (id, type, slug, lang, translation_group, status, title, published_at)
		VALUES ($1, 'page', 'about', 'en', $2, 'published', 'About', now())`, page, uuid.New())
	indexedPage := uuid.New()
	exec(`INSERT INTO entries (id, type, slug, lang, translation_group, status, title, published_at, seo)
		VALUES ($1, 'page', 'contact', 'en', $2, 'published', 'Contact', now(), '{"robots": "index"}')`, indexedPage, uuid.New())
	inactivePost := insertPost(t, pool, "zu", "published", time.Hour)
	// Robots values JavaScript's trim() empties (vertical tab, no-break space)
	// are unset, so the noindex page default applies.
	for i, robots := range []string{`"\u000b"`, `"\u00a0 \ufeff"`} {
		exec(`INSERT INTO entries (id, type, slug, lang, translation_group, status, title, published_at, seo)
			VALUES ($1, 'page', $2, 'en', $3, 'published', 'Blank robots', now(), jsonb_build_object('robots', $4::jsonb))`,
			uuid.New(), "blank-robots-"+strconv.Itoa(i), uuid.New(), robots)
	}
	term := func(taxonomy, lang, slug, seo string, entry uuid.UUID) {
		id := uuid.New()
		exec(`INSERT INTO terms (id, taxonomy, lang, slug, name, translation_group, seo)
			VALUES ($1, $2, $3, $4, $4, $5, $6)`, id, taxonomy, lang, slug, uuid.New(), seo)
		exec(`INSERT INTO entry_terms (entry_id, term_id) VALUES ($1, $2)`, entry, id)
	}
	term("tag", "en", "listed", `{}`, listed)
	term("tag", "en", "hidden", `{"robots": "noindex"}`, listed)
	term("category", "en", "by-default", `{}`, listed)
	term("category", "en", "own-robots", `{"robots": "index, follow"}`, listed)
	term("tag", "zu", "inactive", `{}`, inactivePost)
	// Page and category archives default to noindex; an own robots value wins.
	exec(`INSERT INTO site_settings (id, seo_page_noindex, seo_category_noindex) VALUES (true, true, true)
		ON CONFLICT (id) DO UPDATE SET seo_page_noindex = true, seo_category_noindex = true`)

	var active int64
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM languages WHERE active`).Scan(&active); err != nil {
		t.Fatal(err)
	}
	// Blog indexes, the listed post and contact page, and the listed tag and
	// own-robots category.
	if got, want := sitemapPageCount(t, app), active+2+2; got != want {
		t.Fatalf("page_count = %d, want %d", got, want)
	}
}

func TestAdminSitemapCountIsCached(t *testing.T) {
	app, pool := healthApp(t, false, nil)
	first := sitemapPageCount(t, app)
	insertPost(t, pool, "en", "published", time.Hour)
	if got := sitemapPageCount(t, app); got != first {
		t.Fatalf("page_count = %d right after %d, want the cached count", got, first)
	}
}

func TestAdminSitemapServerModeHasNoBuildTime(t *testing.T) {
	app, _ := healthApp(t, false, nil)
	status, raw := request(t, app, http.MethodGet, "/api/v1/admin/sitemap", adminToken, "")
	if status != http.StatusOK || !strings.Contains(string(raw), `"last_built_at":null`) {
		t.Fatalf("GET /sitemap = %d %s, want last_built_at null", status, raw)
	}
}

func TestAdminMetricsSummary(t *testing.T) {
	app, pool := healthApp(t, false, nil)
	addHebrew(t, pool)
	day := 24 * time.Hour
	insertPost(t, pool, "en", "published", day)
	insertPost(t, pool, "en", "published", 6*day)
	insertPost(t, pool, "en", "published", 8*day)
	// Outside both periods, or not published: not counted.
	insertPost(t, pool, "en", "published", 15*day)
	insertPost(t, pool, "en", "draft", day)
	insertPost(t, pool, "en", "published", -day)
	// An inactive language is not listed, and its posts are not in the total.
	if _, err := pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix, active) VALUES ('zu', 'zu', false)
		ON CONFLICT (code) DO UPDATE SET active = false`); err != nil {
		t.Fatal(err)
	}
	insertPost(t, pool, "zu", "published", day)

	status, raw := request(t, app, http.MethodGet, "/api/v1/admin/metrics/summary?days=7", adminToken, "")
	if status != http.StatusOK {
		t.Fatalf("GET /metrics/summary = %d %s", status, raw)
	}
	type period struct{ Current, Previous int64 }
	var body struct {
		Data struct {
			Days      int    `json:"days"`
			Total     period `json:"total"`
			Languages []struct {
				Lang string `json:"lang"`
				period
			} `json:"languages"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatal(err)
	}
	if body.Data.Days != 7 || body.Data.Total != (period{2, 1}) {
		t.Fatalf("summary = %s, want days 7, total current 2 previous 1", raw)
	}
	got := map[string]period{}
	for _, l := range body.Data.Languages {
		got[l.Lang] = l.period
	}
	if got["en"] != (period{2, 1}) {
		t.Errorf("en = %+v, want current 2 previous 1", got["en"])
	}
	if he, ok := got["he"]; !ok || he != (period{}) {
		t.Errorf("he = %+v (listed %v), want zeros", he, ok)
	}
	if zu, ok := got["zu"]; ok {
		t.Errorf("inactive zu listed as %+v", zu)
	}

	for _, q := range []string{"0", "91", "seven"} {
		if status, raw := request(t, app, http.MethodGet, "/api/v1/admin/metrics/summary?days="+q, adminToken, ""); status != http.StatusUnprocessableEntity {
			t.Errorf("days=%s = %d %s, want 422", q, status, raw)
		}
	}
}

func TestAdminHealthRoutesNeedEntriesRead(t *testing.T) {
	app, pool := healthApp(t, false, nil)
	token, _, err := auth.NewStore(pool).IssueToken(t.Context(), testdb.User(t, pool, "administrator"), auth.Credential{},
		auth.NewToken{Name: "redirects", Scopes: []string{string(auth.CapRedirectsManage)}})
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/v1/admin/health", "/api/v1/admin/sitemap", "/api/v1/admin/metrics/summary?days=7"} {
		if status, raw := request(t, app, http.MethodGet, path, token, ""); status != http.StatusForbidden {
			t.Errorf("GET %s = %d %s, want 403", path, status, raw)
		}
	}
}
