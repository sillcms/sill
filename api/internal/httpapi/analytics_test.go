package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/config"
	"gocms/api/internal/deploy"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/settings"
	"gocms/api/internal/sitecache"
	"gocms/api/internal/testdb"
)

type analyticsStatusBody struct {
	Connected   bool    `json:"connected"`
	Provider    *string `json:"provider"`
	APIKeySet   bool    `json:"api_key_set"`
	LastVisitAt *string `json:"last_visit_at"`
}

func publicSettingsData(t *testing.T, body []byte) map[string]any {
	t.Helper()
	var envelope struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		t.Fatalf("decode public settings %s: %v", body, err)
	}
	return envelope.Data
}

func TestAnalyticsConnectionAPI(t *testing.T) {
	app, pool := newApp(t, func(d *httpapi.Deps) { d.AnalyticsAPIKeySet = true })

	status, raw := request(t, app, http.MethodGet, "/api/v1/admin/integrations/analytics", adminToken, "")
	if status != http.StatusOK {
		t.Fatalf("initial get = %d %s, want 200", status, raw)
	}
	initial := dataOf[settings.Analytics](t, raw)
	if initial.Provider != nil || initial.SiteID != nil || initial.ShowHomeCard {
		t.Fatalf("initial connection = %+v, want disconnected", initial)
	}

	status, raw = request(t, app, http.MethodPut, "/api/v1/admin/integrations/analytics", adminToken, `{}`)
	if status != http.StatusUnprocessableEntity || !strings.Contains(string(raw), `"field":"provider"`) {
		t.Fatalf("put without provider = %d %s, want 422 naming provider", status, raw)
	}

	for _, siteID := range []string{"https://example.com", "not a domain"} {
		status, raw = request(t, app, http.MethodPut, "/api/v1/admin/integrations/analytics", adminToken,
			fmt.Sprintf(`{"provider":"plausible","site_id":%q,"show_home_card":true}`, siteID))
		if status != http.StatusUnprocessableEntity || !strings.Contains(string(raw), `"field":"site_id"`) {
			t.Fatalf("invalid site_id %q = %d %s, want 422 naming site_id", siteID, status, raw)
		}
	}
	_, raw = request(t, app, http.MethodGet, "/api/v1/admin/integrations/analytics", adminToken, "")
	if afterInvalid := dataOf[settings.Analytics](t, raw); afterInvalid.Provider != nil || afterInvalid.SiteID != nil {
		t.Fatalf("invalid put changed connection to %+v", afterInvalid)
	}

	// curl -d uses a form content type unless the caller overrides it.
	req := httptest.NewRequest(http.MethodPut, "/api/v1/admin/integrations/analytics",
		strings.NewReader(`{"provider":"plausible","site_id":"example.com","show_home_card":true}`))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Authorization", "Bearer "+adminToken)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("connect request: %v", err)
	}
	raw, err = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		t.Fatalf("read connect response: %v", err)
	}
	status = resp.StatusCode
	if status != http.StatusOK {
		t.Fatalf("connect = %d %s, want 200", status, raw)
	}
	connected := dataOf[settings.Analytics](t, raw)
	if connected.Provider == nil || *connected.Provider != "plausible" || connected.SiteID == nil || *connected.SiteID != "example.com" || !connected.ShowHomeCard {
		t.Fatalf("connect response = %+v", connected)
	}
	status, raw = request(t, app, http.MethodGet, "/api/v1/admin/integrations/analytics", adminToken, "")
	if got := dataOf[settings.Analytics](t, raw); got.Provider == nil || *got.Provider != "plausible" || got.SiteID == nil || *got.SiteID != "example.com" || !got.ShowHomeCard {
		t.Fatalf("get after connect = %d %+v, want the saved connection", status, got)
	}

	// Valid JSON of the wrong type is a validation error naming the field, not
	// a malformed body, and it leaves the saved connection alone.
	for _, c := range []struct{ body, field string }{
		{`{"provider":"plausible","site_id":42}`, "site_id"},
		{`{"provider":"plausible","site_id":"example.com","show_home_card":"yes"}`, "show_home_card"},
		{`{"provider":7,"site_id":"example.com"}`, "provider"},
	} {
		status, raw = request(t, app, http.MethodPut, "/api/v1/admin/integrations/analytics", adminToken, c.body)
		if status != http.StatusUnprocessableEntity || !strings.Contains(string(raw), `"field":"`+c.field+`"`) {
			t.Fatalf("put %s = %d %s, want 422 naming %s", c.body, status, raw, c.field)
		}
	}
	status, raw = request(t, app, http.MethodPut, "/api/v1/admin/integrations/analytics", adminToken, `{"provider":`)
	if status != http.StatusBadRequest {
		t.Fatalf("put malformed JSON = %d %s, want 400", status, raw)
	}
	_, raw = request(t, app, http.MethodGet, "/api/v1/admin/integrations/analytics", adminToken, "")
	if kept := dataOf[settings.Analytics](t, raw); kept.Provider == nil || *kept.Provider != "plausible" || kept.SiteID == nil || *kept.SiteID != "example.com" || !kept.ShowHomeCard {
		t.Fatalf("rejected puts changed the connection to %+v", kept)
	}

	var integrationStatus string
	if err := pool.QueryRow(t.Context(), `SELECT status FROM integrations WHERE provider = 'analytics'`).Scan(&integrationStatus); err != nil {
		t.Fatalf("read analytics integration status: %v", err)
	}
	if integrationStatus != "connected" {
		t.Fatalf("analytics integration status = %q, want connected", integrationStatus)
	}

	status, raw = request(t, app, http.MethodGet, "/api/public/v1/settings", "", "")
	if status != http.StatusOK {
		t.Fatalf("public settings = %d %s, want 200", status, raw)
	}
	analyticsValue, present := publicSettingsData(t, raw)["analytics"]
	if !present {
		t.Fatalf("public settings %s lack analytics", raw)
	}
	analytics, ok := analyticsValue.(map[string]any)
	if !ok || len(analytics) != 2 || analytics["provider"] != "plausible" || analytics["site_id"] != "example.com" {
		t.Fatalf("public analytics = %#v, want only provider and site_id", analyticsValue)
	}

	status, raw = request(t, app, http.MethodGet, "/api/v1/admin/integrations/analytics/status", adminToken, "")
	if status != http.StatusOK {
		t.Fatalf("status = %d %s, want 200", status, raw)
	}
	connectionStatus := dataOf[analyticsStatusBody](t, raw)
	if !connectionStatus.Connected || connectionStatus.Provider == nil || *connectionStatus.Provider != "plausible" || !connectionStatus.APIKeySet || connectionStatus.LastVisitAt != nil {
		t.Fatalf("status response = %+v, want connected plausible with api_key_set and null last_visit_at", connectionStatus)
	}

	status, raw = request(t, app, http.MethodPut, "/api/v1/admin/integrations/analytics", adminToken, `{"provider":null}`)
	if status != http.StatusOK {
		t.Fatalf("disconnect = %d %s, want 200", status, raw)
	}
	if got := dataOf[settings.Analytics](t, raw); got.Provider != nil || got.SiteID != nil || got.ShowHomeCard {
		t.Fatalf("disconnect response = %+v, want disconnected", got)
	}
	status, raw = request(t, app, http.MethodGet, "/api/public/v1/settings", "", "")
	analyticsValue, present = publicSettingsData(t, raw)["analytics"]
	if status != http.StatusOK || !present || analyticsValue != nil {
		t.Fatalf("public analytics after disconnect = %d %#v present %v, want 200 with null", status, analyticsValue, present)
	}
}

