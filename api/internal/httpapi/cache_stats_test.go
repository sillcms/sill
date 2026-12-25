package httpapi_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/settings"
	"gocms/api/internal/sitecache"
	"gocms/api/internal/testdb"
)

func addHits(t *testing.T, pool *pgxpool.Pool, daysAgo, hits, misses int) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), `INSERT INTO cache_hit_hours (hour, instance_id, lane, hits, misses, stale, bypass)
		VALUES (date_trunc('hour', now(), 'UTC') - make_interval(days => $1), $2, 'pages', $3, $4, 0, 0)`,
		daysAgo, uuid.New(), hits, misses); err != nil {
		t.Fatal(err)
	}
}

func TestCacheStatsAfterAMissAndAHit(t *testing.T) {
	pool := testdb.Open(t)
	hits := sitecache.NewHitCounter(pool)
	app, _ := newAppWithPool(t, pool, func(d *httpapi.Deps) { d.CacheHits = hits })
	renderer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Header().Set("X-Cache-Tags", "site")
	}))
	t.Cleanup(renderer.Close)
	site, err := sitecache.NewApp(sitecache.Config{
		Origin: renderer.URL, Cache: sitecache.NewMemoryStore(1 << 20), Timeout: time.Second, Hits: hits,
	})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if status, _ := request(t, site, http.MethodGet, "/about/", "", ""); status != http.StatusOK {
			t.Fatalf("GET /about/ = %d", status)
		}
	}
	if err := hits.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	const none = `{"hits":0,"misses":0,"hit_rate":null}`
	want := `{"data":{"hours":24,"current":{"hits":1,"misses":1,"hit_rate":0.5},"previous":` + none + `,"page_cache":"on"}}`
	for _, query := range []string{"", "?hours=24", "?days=1"} {
		if status, raw := request(t, app, http.MethodGet, "/api/v1/admin/cache/stats"+query, adminToken, ""); status != http.StatusOK || string(raw) != want {
			t.Errorf("GET /cache/stats%s = %d %s, want 200 %s", query, status, raw, want)
		}
	}
}

func TestCacheStatsComparesTheWeekBefore(t *testing.T) {
	app, pool := newApp(t)
	addHits(t, pool, 0, 90, 10)
	addHits(t, pool, 9, 1, 3)
	want := `{"data":{"hours":168,"current":{"hits":90,"misses":10,"hit_rate":0.9},"previous":{"hits":1,"misses":3,"hit_rate":0.25},"page_cache":"on"}}`
	if status, raw := request(t, app, http.MethodGet, "/api/v1/admin/cache/stats?days=7", adminToken, ""); status != http.StatusOK || string(raw) != want {
		t.Errorf("GET /cache/stats?days=7 = %d %s, want 200 %s", status, raw, want)
	}
	for _, query := range []string{"hours=0", "hours=337", "hours=day", "days=0", "days=15", "days=7&hours=24"} {
		if status, raw := request(t, app, http.MethodGet, "/api/v1/admin/cache/stats?"+query, adminToken, ""); status != http.StatusUnprocessableEntity {
			t.Errorf("?%s = %d %s, want 422", query, status, raw)
		}
	}
}

