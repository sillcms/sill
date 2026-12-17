package httpapi_test

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/analytics"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/logging"
)

const (
	reportKey      = "report-key-sentinel-77"
	providerSecret = "provider-body-sentinel-91"
)

var reportNow = time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)

// fakePlausible answers the Stats API v2 query with known numbers: visitors
// 10 and page views 20 on each of the last 7 days (Dec 11 to 17), visitors 5
// and page views 8 on the 7 before (Dec 4 to 10), and 150 pages ranked by
// views. status overrides the answer; hits counts every request.
type fakePlausible struct {
	mu     sync.Mutex
	hits   int
	status int
	auth   string
	site   string
}

func (f *fakePlausible) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.hits++
	status := f.status
	f.auth = r.Header.Get("Authorization")
	f.mu.Unlock()
	if status != 0 {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, providerSecret)
		return
	}
	var q struct {
		SiteID     string              `json:"site_id"`
		DateRange  [2]string           `json:"date_range"`
		Dimensions []string            `json:"dimensions"`
		Pagination struct{ Limit int } `json:"pagination"`
	}
	if err := json.NewDecoder(r.Body).Decode(&q); err != nil || r.URL.Path != "/api/v2/query" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	f.site = q.SiteID
	f.mu.Unlock()
	type row struct {
		Dimensions []string `json:"dimensions"`
		Metrics    []int    `json:"metrics"`
	}
	var results []row
	if q.Dimensions[0] == "time:day" {
		from, _ := time.Parse(time.DateOnly, q.DateRange[0])
		to, _ := time.Parse(time.DateOnly, q.DateRange[1])
		for d := from; !d.After(to); d = d.AddDate(0, 0, 1) {
			if d.Before(time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)) {
				results = append(results, row{[]string{d.Format(time.DateOnly)}, []int{5, 8}})
			} else {
				results = append(results, row{[]string{d.Format(time.DateOnly)}, []int{10, 20}})
			}
		}
	} else {
		for i := range min(150, q.Pagination.Limit) {
			results = append(results, row{[]string{fmt.Sprintf("/page-%03d", i)}, []int{1000 - i}})
		}
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"results": results})
}

type reportEnv struct {
	app    *fiber.App
	pool   *pgxpool.Pool
	fake   *fakePlausible
	worker *analytics.SyncWorker
	logs   *lockedBuffer
}

func newReportEnv(t *testing.T, key string) reportEnv {
	t.Helper()
	fake := &fakePlausible{}
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	logs := &lockedBuffer{}
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })

	var store *analytics.Store
	app, pool := newApp(t, func(d *httpapi.Deps) {
		store = analytics.NewStore(d.Pool).WithClock(func() time.Time { return reportNow })
		d.Analytics = store
		d.AnalyticsAPIKeySet = key != ""
	})
	return reportEnv{app: app, pool: pool, fake: fake, logs: logs,
		worker: analytics.NewSyncWorker(store, analytics.NewClient(srv.URL, logging.Secret(key)))}
}

func (e reportEnv) connect(t *testing.T) {
	t.Helper()
	status, raw := request(t, e.app, http.MethodPut, "/api/v1/admin/integrations/analytics", adminToken,
		`{"provider":"plausible","site_id":"example.com","show_home_card":true}`)
	if status != http.StatusOK {
		t.Fatalf("connect = %d %s", status, raw)
	}
}

func (e reportEnv) sync(t *testing.T) {
	t.Helper()
	if err := e.worker.Work(t.Context(), nil); err != nil {
		t.Fatalf("sync: %v", err)
	}
}

func (e reportEnv) hits() int {
	e.fake.mu.Lock()
	defer e.fake.mu.Unlock()
	return e.fake.hits
}

type summaryBody struct {
	Current, Previous struct {
		From, To            string
		Visitors, Pageviews int
	}
	Change struct {
		Visitors, Pageviews int
		VisitorsPercent     *float64 `json:"visitors_percent"`
		PageviewsPercent    *float64 `json:"pageviews_percent"`
	}
	SyncedAt *time.Time `json:"synced_at"`
}

