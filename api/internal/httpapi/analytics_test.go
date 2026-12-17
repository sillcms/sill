package httpapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"gocms/api/internal/httpapi"
	"gocms/api/internal/logging"
	"gocms/api/internal/settings"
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

// With the page cache on, the public settings carry the analytics script
// settings from the in-memory snapshot, so visitor requests add no query.
func TestPublicAnalyticsServedFromSettingsCache(t *testing.T) {
	pool := testdb.Open(t)
	store := settings.NewStore(pool, &testdb.Notifier{})
	plausible := settings.AnalyticsProviderPlausible
	if _, err := store.PutAnalytics(t.Context(), settings.AnalyticsInput{Provider: &plausible, SiteID: "example.com"}); err != nil {
		t.Fatalf("put analytics: %v", err)
	}
	source := &countingSource{inner: store}
	cache, err := settings.NewCache(t.Context(), source)
	if err != nil {
		t.Fatalf("new cache: %v", err)
	}
	app, _ := newApp(t, func(d *httpapi.Deps) { d.SiteSettings = cache; d.SettingsCache = cache })
	for range 10 {
		status, raw := request(t, app, http.MethodGet, "/api/public/v1/settings", "", "")
		if status != http.StatusOK || !strings.Contains(string(raw), `"analytics":{"provider":"plausible","site_id":"example.com"}`) {
			t.Fatalf("public settings = %d %s, want the analytics script settings", status, raw)
		}
	}
	if got := source.reads.Load(); got != 1 {
		t.Fatalf("settings store read %d times, want 1 (the cache load only)", got)
	}
}

// The API key is configuration only: no response and no table holds it.
func TestAnalyticsAPIKeyNeverStoredOrReturned(t *testing.T) {
	const key = "pm-check-key-123"
	cfgKey := logging.Secret(key)
	app, pool := newApp(t, func(d *httpapi.Deps) { d.AnalyticsAPIKeySet = cfgKey != "" })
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
	var dump string
	if err := pool.QueryRow(t.Context(), `SELECT concat_ws(' ', (SELECT row_to_json(s)::text FROM site_settings s),
		(SELECT string_agg(row_to_json(i)::text, ' ') FROM integrations i))`).Scan(&dump); err != nil {
		t.Fatalf("read rows: %v", err)
	}
	if strings.Contains(dump, key) || !strings.Contains(dump, "example.com") {
		t.Fatalf("stored rows = %s, want the site id and no key", dump)
	}
}
