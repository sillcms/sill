package httpapi_test

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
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

	// Test knobs, set before a sync. raw replaces the answer with a 200 body;
	// pagePath replaces the first ranked path; omitDay drops one day from the
	// daily answer; gate, when set, makes a request signal entered and wait
	// for the test to close gate.
	raw      string
	pagePath string
	omitDay  string
	gate     chan struct{}
	entered  chan struct{}
	t        *testing.T
}

func (f *fakePlausible) fail(format string, args ...any) {
	f.t.Helper()
	f.t.Errorf("provider request: "+format, args...)
}

func (f *fakePlausible) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.hits++
	status, raw, gate := f.status, f.raw, f.gate
	f.auth = r.Header.Get("Authorization")
	f.mu.Unlock()
	if gate != nil {
		select {
		case f.entered <- struct{}{}:
		default:
		}
		<-gate
	}
	if status != 0 {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, providerSecret)
		return
	}
	var q struct {
		SiteID     string              `json:"site_id"`
		Metrics    []string            `json:"metrics"`
		DateRange  [2]string           `json:"date_range"`
		Dimensions []string            `json:"dimensions"`
		OrderBy    [][]string          `json:"order_by"`
		Pagination struct{ Limit int } `json:"pagination"`
	}
	if err := json.NewDecoder(r.Body).Decode(&q); err != nil || r.URL.Path != "/api/v2/query" || r.Method != http.MethodPost || len(q.Dimensions) != 1 {
		f.fail("%s %s with dimensions %v is not a POST /api/v2/query with one dimension", r.Method, r.URL.Path, q.Dimensions)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if raw != "" {
		_, _ = io.WriteString(w, raw)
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
	switch q.Dimensions[0] {
	case "time:day":
		if !slices.Equal(q.Metrics, []string{"visitors", "pageviews"}) || q.DateRange != [2]string{"2026-12-04", "2026-12-17"} || len(q.OrderBy) != 0 {
			f.fail("daily query has metrics %v range %v order %v", q.Metrics, q.DateRange, q.OrderBy)
		}
		from, _ := time.Parse(time.DateOnly, q.DateRange[0])
		to, _ := time.Parse(time.DateOnly, q.DateRange[1])
		for d := from; !d.After(to); d = d.AddDate(0, 0, 1) {
			if d.Format(time.DateOnly) == f.omitDay {
				continue
			}
			if d.Before(time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)) {
				results = append(results, row{[]string{d.Format(time.DateOnly)}, []int{5, 8}})
			} else {
				results = append(results, row{[]string{d.Format(time.DateOnly)}, []int{10, 20}})
			}
		}
	case "event:page":
		if !slices.Equal(q.Metrics, []string{"pageviews"}) || q.DateRange != [2]string{"2026-12-11", "2026-12-17"} ||
			len(q.OrderBy) != 1 || !slices.Equal(q.OrderBy[0], []string{"pageviews", "desc"}) || q.Pagination.Limit != 100 {
			f.fail("top pages query has metrics %v range %v order %v limit %d", q.Metrics, q.DateRange, q.OrderBy, q.Pagination.Limit)
		}
		for i := range min(150, q.Pagination.Limit) {
			results = append(results, row{[]string{fmt.Sprintf("/page-%03d", i)}, []int{1000 - i}})
		}
		if f.pagePath != "" {
			results[0].Dimensions[0] = f.pagePath
		}
	default:
		f.fail("unexpected dimension %v", q.Dimensions)
		w.WriteHeader(http.StatusBadRequest)
		return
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
	fake := &fakePlausible{t: t}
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
	// The sync stores 100 pages, so seed 50 more ranked rows: only the
	// handler's clamp keeps limit=500 at 100.
	if _, err := e.pool.Exec(t.Context(), `INSERT INTO analytics_top_pages (site_id, position, path, views)
		SELECT 'example.com', n, '/extra-' || n, 1 FROM generate_series(100, 149) AS n`); err != nil {
		t.Fatal(err)
	}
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

func (e reportEnv) counts(t *testing.T) (days, tops int) {
	t.Helper()
	if err := e.pool.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM analytics_daily), (SELECT count(*) FROM analytics_top_pages)`).Scan(&days, &tops); err != nil {
		t.Fatal(err)
	}
	return days, tops
}

func (e reportEnv) integration(t *testing.T) (status, summary string, found bool) {
	t.Helper()
	err := e.pool.QueryRow(t.Context(), `SELECT status, summary FROM integrations WHERE provider = 'analytics'`).Scan(&status, &summary)
	return status, summary, err == nil
}

func (e reportEnv) setProvider(fn func(f *fakePlausible)) {
	e.fake.mu.Lock()
	defer e.fake.mu.Unlock()
	fn(e.fake)
}

// A provider answer that is unusable keeps the previous snapshot and sets
// attention: a path holding the key, a body with no results array, a null
// results array and a body over the size cap.
func TestAnalyticsBadAnswerKeepsPreviousReport(t *testing.T) {
	tooBig := `{"results":[]}` + strings.Repeat(" ", 4<<20)
	for name, set := range map[string]func(f *fakePlausible){
		"key in a path":   func(f *fakePlausible) { f.pagePath = "/leak?k=" + reportKey },
		"no results":      func(f *fakePlausible) { f.raw = `{}` },
		"null results":    func(f *fakePlausible) { f.raw = `{"results":null}` },
		"body over a cap": func(f *fakePlausible) { f.raw = tooBig },
	} {
		t.Run(name, func(t *testing.T) {
			e := newReportEnv(t, reportKey)
			e.connect(t)
			e.sync(t)
			before := time.Now()
			e.setProvider(set)
			e.sync(t)

			if days, tops := e.counts(t); days != 14 || tops != 100 {
				t.Fatalf("stored %d days and %d pages after a bad answer, want the previous 14 and 100", days, tops)
			}
			var leaked int
			if err := e.pool.QueryRow(t.Context(), `SELECT count(*) FROM analytics_top_pages WHERE path LIKE '%' || $1 || '%'`, reportKey).Scan(&leaked); err != nil || leaked != 0 {
				t.Fatalf("%d stored paths hold the key (%v)", leaked, err)
			}
			if status, summary, _ := e.integration(t); status != "attention" || summary != analytics.AttentionSummary {
				t.Fatalf("status %q summary %q, want attention with the fixed sentence", status, summary)
			}
			_, topRaw := request(t, e.app, http.MethodGet, "/api/v1/admin/analytics/top-pages?limit=100", adminToken, "")
			if pages := dataOf[[]analytics.TopPage](t, topRaw); len(pages) != 100 || pages[0].Path != "/page-000" {
				t.Fatalf("top pages after a bad answer = %d rows, first %+v", len(pages), pages[0])
			}
			_, sumRaw := request(t, e.app, http.MethodGet, "/api/v1/admin/analytics/summary", adminToken, "")
			if s := dataOf[summaryBody](t, sumRaw); s.Current.Visitors != 70 || s.SyncedAt == nil || s.SyncedAt.After(before) {
				t.Fatalf("summary after a bad answer = %+v, want the previous snapshot", s)
			}
			for _, text := range []string{string(topRaw), string(sumRaw), e.logs.String()} {
				if strings.Contains(text, reportKey) {
					t.Fatalf("output holds the key: %s", text)
				}
			}
		})
	}
}

// An empty results array is a valid answer: nothing was recorded.
func TestAnalyticsEmptyResultsIsValid(t *testing.T) {
	e := newReportEnv(t, reportKey)
	e.connect(t)
	e.sync(t)
	e.setProvider(func(f *fakePlausible) { f.raw = `{"results":[]}` })
	e.sync(t)
	if days, tops := e.counts(t); days != 0 || tops != 0 {
		t.Fatalf("stored %d days and %d pages after an empty answer, want 0 and 0", days, tops)
	}
	if status, _, _ := e.integration(t); status != "connected" {
		t.Fatalf("status = %q after an empty answer, want connected", status)
	}
}

// A day the provider drops from a later answer loses its old counts.
func TestAnalyticsSyncReplacesOmittedDay(t *testing.T) {
	e := newReportEnv(t, reportKey)
	e.connect(t)
	e.sync(t)
	e.setProvider(func(f *fakePlausible) { f.omitDay = "2026-12-16" })
	e.sync(t)
	_, raw := request(t, e.app, http.MethodGet, "/api/v1/admin/analytics/summary", adminToken, "")
	if s := dataOf[summaryBody](t, raw); s.Current.Visitors != 60 || s.Current.Pageviews != 120 {
		t.Fatalf("summary = %+v, want 60/120 without the omitted day", s.Current)
	}
	if days, _ := e.counts(t); days != 13 {
		t.Fatalf("stored %d days, want 13", days)
	}
}

// A sync that was pending while the connection changed must not write over
// the new connection, whether it succeeds or fails.
func TestAnalyticsStaleSyncDiscarded(t *testing.T) {
	for name, tc := range map[string]struct {
		status int
		change string
	}{
		"success, switched site": {0, `{"provider":"plausible","site_id":"other.com"}`},
		"success, disconnected":  {0, `{"provider":null}`},
		"failure, switched site": {http.StatusInternalServerError, `{"provider":"plausible","site_id":"other.com"}`},
	} {
		t.Run(name, func(t *testing.T) {
			e := newReportEnv(t, reportKey)
			e.connect(t)
			release := e.pause(t, tc.status)
			done := e.startSync(t)
			e.waitEntered(t, done)

			if status, raw := request(t, e.app, http.MethodPut, "/api/v1/admin/integrations/analytics", adminToken, tc.change); status != http.StatusOK {
				t.Fatalf("change connection = %d %s", status, raw)
			}
			release()
			e.waitDone(t, done)

			if days, tops := e.counts(t); days != 0 || tops != 0 {
				t.Fatalf("stale sync stored %d days and %d pages", days, tops)
			}
			var synced int
			if err := e.pool.QueryRow(t.Context(), `SELECT count(*) FROM analytics_sync`).Scan(&synced); err != nil || synced != 0 {
				t.Fatalf("stale sync stored %d sync rows (%v)", synced, err)
			}
			status, summary, found := e.integration(t)
			if strings.Contains(tc.change, "other.com") && (!found || status != "connected" || summary != "Plausible site other.com") {
				t.Fatalf("integration = %q %q (found %v), want connected to other.com", status, summary, found)
			}
			if strings.Contains(tc.change, "null") && found {
				t.Fatalf("integration row %q %q exists after a disconnect", status, summary)
			}
		})
	}
}

// pause makes the fake provider hold every request until the returned release
// function is called. The test's cleanup calls it too, so a failing test never
// leaves a handler blocked.
func (e reportEnv) pause(t *testing.T, status int) (release func()) {
	t.Helper()
	gate := make(chan struct{})
	var once sync.Once
	release = func() { once.Do(func() { close(gate) }) }
	t.Cleanup(release)
	e.setProvider(func(f *fakePlausible) {
		f.gate, f.entered, f.status = gate, make(chan struct{}, 1), status
	})
	return release
}

func (e reportEnv) startSync(t *testing.T) chan error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- e.worker.Work(t.Context(), nil) }()
	return done
}

// waitEntered waits for the sync to reach the provider, and fails when the
// worker ends first or nothing arrives within the deadline.
func (e reportEnv) waitEntered(t *testing.T, done chan error) {
	t.Helper()
	select {
	case <-e.fake.entered:
	case err := <-done:
		t.Fatalf("sync ended before it reached the provider: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("sync never reached the provider")
	}
}

func (e reportEnv) waitDone(t *testing.T, done chan error) {
	t.Helper()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("sync: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("sync did not finish")
	}
}

// A sync that was pending while the same site was disconnected and connected
// again belongs to the old connection: its result, good or bad, must not touch
// the new one.
func TestAnalyticsSyncDroppedAfterReconnectOfSameSite(t *testing.T) {
	for name, status := range map[string]int{"success": 0, "failure": http.StatusInternalServerError} {
		t.Run(name, func(t *testing.T) {
			e := newReportEnv(t, reportKey)
			e.connect(t)
			release := e.pause(t, status)
			done := e.startSync(t)
			e.waitEntered(t, done)

			if st, raw := request(t, e.app, http.MethodPut, "/api/v1/admin/integrations/analytics", adminToken, `{"provider":null}`); st != http.StatusOK {
				t.Fatalf("disconnect = %d %s", st, raw)
			}
			e.connect(t)
			release()
			e.waitDone(t, done)

			if days, tops := e.counts(t); days != 0 || tops != 0 {
				t.Fatalf("old sync stored %d days and %d pages for the new connection", days, tops)
			}
			var synced int
			if err := e.pool.QueryRow(t.Context(), `SELECT count(*) FROM analytics_sync`).Scan(&synced); err != nil || synced != 0 {
				t.Fatalf("old sync stored %d sync rows (%v)", synced, err)
			}
			if st, summary, found := e.integration(t); !found || st != "connected" || summary != "Plausible site example.com" {
				t.Fatalf("integration = %q %q (found %v), want the new connection untouched", st, summary, found)
			}
		})
	}
}