func TestAnalyticsStatusWithoutAPIKey(t *testing.T) {
	app, _ := newApp(t)
	status, raw := request(t, app, http.MethodGet, "/api/v1/admin/integrations/analytics/status", adminToken, "")
	if status != http.StatusOK {
		t.Fatalf("status = %d %s, want 200", status, raw)
	}
	got := dataOf[analyticsStatusBody](t, raw)
	if got.APIKeySet || got.Connected || got.Provider != nil || got.LastVisitAt != nil {
		t.Fatalf("status without key or connection = %+v, want false/null fields", got)
	}
}

func TestAnalyticsRouteCapabilities(t *testing.T) {
	app, pool := newApp(t)
	editor := roleToken(t, pool, "editor")
	author := roleToken(t, pool, "author")
	body := `{"provider":"plausible","site_id":"example.com"}`

	for _, method := range []string{http.MethodGet, http.MethodPut} {
		status, raw := request(t, app, method, "/api/v1/admin/integrations/analytics", editor, body)
		if status != http.StatusForbidden {
			t.Fatalf("editor %s connection = %d %s, want 403", method, status, raw)
		}
	}
	status, raw := request(t, app, http.MethodGet, "/api/v1/admin/integrations/analytics/status", editor, "")
	if status != http.StatusOK {
		t.Fatalf("editor status = %d %s, want 200", status, raw)
	}
	for _, route := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/admin/integrations/analytics"},
		{http.MethodPut, "/api/v1/admin/integrations/analytics"},
		{http.MethodGet, "/api/v1/admin/integrations/analytics/status"},
	} {
		status, raw := request(t, app, route.method, route.path, author, body)
		if status != http.StatusForbidden {
			t.Fatalf("author %s %s = %d %s, want 403", route.method, route.path, status, raw)
		}
	}
}

