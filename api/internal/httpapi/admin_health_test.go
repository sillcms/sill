package httpapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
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
	for _, leak := range []string{"10.1.2.3", "6380", "dial", "refused"} {
		if strings.Contains(raw, leak) {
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
			`INSERT INTO pending_publish_tags (tag, changed_at) VALUES ('site', now() - interval '40 minutes')`,
		}, health.StatusWarning},
		// A failed deploy puts its tags back with a fresh changed_at; the
		// first failure since the last success still dates the change.
		{"static, deploys failing for 40 minutes", true, []string{
			`INSERT INTO deploys (status, started_at, finished_at) VALUES ('succeeded', now() - interval '2 hours', now() - interval '2 hours')`,
			`INSERT INTO deploys (status, started_at, finished_at) VALUES ('failed', now() - interval '40 minutes', now() - interval '39 minutes')`,
			`INSERT INTO deploys (status, started_at, finished_at) VALUES ('failed', now() - interval '1 minute', now())`,
			`INSERT INTO pending_publish_tags (tag, changed_at) VALUES ('site', now())`,
		}, health.StatusWarning},
		{"static, a change waiting 5 minutes", true, []string{
			`INSERT INTO deploys (status, started_at, finished_at) VALUES ('failed', now() - interval '5 minutes', now() - interval '4 minutes')`,
			`INSERT INTO pending_publish_tags (tag, changed_at) VALUES ('site', now() - interval '5 minutes')`,
		}, health.StatusOK},
		{"static, an old failure followed by a success", true, []string{
			`INSERT INTO deploys (status, started_at, finished_at) VALUES ('failed', now() - interval '2 hours', now() - interval '2 hours')`,
			`INSERT INTO deploys (status, started_at, finished_at) VALUES ('succeeded', now() - interval '1 hour', now() - interval '1 hour')`,
		}, health.StatusOK},
		{"server mode ignores waiting changes", false, []string{
			`INSERT INTO pending_publish_tags (tag, changed_at) VALUES ('site', now() - interval '40 minutes')`,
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
	if _, err := pool.Exec(t.Context(), `INSERT INTO deploys (status, started_at, finished_at)
		VALUES ('succeeded', now() - interval '1 hour', now() - interval '1 hour')`); err != nil {
		t.Fatal(err)
	}
	var langs int64
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM languages`).Scan(&langs); err != nil {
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
