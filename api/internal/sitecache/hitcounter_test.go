package sitecache

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/testdb"
)

// queryCount counts the statements a pool sends.
type queryCount struct{ atomic.Int64 }

func (q *queryCount) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	q.Add(1)
	return ctx
}

func (q *queryCount) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func newHitDoor(t *testing.T, origin http.Handler, hits *HitCounter, cache Store) *fiber.App {
	t.Helper()
	server := httptest.NewServer(origin)
	t.Cleanup(server.Close)
	app, err := NewApp(Config{Origin: server.URL, Cache: cache, Timeout: time.Second, Hits: hits})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	return app
}

func visit(t *testing.T, app *fiber.App, paths ...string) {
	t.Helper()
	for _, path := range paths {
		request(t, app, http.MethodGet, path, nil)
	}
}

func flushHits(t *testing.T, h *HitCounter) {
	t.Helper()
	if err := h.Flush(t.Context()); err != nil {
		t.Fatalf("flush: %v", err)
	}
}

func wantHits(t *testing.T, h *HitCounter, hours int, current, previous HitPeriod) {
	t.Helper()
	got, err := h.Stats(t.Context(), hours)
	if err != nil {
		t.Fatalf("stats: %v", err)
	}
	if describePeriod(got.Current) != describePeriod(current) || describePeriod(got.Previous) != describePeriod(previous) {
		t.Fatalf("stats over %d hours = current %s, previous %s; want current %s, previous %s", hours,
			describePeriod(got.Current), describePeriod(got.Previous), describePeriod(current), describePeriod(previous))
	}
}

func describePeriod(p HitPeriod) string {
	if p.HitRate == nil {
		return fmt.Sprintf("%d hits %d misses no rate", p.Hits, p.Misses)
	}
	return fmt.Sprintf("%d hits %d misses rate %.3f", p.Hits, p.Misses, *p.HitRate)
}

func rate(r float64) *float64 { return &r }