// countingSource counts reads of the settings store behind the cache.
type countingSource struct {
	inner settings.PublicSource
	reads atomic.Int32
}

func (s *countingSource) Public(ctx context.Context) (settings.Public, error) {
	s.reads.Add(1)
	return s.inner.Public(ctx)
}

type statementCounter struct {
	n atomic.Int64
	// purgeChecks counts the purge listener's finished checks for missed purges.
	purgeChecks atomic.Int64
}

type purgeCheckKey struct{}

func (c *statementCounter) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	c.n.Add(1)
	if strings.Contains(data.SQL, "FROM purge_generations") {
		return context.WithValue(ctx, purgeCheckKey{}, true)
	}
	return ctx
}

func (c *statementCounter) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryEndData) {
	if ctx.Value(purgeCheckKey{}) != nil {
		c.purgeChecks.Add(1)
	}
}

// With the page cache on, the public settings carry the analytics script
// settings from the in-memory snapshot, so visitor requests add no query.
func TestPublicAnalyticsServedFromSettingsCache(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	if _, err := pool.Exec(ctx, `INSERT INTO entries
		(id, type, slug, lang, translation_group, status, title, body, seo, published_at)
		VALUES ($1, 'page', 'cached-start', 'en', $2, 'published', 'Cached start', '[]'::jsonb, '{}'::jsonb, now())`,
		uuid.New(), uuid.New()); err != nil {
		t.Fatalf("insert entry: %v", err)
	}

	cfg, err := pgxpool.ParseConfig(pool.Config().ConnString())
	if err != nil {
		t.Fatalf("parse pool config: %v", err)
	}
	counter := &statementCounter{}
	cfg.ConnConfig.Tracer = counter
	traced, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatalf("open traced pool: %v", err)
	}
	t.Cleanup(traced.Close)

	notify := &testdb.Notifier{}
	store := settings.NewStore(traced, notify)
	source := &countingSource{inner: store}
	cache, err := settings.NewCache(ctx, source)
	if err != nil {
		t.Fatalf("new cache: %v", err)
	}
	app, _ := newAppWithPool(t, traced, func(d *httpapi.Deps) { d.SiteSettings = cache; d.SettingsCache = cache })

	settingsPath := "/api/public/v1/settings"
	entryPath := "/api/public/v1/entries/page/en/cached-start"
	measure := func(path string) (int, []byte, int64) {
		counter.n.Store(0)
		status, raw := request(t, app, http.MethodGet, path, "", "")
		return status, raw, counter.n.Load()
	}
	measure(settingsPath)
	measure(entryPath)

	status, _, baseSettings := measure(settingsPath)
	if status != http.StatusOK || baseSettings != 0 {
		t.Fatalf("settings before connecting = %d with %d statements, want 200 with none", status, baseSettings)
	}
	status, _, baseEntry := measure(entryPath)
	if status != http.StatusOK {
		t.Fatalf("entry before connecting = %d, want 200", status)
	}

	channel := "analytics_settings_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	listenerCtx, stopListener := context.WithCancel(ctx)
	defer stopListener()
	listener := &sitecache.NotifyListener{
		Pool: traced, Store: sitecache.NewMemoryStore(1 << 20), Channel: channel, Settings: cache,
	}
	go func() { _ = listener.Run(listenerCtx) }()
	// The listener first listens and then checks for missed purges. A purge sent
	// between the two is found by both and reloads the settings twice.
	deadline := time.Now().Add(5 * time.Second)
	for counter.purgeChecks.Load() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("settings listener did not check for missed purges")
		}
		time.Sleep(20 * time.Millisecond)
	}

	plausible := settings.AnalyticsProviderPlausible
	if _, err := store.PutAnalytics(ctx, settings.AnalyticsInput{Provider: &plausible, SiteID: "example.com"}); err != nil {
		t.Fatalf("put analytics: %v", err)
	}
	if !slices.Contains(notify.Tags(), "site") {
		t.Fatalf("save queued purges %v, want the site tag", notify.Tags())
	}
	publisher := sitecache.CachePublisher{Pool: pool, Channel: channel}
	if err := publisher.Publish(ctx, deploy.PublishEvent{Tags: []string{"site"}}); err != nil {
		t.Fatalf("publish settings purge: %v", err)
	}
	deadline = time.Now().Add(5 * time.Second)
	for {
		snapshot, err := cache.Public(ctx)
		if err == nil && snapshot.Analytics != nil && snapshot.Analytics.SiteID == "example.com" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("settings cache after the purge = %+v (err %v), want the new site id", snapshot, err)
		}
		time.Sleep(20 * time.Millisecond)
	}

	for range 10 {
		status, raw, queries := measure(settingsPath)
		if status != http.StatusOK || !strings.Contains(string(raw), `"site_id":"example.com"`) {
			t.Fatalf("public settings = %d %s, want the new site id", status, raw)
		}
		if queries != 0 {
			t.Fatalf("settings request ran %d statements, want none from the warm cache", queries)
		}
	}
	status, _, connectedEntry := measure(entryPath)
	if status != http.StatusOK {
		t.Fatalf("entry after connecting = %d, want 200", status)
	}
	if connectedEntry != baseEntry {
		t.Fatalf("entry request ran %d statements connected, want the %d it ran disconnected", connectedEntry, baseEntry)
	}
	if got := source.reads.Load(); got != 2 {
		t.Fatalf("settings store read %d times, want 2 (the cache load and the reload after the save)", got)
	}
}