// Check 1 and 3: the sync stores the provider's numbers, the routes serve
// them, and reading them never calls the provider.
func TestAnalyticsReportsServedFromStoredSync(t *testing.T) {
	e := newReportEnv(t, reportKey)
	e.connect(t)
	e.sync(t)
	if e.fake.auth != "Bearer "+reportKey || e.fake.site != "example.com" {
		t.Fatalf("provider saw auth %q site %q", e.fake.auth, e.fake.site)
	}
	afterSync := e.hits()

	for range 10 {
		status, raw := request(t, e.app, http.MethodGet, "/api/v1/admin/analytics/summary", adminToken, "")
		if status != http.StatusOK {
			t.Fatalf("summary = %d %s", status, raw)
		}
		s := dataOf[summaryBody](t, raw)
		if s.Current.Visitors != 70 || s.Current.Pageviews != 140 || s.Previous.Visitors != 35 || s.Previous.Pageviews != 56 {
			t.Fatalf("summary = %+v, want 70/140 against 35/56", s)
		}
		if s.Current.From != "2026-12-11" || s.Current.To != "2026-12-17" || s.Previous.From != "2026-12-04" || s.Previous.To != "2026-12-10" {
			t.Fatalf("periods = %+v %+v", s.Current, s.Previous)
		}
		if s.Change.Visitors != 35 || s.Change.Pageviews != 84 || s.Change.VisitorsPercent == nil || *s.Change.VisitorsPercent != 100 || *s.Change.PageviewsPercent != 150 {
			t.Fatalf("change = %+v, want +35/+84, 100%%/150%%", s.Change)
		}
		if s.SyncedAt == nil {
			t.Fatal("synced_at is null after a sync")
		}
	}
	status, raw := request(t, e.app, http.MethodGet, "/api/v1/admin/analytics/top-pages?limit=3", adminToken, "")
	if status != http.StatusOK {
		t.Fatalf("top-pages = %d %s", status, raw)
	}
	pages := dataOf[[]analytics.TopPage](t, raw)
	if len(pages) != 3 || pages[0] != (analytics.TopPage{Path: "/page-000", Views: 1000}) || pages[2] != (analytics.TopPage{Path: "/page-002", Views: 998}) {
		t.Fatalf("top pages = %+v, want the fake's first three in order", pages)
	}
	if got := e.hits(); got != afterSync {
		t.Fatalf("provider got %d requests while reports were read, want 0", got-afterSync)
	}

	// A second sync gives the same rows.
	e.sync(t)
	_, raw = request(t, e.app, http.MethodGet, "/api/v1/admin/analytics/summary", adminToken, "")
	if s := dataOf[summaryBody](t, raw); s.Current.Visitors != 70 || s.Previous.Pageviews != 56 {
		t.Fatalf("summary after rerun = %+v", s)
	}
	var days, tops int
	if err := e.pool.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM analytics_daily), (SELECT count(*) FROM analytics_top_pages)`).Scan(&days, &tops); err != nil {
		t.Fatal(err)
	}
	if days != 14 || tops != 100 {
		t.Fatalf("stored %d days and %d pages after two syncs, want 14 and 100", days, tops)
	}
}

// Check 2: limit is clamped to 100 and defaults to 50.
func TestAnalyticsTopPagesLimitClamped(t *testing.T) {
	e := newReportEnv(t, reportKey)
	e.connect(t)
	e.sync(t)
	for path, want := range map[string]int{
		"/api/v1/admin/analytics/top-pages?limit=500": 100,
		"/api/v1/admin/analytics/top-pages":           50,
		"/api/v1/admin/analytics/top-pages?limit=7":   7,
	} {
		status, raw := request(t, e.app, http.MethodGet, path, adminToken, "")
		if got := len(dataOf[[]analytics.TopPage](t, raw)); status != http.StatusOK || got != want {
			t.Fatalf("GET %s = %d with %d rows, want %d", path, status, got, want)
		}
	}
}

// Check 4: a provider failure marks the connection and leaks nothing.
func TestAnalyticsProviderFailureSetsAttention(t *testing.T) {
	e := newReportEnv(t, reportKey)
	e.connect(t)
	e.sync(t)
	e.fake.mu.Lock()
	e.fake.status = http.StatusUnauthorized
	e.fake.mu.Unlock()
	e.sync(t)

	var status, summary string
	if err := e.pool.QueryRow(t.Context(), `SELECT status, summary FROM integrations WHERE provider = 'analytics'`).Scan(&status, &summary); err != nil {
		t.Fatal(err)
	}
	if status != "attention" || summary != analytics.AttentionSummary {
		t.Fatalf("status %q summary %q, want attention with the fixed sentence", status, summary)
	}
	var seen []string
	for _, path := range []string{"/api/v1/admin/integrations", "/api/v1/admin/integrations/analytics/status", "/api/v1/admin/analytics/summary", "/api/v1/admin/analytics/top-pages"} {
		code, raw := request(t, e.app, http.MethodGet, path, adminToken, "")
		if code != http.StatusOK {
			t.Fatalf("GET %s = %d %s", path, code, raw)
		}
		seen = append(seen, string(raw))
	}
	seen = append(seen, e.logs.String())
	for _, text := range seen {
		if strings.Contains(text, reportKey) || strings.Contains(text, providerSecret) {
			t.Fatalf("output leaks the key or the provider body: %s", text)
		}
	}
	if !strings.Contains(e.logs.String(), "analytics.sync_failed") {
		t.Fatalf("log lacks the failure event: %s", e.logs.String())
	}
}

// Check 5: without a key or a connected site both routes answer 409 and the
// job makes no request.
func TestAnalyticsReportsNeedConnectionAndKey(t *testing.T) {
	for name, tc := range map[string]struct {
		key     string
		connect bool
	}{"no key": {"", true}, "no site": {reportKey, false}} {
		t.Run(name, func(t *testing.T) {
			e := newReportEnv(t, tc.key)
			if tc.connect {
				e.connect(t)
			}
			e.sync(t)
			if got := e.hits(); got != 0 {
				t.Fatalf("job made %d provider requests, want 0", got)
			}
			for _, path := range []string{"/api/v1/admin/analytics/summary", "/api/v1/admin/analytics/top-pages"} {
				status, raw := request(t, e.app, http.MethodGet, path, adminToken, "")
				if status != http.StatusConflict || !strings.Contains(string(raw), "analytics is not connected") {
					t.Fatalf("GET %s = %d %s, want 409 analytics is not connected", path, status, raw)
				}
			}
		})
	}
}

// Check 6: last_visit_at is the end of the newest day with a visit, and
// stays null while no sync saw one.
func TestAnalyticsStatusShowsLastVisit(t *testing.T) {
	e := newReportEnv(t, reportKey)
	e.connect(t)
	_, raw := request(t, e.app, http.MethodGet, "/api/v1/admin/integrations/analytics/status", adminToken, "")
	if got := dataOf[analyticsStatusBody](t, raw); got.LastVisitAt != nil {
		t.Fatalf("last_visit_at before a sync = %v, want null", *got.LastVisitAt)
	}
	e.sync(t)
	_, raw = request(t, e.app, http.MethodGet, "/api/v1/admin/integrations/analytics/status", adminToken, "")
	got := dataOf[analyticsStatusBody](t, raw)
	// The newest visit day is today, whose end is capped at the sync time.
	if got.LastVisitAt == nil {
		t.Fatal("last_visit_at is null after a sync that saw visits")
	}
	if at, err := time.Parse(time.RFC3339, *got.LastVisitAt); err != nil || !at.Equal(reportNow) {
		t.Fatalf("last_visit_at = %s (%v), want %s", *got.LastVisitAt, err, reportNow.Format(time.RFC3339))
	}
}

// Check 7: authors may not read the reports.
func TestAnalyticsReportsCapabilities(t *testing.T) {
	e := newReportEnv(t, reportKey)
	e.connect(t)
	e.sync(t)
	author, editor := roleToken(t, e.pool, "author"), roleToken(t, e.pool, "editor")
	for _, path := range []string{"/api/v1/admin/analytics/summary", "/api/v1/admin/analytics/top-pages"} {
		if status, raw := request(t, e.app, http.MethodGet, path, author, ""); status != http.StatusForbidden {
			t.Fatalf("author GET %s = %d %s, want 403", path, status, raw)
		}
		if status, raw := request(t, e.app, http.MethodGet, path, editor, ""); status != http.StatusOK {
			t.Fatalf("editor GET %s = %d %s, want 200", path, status, raw)
		}
	}
}
