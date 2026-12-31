package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"

	"gocms/api/internal/httpapi"
	"gocms/api/internal/logging"
	"gocms/api/internal/monitoring"

	"github.com/google/uuid"
)

func monitoringConnectionDeps(t *testing.T, d *httpapi.Deps) *monitoring.Store {
	t.Helper()
	store, err := monitoring.NewStore(d.Pool, "test session encryption key", true)
	if err != nil {
		t.Fatal(err)
	}
	d.MonitoringConnections = store
	return store
}

func TestMonitoringStatusIncludesTheStoredConnectionAndSource(t *testing.T) {
	var store *monitoring.Store
	app, _ := newApp(t, func(d *httpapi.Deps) {
		store = monitoringConnectionDeps(t, d)
	})

	status, body := request(t, app, http.MethodGet, "/api/v1/admin/monitoring", adminToken, "")
	if status != http.StatusOK {
		t.Fatalf("empty monitoring status = %d %s, want 200", status, body)
	}
	var empty struct {
		Data struct {
			Source     string                 `json:"source"`
			Connection *monitoring.Connection `json:"connection"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &empty); err != nil {
		t.Fatalf("decode empty status: %v", err)
	}
	if empty.Data.Source != "" || empty.Data.Connection != nil {
		t.Fatalf("empty status = %+v, want an empty source and null connection", empty.Data)
	}
	if !strings.Contains(string(body), `"connection":null`) {
		t.Fatalf("empty status omits the null connection: %s", body)
	}

	if _, err := store.Connect(t.Context(), monitoring.Input{
		Label: "Operations", Address: "https://otel.example.test", HeaderName: "x-api-key",
		Key: logging.Secret("stored-key-marker"), Logs: true, Metrics: false,
	}, uuid.Nil); err != nil {
		t.Fatalf("connect fixture: %v", err)
	}
	status, body = request(t, app, http.MethodGet, "/api/v1/admin/monitoring", adminToken, "")
	if status != http.StatusOK {
		t.Fatalf("stored monitoring status = %d %s, want 200", status, body)
	}
	var stored struct {
		Data struct {
			Source     string                 `json:"source"`
			Connection *monitoring.Connection `json:"connection"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &stored); err != nil {
		t.Fatalf("decode stored status: %v", err)
	}
	if stored.Data.Source != "admin" || stored.Data.Connection == nil {
		t.Fatalf("stored status = %+v, want source admin with the connection", stored.Data)
	}
	connection := stored.Data.Connection
	if connection.Label != "Operations" || connection.Key != "saved" || !connection.Logs || connection.Metrics || !connection.Enabled {
		t.Fatalf("connection = %+v, want the stored admin view with key saved", connection)
	}
	if strings.Contains(string(body), "stored-key-marker") {
		t.Fatalf("status answer contains the key: %s", body)
	}
}

func TestMonitoringStatusReportsTheEnvironmentSource(t *testing.T) {
	app, _ := newApp(t, func(d *httpapi.Deps) {
		monitoringConnectionDeps(t, d)
		d.MonitoringEnvironment = true
	})
	status, body := request(t, app, http.MethodGet, "/api/v1/admin/monitoring", adminToken, "")
	if status != http.StatusOK {
		t.Fatalf("environment monitoring status = %d %s, want 200", status, body)
	}
	var answer struct {
		Data struct {
			Source string `json:"source"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		t.Fatalf("decode environment status: %v", err)
	}
	if answer.Data.Source != "environment" {
		t.Fatalf("source = %q, want environment", answer.Data.Source)
	}
}

type fakeMonitoringConnectionTester struct {
	mu      sync.Mutex
	configs []logging.ExporterConfig
	result  logging.MonitoringTestResult
	err     error
}

func (f *fakeMonitoringConnectionTester) TestConnection(_ context.Context, config *logging.ExporterConfig) (logging.MonitoringTestResult, error) {
	f.mu.Lock()
	f.configs = append(f.configs, *config)
	f.mu.Unlock()
	if f.result == (logging.MonitoringTestResult{}) {
		return logging.MonitoringTestResult{Accepted: true}, f.err
	}
	return f.result, f.err
}

func (f *fakeMonitoringConnectionTester) calls() []logging.ExporterConfig {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]logging.ExporterConfig{}, f.configs...)
}

func TestConnectingAMonitoringServiceChecksThenStoresIt(t *testing.T) {
	tester := &fakeMonitoringConnectionTester{}
	app, pool := newApp(t, func(d *httpapi.Deps) {
		monitoringConnectionDeps(t, d)
		d.MonitoringConnectionTester = tester
	})

	body := `{"label":"Operations","address":"http://127.0.0.1:4318/","header_name":"x-api-key","key":"unique-put-key-marker","logs":true,"metrics":true}`
	status, raw := request(t, app, http.MethodPut, "/api/v1/admin/monitoring/connection", adminToken, body)
	if status != http.StatusOK {
		t.Fatalf("connect = %d %s, want 200", status, raw)
	}
	connection := dataOf[monitoring.Connection](t, raw)
	if connection.Label != "Operations" || connection.Address != "http://127.0.0.1:4318" || connection.HeaderName != "x-api-key" ||
		connection.Key != "saved" || !connection.Logs || !connection.Metrics || !connection.Enabled || connection.Restored {
		t.Fatalf("connection = %+v, want the normalized stored connection with key saved", connection)
	}
	if strings.Contains(string(raw), "unique-put-key-marker") {
		t.Fatalf("connect answer contains the key: %s", raw)
	}
	calls := tester.calls()
	if len(calls) != 1 {
		t.Fatalf("connection checks = %d, want 1", len(calls))
	}
	candidate := calls[0]
	if candidate.Address != "http://127.0.0.1:4318" || candidate.HeaderName != "x-api-key" || string(candidate.Key) != "unique-put-key-marker" ||
		!candidate.Logs || !candidate.Metrics || candidate.Transport == nil {
		t.Fatalf("candidate = %+v, want both signals checked once with the candidate key and transport", candidate)
	}

	rows := auditRows(t, pool)
	if len(rows) != 1 || rows[0].Action != "monitoring.connection_connect" || rows[0].ObjectKind != "monitoring" || rows[0].ObjectName != "Operations" {
		t.Fatalf("audit rows = %+v, want one monitoring connection connect row named by the label", rows)
	}
	forbidden := rows[0].Action + rows[0].ObjectKind + rows[0].ObjectID + rows[0].ObjectName
	if strings.Contains(forbidden, "unique-put-key-marker") || strings.Contains(forbidden, "127.0.0.1") || strings.Contains(forbidden, "x-api-key") {
		t.Fatalf("audit row holds connection details: %+v", rows[0])
	}
}

func TestReplacingAMonitoringConnectionVersionsAndReusesOnlyAnUnchangedKey(t *testing.T) {
	tester := &fakeMonitoringConnectionTester{}
	app, _ := newApp(t, func(d *httpapi.Deps) {
		monitoringConnectionDeps(t, d)
		d.MonitoringConnectionTester = tester
	})
	connect := `{"label":"Operations","address":"http://127.0.0.1:4318","header_name":"x-api-key","key":"first-key-marker","logs":true,"metrics":false}`
	status, raw := request(t, app, http.MethodPut, "/api/v1/admin/monitoring/connection", adminToken, connect)
	if status != http.StatusOK {
		t.Fatalf("connect = %d %s", status, raw)
	}
	first := dataOf[monitoring.Connection](t, raw)

	reuse := `{"label":"Operations renamed","address":"http://127.0.0.1:4318/","header_name":"x-api-key","logs":false,"metrics":true,"version":"` + first.Version.String() + `"}`
	status, raw = request(t, app, http.MethodPut, "/api/v1/admin/monitoring/connection", adminToken, reuse)
	if status != http.StatusOK {
		t.Fatalf("replace reusing the key = %d %s", status, raw)
	}
	reused := dataOf[monitoring.Connection](t, raw)
	if reused.Version == first.Version || reused.Label != "Operations renamed" || reused.Logs || !reused.Metrics {
		t.Fatalf("reused replacement = %+v, want a new version and changed settings", reused)
	}
	calls := tester.calls()
	if len(calls) != 2 || string(calls[1].Key) != "first-key-marker" {
		t.Fatalf("checks = %+v, want the second check to reuse the first key in memory only", calls)
	}

	missingKey := `{"label":"Operations","address":"http://127.0.0.1:4319","header_name":"x-api-key","logs":true,"metrics":false,"version":"` + reused.Version.String() + `"}`
	status, raw = request(t, app, http.MethodPut, "/api/v1/admin/monitoring/connection", adminToken, missingKey)
	if status != http.StatusUnprocessableEntity || !strings.Contains(string(raw), `"field":"key"`) {
		t.Fatalf("changed address without a key = %d %s, want 422 on key", status, raw)
	}
	if len(tester.calls()) != 2 {
		t.Fatalf("changed address without a key was checked with the service")
	}

	stale := `{"label":"Operations","address":"http://127.0.0.1:4318","header_name":"x-api-key","key":"second-key-marker","logs":true,"metrics":false,"version":"` + first.Version.String() + `"}`
	status, raw = request(t, app, http.MethodPut, "/api/v1/admin/monitoring/connection", adminToken, stale)
	if status != http.StatusConflict || !strings.Contains(string(raw), "changed since it was read") {
		t.Fatalf("stale replacement = %d %s, want 409 changed", status, raw)
	}
	if len(tester.calls()) != 2 {
		t.Fatalf("stale replacement was checked with the service")
	}

	replace := `{"label":"Operations","address":"http://127.0.0.1:4319","header_name":"x-api-key","key":"second-key-marker","logs":true,"metrics":false,"version":"` + reused.Version.String() + `"}`
	status, raw = request(t, app, http.MethodPut, "/api/v1/admin/monitoring/connection", adminToken, replace)
	if status != http.StatusOK {
		t.Fatalf("replacement = %d %s", status, raw)
	}
	replaced := dataOf[monitoring.Connection](t, raw)
	if replaced.Address != "http://127.0.0.1:4319" || replaced.Key != "saved" || !replaced.Enabled {
		t.Fatalf("replacement = %+v", replaced)
	}
	calls = tester.calls()
	if len(calls) != 3 || string(calls[2].Key) != "second-key-marker" {
		t.Fatalf("final checks = %+v, want the replacement key checked", calls)
	}
	if strings.Contains(string(raw), "second-key-marker") {
		t.Fatalf("replacement answer contains the key: %s", raw)
	}
}