func hitRows(t *testing.T, pool *pgxpool.Pool) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM cache_hit_hours`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestHitCounterAddsUpProcessesAndSurvivesARestart(t *testing.T) {
	pool := testdb.Open(t)
	var renders atomic.Int64
	origin := htmlOrigin(&renders, "entry:one")
	cache := NewMemoryStore(1 << 20)

	first := NewHitCounter(pool)
	visit(t, newHitDoor(t, origin, first, cache), "/hello/", "/hello/")
	flushHits(t, first)
	flushHits(t, first) // nothing new to add
	wantHits(t, first, 24, HitPeriod{1, 1, rate(0.5)}, HitPeriod{})

	restarted := NewHitCounter(pool)
	wantHits(t, restarted, 24, HitPeriod{1, 1, rate(0.5)}, HitPeriod{})

	// The restarted server and another one, each with one hit.
	other := NewHitCounter(pool)
	for _, h := range []*HitCounter{restarted, other} {
		visit(t, newHitDoor(t, origin, h, cache), "/hello/")
		flushHits(t, h)
	}
	wantHits(t, other, 24, HitPeriod{3, 1, rate(0.75)}, HitPeriod{})
}

func TestServingAPageRunsNoDatabaseQuery(t *testing.T) {
	cfg := testdb.Open(t).Config()
	var queries queryCount
	cfg.ConnConfig.Tracer = &queries
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)

	var renders atomic.Int64
	hits := NewHitCounter(pool)
	app := newHitDoor(t, htmlOrigin(&renders, "entry:one"), hits, NewMemoryStore(1<<20))
	visit(t, app, "/hello/")
	var wg sync.WaitGroup
	for range 50 {
		wg.Go(func() {
			resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/hello/", nil), fiber.TestConfig{Timeout: 3 * time.Second})
			if err != nil {
				t.Errorf("GET /hello/: %v", err)
				return
			}
			_ = resp.Body.Close()
		})
	}
	wg.Wait()
	if n := queries.Load(); n != 0 {
		t.Fatalf("51 page requests ran %d database queries, want 0", n)
	}
	flushHits(t, hits)
	if queries.Load() == 0 {
		t.Fatal("the flush ran no query, so the count above proves nothing")
	}
	wantHits(t, hits, 24, HitPeriod{50, 1, rate(50.0 / 51)}, HitPeriod{})
}

func TestHitRateLeavesOutWhatIsNeverCached(t *testing.T) {
	pool := testdb.Open(t)
	hits := NewHitCounter(pool)
	app := newHitDoor(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/_astro/"):
			w.Header().Set("Content-Type", "text/css")
		case r.URL.Path == "/hello":
			http.Redirect(w, r, "/hello/", http.StatusMovedPermanently)
		case r.URL.Path == "/broken/":
			http.Error(w, "render failed", http.StatusInternalServerError)
		case r.URL.Path != "/hello/":
			http.NotFound(w, r)
		default:
			w.Header().Set("Content-Type", "text/html")
			w.Header().Set("X-Cache-Tags", "entry:one")
		}
	}), hits, NewMemoryStore(1<<20))
	visit(t, app, "/hello/", "/hello/?utm_source=news", "/_astro/site.css", "/_astro/site.css", "/wp-login.php", "/hello")
	flushHits(t, hits)
	wantHits(t, hits, 24, HitPeriod{1, 1, rate(0.5)}, HitPeriod{})

	// The cache had no copy of a page that failed to render.
	visit(t, app, "/broken/")
	flushHits(t, hits)
	wantHits(t, hits, 24, HitPeriod{1, 2, rate(1.0 / 3)}, HitPeriod{})
}

func TestHitCounterStaticModeCountsNoHitsOrMisses(t *testing.T) {
	pool := testdb.Open(t)
	hits := NewHitCounter(pool)
	output, _ := staticSite(t, staticFixtureFiles())
	app, err := NewApp(Config{StaticDir: output, Hits: hits})
	if err != nil {
		t.Fatal(err)
	}
	visit(t, app, "/", "/")
	flushHits(t, hits)
	wantHits(t, hits, 24, HitPeriod{}, HitPeriod{})
	if n := hitRows(t, pool); n != 1 {
		t.Fatalf("rows = %d, want the static requests kept as bypass in one row", n)
	}
}

func TestHitCounterKeepsCountsWhileTheDatabaseIsDown(t *testing.T) {
	pool := testdb.Open(t)
	down, err := pgxpool.New(t.Context(), "postgres://cms@127.0.0.1:1/none")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(down.Close)

	h := NewHitCounter(down)
	h.counts[0][statusHit].Add(2)
	for range 3 {
		if err := h.Flush(t.Context()); err == nil {
			t.Fatal("flush to a database that is down reported no error")
		}
	}
	h.counts[0][statusMiss].Add(1)
	h.pool = pool
	flushHits(t, h)
	wantHits(t, h, 24, HitPeriod{2, 1, rate(2.0 / 3)}, HitPeriod{})
}

func TestHitCounterRetriesAWriteThatMayHaveLandedWithoutCountingItTwice(t *testing.T) {
	pool := testdb.Open(t)
	h := NewHitCounter(pool)
	h.counts[0][statusHit].Add(4)
	flushHits(t, h)

	// The write landed in the hour before, but its answer was lost.
	if _, err := pool.Exec(t.Context(), `UPDATE cache_hit_hours SET hour = hour - interval '1 hour'`); err != nil {
		t.Fatal(err)
	}
	h.hour, h.saved = h.hour.Add(-time.Hour), requestTotals{}
	h.counts[0][statusHit].Add(1)
	flushHits(t, h)
	wantHits(t, h, 24, HitPeriod{5, 0, rate(1)}, HitPeriod{})
	wantHits(t, h, 1, HitPeriod{1, 0, rate(1)}, HitPeriod{4, 0, rate(1)})
}

func TestHitCounterKeepsCountsOfAWriteThatFailedLongAgo(t *testing.T) {
	pool := testdb.Open(t)
	down, err := pgxpool.New(t.Context(), "postgres://cms@127.0.0.1:1/none")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(down.Close)
	h := NewHitCounter(pool)
	h.counts[0][statusHit].Add(4)
	flushHits(t, h)

	// The database went down between the two queries of the next flush.
	h.counts[0][statusHit].Add(3)
	h.written = h.counts.load()
	h.pool = down
	if err := h.write(t.Context()); err == nil {
		t.Fatal("write to a database that is down reported no error")
	}
	h.pool = pool
	if _, err := pool.Exec(t.Context(), `UPDATE cache_hit_hours SET hour = hour - interval '25 hours'`); err != nil {
		t.Fatal(err)
	}
	h.hour = h.hour.Add(-25 * time.Hour)
	flushHits(t, h)
	wantHits(t, h, 24, HitPeriod{3, 0, rate(1)}, HitPeriod{4, 0, rate(1)})
}

func TestHitCounterKeepsItsHourWhenTheClockIsSetBack(t *testing.T) {
	pool := testdb.Open(t)
	h := NewHitCounter(pool)
	h.counts[0][statusHit].Add(4)
	flushHits(t, h)
	if _, err := pool.Exec(t.Context(), `UPDATE cache_hit_hours SET hour = hour + interval '1 hour'`); err != nil {
		t.Fatal(err)
	}
	h.hour = h.hour.Add(time.Hour)
	h.counts[0][statusHit].Add(1)
	flushHits(t, h)
	wantHits(t, h, 24, HitPeriod{5, 0, rate(1)}, HitPeriod{})
	if n := hitRows(t, pool); n != 1 {
		t.Fatalf("rows = %d, want the one row the process was filling", n)
	}
}

func TestHitCounterStopWritesTheLastCounts(t *testing.T) {
	h := NewHitCounter(testdb.Open(t))
	stop := h.Start(time.Hour, func(err error) { t.Errorf("flush: %v", err) })
	h.counts[0][statusHit].Add(3)
	shutdown, cancel := context.WithCancel(t.Context())
	cancel() // the servers before it used up the shutdown time
	if err := stop(shutdown); err != nil {
		t.Fatal(err)
	}
	wantHits(t, h, 24, HitPeriod{3, 0, rate(1)}, HitPeriod{})
}

func TestHitCounterStopGivesUpOnASilentDatabase(t *testing.T) {
	silent, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = silent.Close() })
	pool, err := pgxpool.New(t.Context(), "postgres://cms@"+silent.Addr().String()+"/none?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	h := NewHitCounter(pool)
	var reported error
	stop := h.Start(time.Hour, func(err error) { reported = err })
	h.counts[0][statusHit].Add(1)
	start := time.Now()
	_ = stop(t.Context())
	if took := time.Since(start); took > hitFinalFlush+2*time.Second {
		t.Errorf("stop took %s, want about %s", took, hitFinalFlush)
	}
	if reported == nil {
		t.Error("the lost counts were not reported")
	}
}

func TestHitCounterStatsPeriods(t *testing.T) {
	pool := testdb.Open(t)
	h := NewHitCounter(pool)
	add := func(hoursAgo, hits, misses int) {
		t.Helper()
		if _, err := pool.Exec(t.Context(), `INSERT INTO cache_hit_hours (hour, instance_id, lane, hits, misses, stale, bypass)
			SELECT date_trunc('hour', now(), 'UTC') - make_interval(hours => $1), $2, lane, $3, $4, 50, 50
			FROM unnest(ARRAY['pages', 'queries']) AS lane`, hoursAgo, uuid.New(), hits, misses); err != nil {
			t.Fatal(err)
		}
	}
	wantHits(t, h, 7*24, HitPeriod{}, HitPeriod{})
	add(0, 3, 1)
	add(7*24-1, 3, 1)
	wantHits(t, h, 7*24, HitPeriod{6, 2, rate(0.75)}, HitPeriod{})
	add(7*24, 1, 1)
	add(14*24-1, 1, 1)
	add(14*24, 100, 100)
	wantHits(t, h, 7*24, HitPeriod{6, 2, rate(0.75)}, HitPeriod{2, 2, rate(0.5)})
}

func TestHitCounterMergesAndDeletesOldRows(t *testing.T) {
	pool := testdb.Open(t)
	// 60 starts over two old hours, one row past retention, one recent row.
	seed := func() {
		t.Helper()
		if _, err := pool.Exec(t.Context(), `INSERT INTO cache_hit_hours (hour, instance_id, lane, hits, misses, stale, bypass)
			SELECT date_trunc('hour', now(), 'UTC') - make_interval(hours => 72 + n % 2), gen_random_uuid(), 'pages', 1, 2, 3, 4
			FROM generate_series(1, 60) AS n
			UNION ALL SELECT date_trunc('hour', now(), 'UTC') - make_interval(days => 36), gen_random_uuid(), 'pages', 9, 9, 9, 9
			UNION ALL SELECT date_trunc('hour', now(), 'UTC') - make_interval(hours => 47), gen_random_uuid(), 'pages', 1, 0, 0, 0`); err != nil {
			t.Fatal(err)
		}
	}
	seed()
	h := NewHitCounter(pool)
	flushHits(t, h)
	wantHits(t, h, 7*24, HitPeriod{61, 120, rate(61.0 / 181)}, HitPeriod{})
	if n := hitRows(t, pool); n != 3 {
		t.Fatalf("rows = %d, want one per old hour and the recent one", n)
	}
	var stale, bypass int
	if err := pool.QueryRow(t.Context(), `SELECT sum(stale), sum(bypass) FROM cache_hit_hours`).Scan(&stale, &bypass); err != nil {
		t.Fatal(err)
	}
	if stale != 180 || bypass != 240 {
		t.Fatalf("stale, bypass = %d, %d; want 180, 240", stale, bypass)
	}

	// Rows that turn up for a merged hour are added to its row.
	seed()
	flushHits(t, NewHitCounter(pool))
	wantHits(t, h, 7*24, HitPeriod{122, 240, rate(122.0 / 362)}, HitPeriod{})
	if n := hitRows(t, pool); n != 4 {
		t.Fatalf("rows = %d, want one per old hour and the two recent ones", n)
	}
}