// lockedBuffer is a log sink the server goroutines can write to concurrently.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// The API key is configuration only: it is read once by config.Load and no
// response, log line or text column holds it. The sentinel goes in through the
// environment, as in production, so code that reads it elsewhere is caught.
func TestAnalyticsAPIKeyNeverStoredOrReturned(t *testing.T) {
	const key = "pm-check-key-123-sentinel"
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("ANALYTICS_API_KEY", key)

	logs := &lockedBuffer{}
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	slog.Info("config loaded", "event", "test.startup", "analytics_api_key", cfg.AnalyticsAPIKey, "listen", cfg.ListenAddr)
	app, pool := newApp(t, func(d *httpapi.Deps) { d.AnalyticsAPIKeySet = cfg.AnalyticsAPIKey != "" })

	var bodies []string
	for _, r := range []struct{ method, path, body string }{
		{http.MethodPut, "/api/v1/admin/integrations/analytics", `{"provider":"plausible","site_id":"example.com","show_home_card":true}`},
		{http.MethodGet, "/api/v1/admin/integrations/analytics", ""},
		{http.MethodGet, "/api/v1/admin/integrations/analytics/status", ""},
		{http.MethodGet, "/api/v1/admin/integrations", ""},
		{http.MethodGet, "/api/public/v1/settings", ""},
	} {
		status, raw := request(t, app, r.method, r.path, adminToken, r.body)
		if status != http.StatusOK {
			t.Fatalf("%s %s = %d %s", r.method, r.path, status, raw)
		}
		bodies = append(bodies, string(raw))
	}
	for _, b := range bodies {
		if strings.Contains(b, key) {
			t.Fatalf("response leaks the API key: %s", b)
		}
	}
	if !strings.Contains(bodies[2], `"api_key_set":true`) {
		t.Fatalf("status = %s, want api_key_set true", bodies[2])
	}
	if strings.Contains(logs.String(), key) {
		t.Fatalf("log output leaks the API key: %s", logs.String())
	}

	rows, err := pool.Query(t.Context(), `SELECT table_name, column_name FROM information_schema.columns
		WHERE table_schema = 'public' AND data_type IN ('text', 'character varying', 'jsonb', 'json')`)
	if err != nil {
		t.Fatalf("list text columns: %v", err)
	}
	type column struct{ table, name string }
	var columns []column
	for rows.Next() {
		var c column
		if err := rows.Scan(&c.table, &c.name); err != nil {
			t.Fatalf("scan column: %v", err)
		}
		columns = append(columns, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatalf("list text columns: %v", err)
	}
	if len(columns) == 0 {
		t.Fatal("found no text columns to scan")
	}
	for _, c := range columns {
		query := fmt.Sprintf(`SELECT count(*) FROM %s WHERE %s::text LIKE '%%' || $1 || '%%'`,
			pgx.Identifier{c.table}.Sanitize(), pgx.Identifier{c.name}.Sanitize())
		var n int
		if err := pool.QueryRow(t.Context(), query, key).Scan(&n); err != nil {
			t.Fatalf("scan %s.%s: %v", c.table, c.name, err)
		}
		if n != 0 {
			t.Fatalf("%s.%s holds the API key in %d rows", c.table, c.name, n)
		}
	}
}
