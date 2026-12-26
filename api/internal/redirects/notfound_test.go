package redirects

import (
	"context"
	"errors"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/testdb"
)

func notFoundPaths(list []NotFound) []string {
	paths := []string{}
	for _, nf := range list {
		paths = append(paths, nf.Path)
	}
	return paths
}

func TestRecordNotFoundStoresReferrerBotAndDailyHits(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	store := NewStore(pool, &testdb.Notifier{})
	q := token()
	path := "/ref-" + q + "/"

	if _, err := store.RecordNotFound(ctx, NotFoundHit{Path: path, Referrer: "https://news.example/item?id=7&email=a@b#top", Bot: true}); err != nil {
		t.Fatalf("first hit: %v", err)
	}
	list, err := store.ListNotFound(ctx, NotFoundFilter{Q: q, Bots: true, Limit: 50})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(list) != 1 || list[0].Referrer != "https://news.example/item" || !list[0].Bot || list[0].Hits30d != 1 {
		t.Fatalf("after a bot hit = %+v, want cleaned referrer, bot, 1 hit in 30 days", list)
	}

	// A hit without a referrer keeps the stored one; a browser hit clears the bot flag.
	if _, err := store.RecordNotFound(ctx, NotFoundHit{Path: path, Referrer: "android-app://x"}); err != nil {
		t.Fatalf("second hit: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO not_found_events (path, day, hits)
		VALUES ($1, (now() AT TIME ZONE 'UTC')::date - 40, 5)`, path); err != nil {
		t.Fatalf("seed old event: %v", err)
	}
	list, err = store.ListNotFound(ctx, NotFoundFilter{Q: q, Limit: 50})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(list) != 1 || list[0].Referrer != "https://news.example/item" || list[0].Bot || list[0].Hits != 2 || list[0].Hits30d != 2 {
		t.Fatalf("after a browser hit = %+v, want kept referrer, not bot, 2 hits, 2 in 30 days", list)
	}
}

func TestListNotFoundFilters(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	store := NewStore(pool, &testdb.Notifier{})
	q := token()
	seed := func(path string, hits int64, lastSeen string, bot, ignored, seen bool) string {
		t.Helper()
		full := "/" + path + "-" + q + "/"
		if _, err := pool.Exec(ctx, `INSERT INTO not_found_log (path, hits, last_seen, bot, ignored_at, seen_at)
			VALUES ($1, $2, $3::timestamptz, $4, CASE WHEN $5 THEN now() END, CASE WHEN $6 THEN now() END)`,
			full, hits, lastSeen, bot, ignored, seen); err != nil {
			t.Fatalf("seed %s: %v", full, err)
		}
		return full
	}
	many := seed("many", 50, "2026-03-10T12:00:00Z", false, false, true)
	few := seed("few", 2, "2026-03-01T12:00:00Z", false, false, false)
	crawler := seed("crawler", 90, "2026-03-05T12:00:00Z", true, false, false)
	hidden := seed("hidden", 70, "2026-03-05T12:00:00Z", false, true, false)

	tests := []struct {
		name string
		f    NotFoundFilter
		want []string
	}{
		{"default hides bots and ignored", NotFoundFilter{}, []string{many, few}},
		{"bots included", NotFoundFilter{Bots: true}, []string{crawler, many, few}},
		{"ignored only", NotFoundFilter{Ignored: true}, []string{hidden}},
		{"min hits", NotFoundFilter{MinHits: 3}, []string{many}},
		{"new only", NotFoundFilter{New: true}, []string{few}},
		{"date range", NotFoundFilter{From: time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC), To: time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC)}, []string{few}},
		{"search", NotFoundFilter{Q: "/many-" + q}, []string{many}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := tt.f
			if f.Q == "" {
				f.Q = q
			}
			f.Limit = 50
			list, err := store.ListNotFound(ctx, f)
			if err != nil {
				t.Fatalf("list: %v", err)
			}
			got := notFoundPaths(list)
			if len(got) != len(tt.want) {
				t.Fatalf("paths = %v, want %v", got, tt.want)
			}
			for i := range got {
				if got[i] != tt.want[i] {
					t.Fatalf("paths = %v, want %v", got, tt.want)
				}
			}
		})
	}

	list, err := store.ListNotFound(ctx, NotFoundFilter{Q: "%", Limit: 50})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(list) != 0 {
		t.Fatalf("q %% matched %v, want a literal match", notFoundPaths(list))
	}
}

func TestIgnoreNotFoundAndCounts(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	store := NewStore(pool, &testdb.Notifier{})
	q := token()
	one, two, crawler := "/one-"+q+"/", "/two-"+q+"/", "/crawler-"+q+"/"

	if err := store.MarkNotFoundSeen(ctx); err != nil {
		t.Fatalf("mark seen: %v", err)
	}
	for _, hit := range []NotFoundHit{{Path: one}, {Path: two}, {Path: crawler, Bot: true}} {
		if _, err := store.RecordNotFound(ctx, hit); err != nil {
			t.Fatalf("record %s: %v", hit.Path, err)
		}
	}
	var redirectCount int64
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM redirects`).Scan(&redirectCount); err != nil {
		t.Fatalf("count redirects: %v", err)
	}
	counts, err := store.Counts(ctx)
	if err != nil {
		t.Fatalf("counts: %v", err)
	}
	if counts != (TabCounts{Redirects: redirectCount, NotFoundNew: 2}) {
		t.Fatalf("counts = %+v, want %d redirects and 2 new", counts, redirectCount)
	}

	if err := store.IgnoreNotFound(ctx, one); err != nil {
		t.Fatalf("ignore: %v", err)
	}
	if err := store.IgnoreNotFound(ctx, "/never-"+q+"/"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("ignore unknown path err = %v, want ErrNotFound", err)
	}
	if counts, err = store.Counts(ctx); err != nil || counts.NotFoundNew != 1 {
		t.Fatalf("counts after ignore = %+v, %v, want 1 new", counts, err)
	}
	n, err := store.IgnoreNotFoundPaths(ctx, []string{two, "/never-" + q + "/"})
	if err != nil || n != 1 {
		t.Fatalf("bulk ignore = %d, %v, want 1", n, err)
	}
	if _, err := store.IgnoreNotFoundPaths(ctx, nil); err == nil {
		t.Fatal("bulk ignore with no paths was accepted")
	}
	list, err := store.ListNotFound(ctx, NotFoundFilter{Q: q, Ignored: true, Limit: 50})
	if err != nil || len(list) != 2 || list[0].IgnoredAt == nil {
		t.Fatalf("ignored rows = %+v, %v, want both ignored paths", list, err)
	}

	if _, err := store.RecordNotFound(ctx, NotFoundHit{Path: "/three-" + q + "/"}); err != nil {
		t.Fatalf("record: %v", err)
	}
	if err := store.MarkNotFoundSeen(ctx); err != nil {
		t.Fatalf("mark seen: %v", err)
	}
	if counts, err = store.Counts(ctx); err != nil || counts.NotFoundNew != 0 {
		t.Fatalf("counts after mark seen = %+v, %v, want 0 new", counts, err)
	}
}

func TestLooksLikeBot(t *testing.T) {
	for ua, want := range map[string]bool{
		"": true,
		"Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)": true,
		"curl/8.4.0":           true,
		"python-requests/2.31": true,
		"Mozilla/5.0 (Windows NT 10.0) Firefox/120.0": false,
	} {
		if got := LooksLikeBot(ua); got != want {
			t.Errorf("LooksLikeBot(%q) = %v, want %v", ua, got, want)
		}
	}
}

func TestSuggestionReason(t *testing.T) {
	tests := []struct {
		slug, candidate string
		want            string
	}{
		{"summer-sale", "summer-sales", ReasonCloseMatch},
		{"summer-sale-2024", "big-summer-announcement", ReasonSimilarWords},
		{"summer-sale", "contact", ""},
		{"a-to-z", "a-guide-to-everything", ""},
	}
	for _, tt := range tests {
		if got := suggestionReason(tt.slug, tt.candidate, editDistance(tt.slug, tt.candidate)); got != tt.want {
			t.Errorf("suggestionReason(%q, %q) = %q, want %q", tt.slug, tt.candidate, got, tt.want)
		}
	}
}

func TestNotFoundPruneDropsOldDailyCounts(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	path := "/old-events-" + token() + "/"
	if _, err := pool.Exec(ctx, `INSERT INTO not_found_log (path, hits) VALUES ($1, 900000005)`, path); err != nil {
		t.Fatalf("seed log row: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO not_found_events (path, day, hits) VALUES
		($1, (now() AT TIME ZONE 'UTC')::date - 40, 5), ($1, (now() AT TIME ZONE 'UTC')::date - 3, 2)`, path); err != nil {
		t.Fatalf("seed events: %v", err)
	}
	store := NewStore(pool, &testdb.Notifier{})
	for range notFoundPruneEvery {
		if _, err := store.RecordNotFound(ctx, NotFoundHit{Path: path}); err != nil {
			t.Fatalf("record: %v", err)
		}
	}
	var old, recent int
	if err := pool.QueryRow(ctx, `SELECT
		count(*) FILTER (WHERE day < (now() AT TIME ZONE 'UTC')::date - 30),
		count(*) FILTER (WHERE day >= (now() AT TIME ZONE 'UTC')::date - 30)
		FROM not_found_events WHERE path = $1`, path).Scan(&old, &recent); err != nil {
		t.Fatalf("count events: %v", err)
	}
	if old != 0 || recent < 2 {
		t.Fatalf("events after prune: %d old, %d recent; want 0 old and the recent days kept", old, recent)
	}
}

// The log can exceed its cap between prune passes; the export must not cut it.
func TestExportNotFoundHasNoRowCap(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	q := token()
	if _, err := pool.Exec(ctx, `INSERT INTO not_found_log (path, hits)
		SELECT '/export-'||$1||'-'||gs||'/', 1 FROM generate_series(1, $2) gs`, q, notFoundLogCap+1); err != nil {
		t.Fatalf("seed: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM not_found_log WHERE path LIKE '/export-'||$1||'-%'`, q)
	})
	list, err := NewStore(pool, &testdb.Notifier{}).ExportNotFound(ctx, NotFoundFilter{Q: q, Limit: 50, Offset: 10})
	if err != nil {
		t.Fatalf("export: %v", err)
	}
	if len(list) != notFoundLogCap+1 {
		t.Fatalf("export rows = %d, want %d", len(list), notFoundLogCap+1)
	}
}