// 100 of 102 is 0.98039…, and few other counts of a quiet site give that, so
// the exact rate would give them away.
func TestCacheStatsCountsNeedIntegrationsRead(t *testing.T) {
	app, pool := newApp(t)
	addHits(t, pool, 0, 100, 2)
	store := auth.NewStore(pool)
	token := func(role string, scopes ...string) string {
		plaintext, _, err := store.IssueToken(t.Context(), testdb.User(t, pool, role), auth.Credential{}, auth.NewToken{Name: "stats", Scopes: scopes})
		if err != nil {
			t.Fatal(err)
		}
		return plaintext
	}
	const (
		counts = `{"data":{"hours":24,"current":{"hits":100,"misses":2,"hit_rate":0.9803921568627451},"previous":{"hits":0,"misses":0,"hit_rate":null},"page_cache":"on"}}`
		rate   = `{"data":{"hours":24,"current":{"hit_rate":0.98},"previous":{"hit_rate":null},"page_cache":"on"}}`
	)
	entriesRead, integrationsRead := string(auth.CapEntriesRead), string(auth.CapIntegrationsRead)
	for _, tt := range []struct{ name, token, want string }{
		{"administrator", token("administrator"), counts},
		{"editor", token("editor"), counts},
		{"author", token("author"), rate},
		{"contributor", token("contributor"), rate},
		{"editor's token with the scope", token("editor", entriesRead, integrationsRead), counts},
		{"editor's token without the scope", token("editor", entriesRead), rate},
	} {
		if status, raw := request(t, app, http.MethodGet, "/api/v1/admin/cache/stats", tt.token, ""); status != http.StatusOK || string(raw) != tt.want {
			t.Errorf("%s: GET /cache/stats = %d %s, want 200 %s", tt.name, status, raw, tt.want)
		}
	}
}

// A rate over a few requests gives their number away, so a caller without the
// counts gets none below 100 requests.
func TestCacheStatsHidesTheRateOfFewRequests(t *testing.T) {
	app, pool := newApp(t)
	addHits(t, pool, 0, 98, 1) // 99 in the last 24 hours
	addHits(t, pool, 1, 99, 1) // 100 in the 24 hours before
	author := opsUser(t, pool, "author")
	for token, want := range map[string]string{
		author.token: `{"data":{"hours":24,"current":{"hit_rate":null},"previous":{"hit_rate":0.99},"page_cache":"on"}}`,
		adminToken:   `{"data":{"hours":24,"current":{"hits":98,"misses":1,"hit_rate":0.98989898989899},"previous":{"hits":99,"misses":1,"hit_rate":0.99},"page_cache":"on"}}`,
	} {
		if status, raw := request(t, app, http.MethodGet, "/api/v1/admin/cache/stats", token, ""); status != http.StatusOK || string(raw) != want {
			t.Errorf("GET /cache/stats = %d %s, want 200 %s", status, raw, want)
		}
	}
}

func TestCacheStatsSaysWhenThePageCacheIsNotUsed(t *testing.T) {
	pool := testdb.Open(t)
	for _, tc := range []struct {
		want   string
		static bool
		off    bool
	}{{"on", false, false}, {"off", false, true}, {"static", true, false}, {"static", true, true}} {
		app, _ := newAppWithPool(t, pool, func(d *httpapi.Deps) {
			d.CacheOff = tc.off
			if tc.static {
				d.Settings = settings.NewStore(d.Pool, &testdb.Notifier{})
				d.Settings.StaticBuilds = true
				d.Settings.DefaultRenderMode = settings.RenderStatic
			}
		})
		_, raw := request(t, app, http.MethodGet, "/api/v1/admin/cache/stats", adminToken, "")
		var body struct {
			Data struct {
				PageCache string `json:"page_cache"`
			} `json:"data"`
		}
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Fatalf("%v: %s", err, raw)
		}
		if body.Data.PageCache != tc.want {
			t.Errorf("static %v, off %v: page_cache = %q, want %q", tc.static, tc.off, body.Data.PageCache, tc.want)
		}
	}
}

func TestCacheStatsNeedsEntriesRead(t *testing.T) {
	app, pool := newApp(t)
	token, _, err := auth.NewStore(pool).IssueToken(t.Context(), testdb.User(t, pool, "administrator"), auth.Credential{},
		auth.NewToken{Name: "media", Scopes: []string{string(auth.CapMediaUpload)}})
	if err != nil {
		t.Fatal(err)
	}
	if status, raw := request(t, app, http.MethodGet, "/api/v1/admin/cache/stats?hours=24", token, ""); status != http.StatusForbidden {
		t.Errorf("media-only token = %d %s, want 403", status, raw)
	}
}