type countingTracer struct{ queries atomic.Int64 }

func (c *countingTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	c.queries.Add(1)
	return ctx
}

func (*countingTracer) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// The prune runs inside a visitor's 404 request, so it must stay one round trip.
func TestNotFoundPruneIsOneStatement(t *testing.T) {
	testPool(t)
	ctx := context.Background()
	cfg, err := pgxpool.ParseConfig(os.Getenv("TEST_DATABASE_URL"))
	if err != nil {
		t.Fatalf("parse database URL: %v", err)
	}
	tracer := &countingTracer{}
	cfg.ConnConfig.Tracer = tracer
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatalf("open traced pool: %v", err)
	}
	defer pool.Close()
	if err := pool.Ping(ctx); err != nil {
		t.Fatalf("ping: %v", err)
	}
	before := tracer.queries.Load()
	if err := NewStore(pool, &testdb.Notifier{}).pruneNotFoundLog(ctx); err != nil {
		t.Fatalf("prune: %v", err)
	}
	if got := tracer.queries.Load() - before; got != 1 {
		t.Fatalf("prune ran %d statements, want 1", got)
	}
}

func TestNotFoundPruneKeepsOldDailyCountsForTheArchive(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	path := "/archive-events-" + token() + "/"
	if _, err := pool.Exec(ctx, `INSERT INTO not_found_log (path, hits) VALUES ($1, 1)`, path); err != nil {
		t.Fatalf("seed log row: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO not_found_events (path, day, hits) VALUES ($1, (now() AT TIME ZONE 'UTC')::date - 40, 5)`, path); err != nil {
		t.Fatalf("seed event: %v", err)
	}
	if err := NewStore(pool, &testdb.Notifier{}).KeepNotFoundEventsForArchive().pruneNotFoundLog(ctx); err != nil {
		t.Fatalf("prune: %v", err)
	}
	var events int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM not_found_events WHERE path = $1`, path).Scan(&events); err != nil || events != 1 {
		t.Fatalf("events after prune = %d, %v; want the old row kept for archiving", events, err)
	}
}
