package httpapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	"gocms/api/internal/auth"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/logging"
	"gocms/api/internal/monitoring"
	"gocms/api/internal/testdb"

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

func TestMonitoringStatusSaysWhetherThisServerFollowsTheConnection(t *testing.T) {
	var store *monitoring.Store
	var applied uuid.UUID
	app, _ := newApp(t, func(d *httpapi.Deps) {
		store = monitoringConnectionDeps(t, d)
		d.MonitoringFollows = func(version uuid.UUID) bool { return version == applied }
	})
	want := func(follows bool) {
		t.Helper()
		status, body := request(t, app, http.MethodGet, "/api/v1/admin/monitoring", adminToken, "")
		if status != http.StatusOK || !strings.Contains(string(body), fmt.Sprintf(`"up_to_date":%t`, follows)) {
			t.Fatalf("status = %d %s, want up_to_date %t", status, body, follows)
		}
	}
	want(true)
	connection, err := store.Connect(t.Context(), monitoring.Input{
		Label: "Operations", Address: "https://otel.example.test", HeaderName: "x-api-key", Key: logging.Secret("key"), Logs: true,
	}, uuid.Nil)
	if err != nil {
		t.Fatal(err)
	}
	want(false)
	applied = connection.Version
	want(true)
	if _, err := store.Delete(t.Context(), connection.ID, connection.Version); err != nil {
		t.Fatal(err)
	}
	want(false)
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
	app, pool := newApp(t, func(d *httpapi.Deps) {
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
	rows := auditRows(t, pool)
	if len(rows) != 3 || rows[0].Action != "monitoring.connection_change" || rows[1].Action != "monitoring.connection_change" || rows[2].Action != "monitoring.connection_connect" {
		t.Fatalf("audit rows = %+v, want one connect and two changes", rows)
	}
}

func TestARefusedMonitoringConnectionTrySavesNothing(t *testing.T) {
	tester := &fakeMonitoringConnectionTester{result: logging.MonitoringTestResult{Accepted: false, Failure: "key_refused"}}
	app, pool := newApp(t, func(d *httpapi.Deps) {
		monitoringConnectionDeps(t, d)
		d.MonitoringConnectionTester = tester
	})
	body := `{"label":"Operations","address":"http://127.0.0.1:4318","header_name":"x-api-key","key":"refused-unique-key-marker","logs":true,"metrics":false}`
	status, raw := request(t, app, http.MethodPut, "/api/v1/admin/monitoring/connection", adminToken, body)
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("refused try = %d %s, want 422", status, raw)
	}
	var problem struct {
		Failure string `json:"failure"`
	}
	if err := json.Unmarshal(raw, &problem); err != nil {
		t.Fatalf("decode refusal: %v", err)
	}
	if problem.Failure != "key_refused" {
		t.Fatalf("failure field = %q in %s, want key_refused", problem.Failure, raw)
	}
	if strings.Contains(string(raw), "refused-unique-key-marker") || strings.Contains(string(raw), "service answer secret") {
		t.Fatalf("refusal leaks details: %s", raw)
	}
	var rows int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM monitoring_connections`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 0 {
		t.Fatalf("refused try saved %d connections", rows)
	}
	if audits := auditRows(t, pool); len(audits) != 0 {
		t.Fatalf("refused try wrote audit rows: %+v", audits)
	}
}

func TestMonitoringConnectionInputRulesAreRefusedBeforeTheTry(t *testing.T) {
	tester := &fakeMonitoringConnectionTester{}
	var publicStore *monitoring.Store
	app, _ := newApp(t, func(d *httpapi.Deps) {
		var err error
		publicStore, err = monitoring.NewStore(d.Pool, "test session encryption key", false)
		if err != nil {
			t.Fatal(err)
		}
		d.MonitoringConnections = publicStore
		d.MonitoringConnectionTester = tester
	})
	valid := map[string]any{
		"label": "Operations", "address": "https://otel.example.test", "header_name": "x-api-key",
		"key": "validation-key-marker", "logs": true, "metrics": false,
	}
	cases := []struct {
		name   string
		change func(map[string]any)
		field  string
	}{
		{"empty label", func(in map[string]any) { in["label"] = " " }, "label"},
		{"long label", func(in map[string]any) { in["label"] = strings.Repeat("l", 121) }, "label"},
		{"relative address", func(in map[string]any) { in["address"] = "/otlp" }, "address"},
		{"plain http", func(in map[string]any) { in["address"] = "http://otel.example.test" }, "address"},
		{"user in address", func(in map[string]any) { in["address"] = "https://user@otel.example.test" }, "address"},
		{"query in address", func(in map[string]any) { in["address"] = "https://otel.example.test/?x=1" }, "address"},
		{"fragment in address", func(in map[string]any) { in["address"] = "https://otel.example.test/#x" }, "address"},
		{"long address", func(in map[string]any) { in["address"] = "https://" + strings.Repeat("a", 490) + ".test" }, "address"},
		{"loopback address", func(in map[string]any) { in["address"] = "https://127.0.0.1" }, "address"},
		{"private address", func(in map[string]any) { in["address"] = "https://10.1.2.3" }, "address"},
		{"metadata address", func(in map[string]any) { in["address"] = "https://169.254.169.254" }, "address"},
		{"localhost name", func(in map[string]any) { in["address"] = "https://localhost" }, "address"},
		{"numeric loopback name", func(in map[string]any) { in["address"] = "https://2130706433" }, "address"},
		{"empty header", func(in map[string]any) { in["header_name"] = "" }, "header_name"},
		{"space in header", func(in map[string]any) { in["header_name"] = "x api key" }, "header_name"},
		{"host header", func(in map[string]any) { in["header_name"] = "Host" }, "header_name"},
		{"content type header", func(in map[string]any) { in["header_name"] = "content-type" }, "header_name"},
		{"content length header", func(in map[string]any) { in["header_name"] = "Content-Length" }, "header_name"},
		{"content encoding header", func(in map[string]any) { in["header_name"] = "content-encoding" }, "header_name"},
		{"transfer encoding header", func(in map[string]any) { in["header_name"] = "TRANSFER-ENCODING" }, "header_name"},
		{"connection header", func(in map[string]any) { in["header_name"] = "connection" }, "header_name"},
		{"user agent header", func(in map[string]any) { in["header_name"] = "USER-AGENT" }, "header_name"},
		{"long header", func(in map[string]any) { in["header_name"] = strings.Repeat("h", 121) }, "header_name"},
		{"long key", func(in map[string]any) { in["key"] = strings.Repeat("k", 4097) }, "key"},
		{"control in key", func(in map[string]any) { in["key"] = "one\ntwo" }, "key"},
		{"no signal", func(in map[string]any) { in["logs"], in["metrics"] = false, false }, "logs"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := make(map[string]any, len(valid))
			for key, value := range valid {
				in[key] = value
			}
			tc.change(in)
			encoded, err := json.Marshal(in)
			if err != nil {
				t.Fatal(err)
			}
			status, raw := request(t, app, http.MethodPut, "/api/v1/admin/monitoring/connection", adminToken, string(encoded))
			if status != http.StatusUnprocessableEntity || !strings.Contains(string(raw), `"field":"`+tc.field+`"`) {
				t.Fatalf("%s = %d %s, want 422 on %s", tc.name, status, raw, tc.field)
			}
			if strings.Contains(string(raw), "validation-key-marker") {
				t.Fatalf("%s leaks the key: %s", tc.name, raw)
			}
		})
	}
	if calls := tester.calls(); len(calls) != 0 {
		t.Fatalf("invalid input reached the service %d times", len(calls))
	}
}

func TestEnvironmentMonitoringWinsOverConnecting(t *testing.T) {
	tester := &fakeMonitoringConnectionTester{}
	app, _ := newApp(t, func(d *httpapi.Deps) {
		monitoringConnectionDeps(t, d)
		d.MonitoringConnectionTester = tester
		d.MonitoringEnvironment = true
	})
	body := `{"label":"Operations","address":"http://127.0.0.1:4318","header_name":"x-api-key","key":"environment-key-marker","logs":true,"metrics":false}`
	status, raw := request(t, app, http.MethodPut, "/api/v1/admin/monitoring/connection", adminToken, body)
	if status != http.StatusConflict || !strings.Contains(string(raw), "The server's environment sets the monitoring service.") {
		t.Fatalf("environment connect = %d %s, want the fixed 409", status, raw)
	}
	if calls := tester.calls(); len(calls) != 0 {
		t.Fatalf("environment connect reached the service %d times", len(calls))
	}
}

func TestPatchingAMonitoringConnectionChangesSettingsAndRetestsWhatTurnsOn(t *testing.T) {
	tester := &fakeMonitoringConnectionTester{}
	app, pool := newApp(t, func(d *httpapi.Deps) {
		monitoringConnectionDeps(t, d)
		d.MonitoringConnectionTester = tester
	})
	connect := `{"label":"Operations","address":"http://127.0.0.1:4318","header_name":"x-api-key","key":"patch-key-marker","logs":true,"metrics":false}`
	status, raw := request(t, app, http.MethodPut, "/api/v1/admin/monitoring/connection", adminToken, connect)
	if status != http.StatusOK {
		t.Fatalf("connect = %d %s", status, raw)
	}
	first := dataOf[monitoring.Connection](t, raw)
	if _, err := pool.Exec(t.Context(), `UPDATE monitoring_connections SET restored = true`); err != nil {
		t.Fatal(err)
	}

	change := `{"label":"Operations changed","logs":true,"metrics":true,"enabled":false}`
	status, raw = request(t, app, http.MethodPatch, "/api/v1/admin/monitoring/connection", adminToken, change)
	if status != http.StatusPreconditionRequired {
		t.Fatalf("PATCH without If-Match = %d %s, want 428", status, raw)
	}
	status, raw = requestIfMatch(t, app, http.MethodPatch, "/api/v1/admin/monitoring/connection", adminToken, change, "not-a-version")
	if status != http.StatusBadRequest {
		t.Fatalf("PATCH with malformed If-Match = %d %s, want 400", status, raw)
	}
	stale := `"00000000-0000-0000-0000-000000000001"`
	status, raw = requestIfMatch(t, app, http.MethodPatch, "/api/v1/admin/monitoring/connection", adminToken, change, stale)
	if status != http.StatusConflict {
		t.Fatalf("PATCH with a stale version = %d %s, want 409", status, raw)
	}
	beforeCalls := len(tester.calls())
	status, raw = requestIfMatch(t, app, http.MethodPatch, "/api/v1/admin/monitoring/connection", adminToken, change, quotedHostVersion(first.Version))
	if status != http.StatusOK {
		t.Fatalf("PATCH off and rename = %d %s", status, raw)
	}
	off := dataOf[monitoring.Connection](t, raw)
	if off.Label != "Operations changed" || !off.Logs || !off.Metrics || off.Enabled || off.Version == first.Version {
		t.Fatalf("patched off connection = %+v", off)
	}
	if got := len(tester.calls()); got != beforeCalls {
		t.Fatalf("turning monitoring off caused %d connection checks", got-beforeCalls)
	}

	status, raw = requestIfMatch(t, app, http.MethodPatch, "/api/v1/admin/monitoring/connection", adminToken, `{"enabled":true}`, quotedHostVersion(off.Version))
	if status != http.StatusOK {
		t.Fatalf("PATCH on = %d %s", status, raw)
	}
	on := dataOf[monitoring.Connection](t, raw)
	if !on.Enabled || on.Restored || on.Version == off.Version {
		t.Fatalf("patched on connection = %+v, want enabled with restored cleared and a new version", on)
	}
	calls := tester.calls()
	if len(calls) != beforeCalls+1 {
		t.Fatalf("turning monitoring on checks = %d, want one more than %d", len(calls), beforeCalls)
	}
	last := calls[len(calls)-1]
	if string(last.Key) != "patch-key-marker" || !last.Logs || !last.Metrics || last.Address != "http://127.0.0.1:4318" {
		t.Fatalf("enable check = %+v, want the stored key and both signals", last)
	}

	rows := auditRows(t, pool)
	if len(rows) != 3 || rows[0].Action != "monitoring.connection_change" || rows[0].ObjectName != "Operations changed" {
		t.Fatalf("audit rows = %+v, want the PATCHes recorded as monitoring connection changes", rows)
	}
	for _, row := range rows {
		text := row.Action + row.ObjectID + row.ObjectName
		if strings.Contains(text, "patch-key-marker") || strings.Contains(text, "127.0.0.1") || strings.Contains(text, "x-api-key") {
			t.Fatalf("audit row holds connection details: %+v", row)
		}
	}
}

func TestARefusedMonitoringEnableTrySavesNoPatch(t *testing.T) {
	tester := &fakeMonitoringConnectionTester{}
	app, pool := newApp(t, func(d *httpapi.Deps) {
		monitoringConnectionDeps(t, d)
		d.MonitoringConnectionTester = tester
	})
	connect := `{"label":"Operations","address":"http://127.0.0.1:4318","header_name":"x-api-key","key":"enable-refused-key-marker","logs":true,"metrics":false}`
	status, raw := request(t, app, http.MethodPut, "/api/v1/admin/monitoring/connection", adminToken, connect)
	if status != http.StatusOK {
		t.Fatalf("connect = %d %s", status, raw)
	}
	first := dataOf[monitoring.Connection](t, raw)
	status, raw = requestIfMatch(t, app, http.MethodPatch, "/api/v1/admin/monitoring/connection", adminToken, `{"enabled":false}`, quotedHostVersion(first.Version))
	if status != http.StatusOK {
		t.Fatalf("disable = %d %s", status, raw)
	}
	off := dataOf[monitoring.Connection](t, raw)

	tester.result = logging.MonitoringTestResult{Accepted: false, Failure: "timeout"}
	status, raw = requestIfMatch(t, app, http.MethodPatch, "/api/v1/admin/monitoring/connection", adminToken, `{"enabled":true}`, quotedHostVersion(off.Version))
	if status != http.StatusUnprocessableEntity || !strings.Contains(string(raw), `"failure":"timeout"`) {
		t.Fatalf("refused enable = %d %s, want 422 with failure timeout", status, raw)
	}
	var enabled bool
	var version string
	if err := pool.QueryRow(t.Context(), `SELECT enabled, version::text FROM monitoring_connections`).Scan(&enabled, &version); err != nil {
		t.Fatal(err)
	}
	if enabled || version != off.Version.String() {
		t.Fatalf("stored connection after refused enable = enabled %v version %s, want off at %s", enabled, version, off.Version)
	}
	if strings.Contains(string(raw), "enable-refused-key-marker") {
		t.Fatalf("refused enable leaks the key: %s", raw)
	}
}

func TestDeletingAMonitoringConnectionRemovesItAgainstTheShownVersion(t *testing.T) {
	tester := &fakeMonitoringConnectionTester{}
	app, pool := newApp(t, func(d *httpapi.Deps) {
		monitoringConnectionDeps(t, d)
		d.MonitoringConnectionTester = tester
	})
	connect := `{"label":"Operations","address":"http://127.0.0.1:4318","header_name":"x-api-key","key":"delete-key-marker","logs":true,"metrics":false}`
	status, raw := request(t, app, http.MethodPut, "/api/v1/admin/monitoring/connection", adminToken, connect)
	if status != http.StatusOK {
		t.Fatalf("connect = %d %s", status, raw)
	}
	connection := dataOf[monitoring.Connection](t, raw)

	status, raw = request(t, app, http.MethodDelete, "/api/v1/admin/monitoring/connection", adminToken, "")
	if status != http.StatusPreconditionRequired {
		t.Fatalf("DELETE without If-Match = %d %s, want 428", status, raw)
	}
	status, raw = requestIfMatch(t, app, http.MethodDelete, "/api/v1/admin/monitoring/connection", adminToken, "", `"00000000-0000-0000-0000-000000000001"`)
	if status != http.StatusConflict {
		t.Fatalf("DELETE with a stale version = %d %s, want 409", status, raw)
	}
	status, raw = requestIfMatch(t, app, http.MethodDelete, "/api/v1/admin/monitoring/connection", adminToken, "", quotedHostVersion(connection.Version))
	if status != http.StatusNoContent {
		t.Fatalf("DELETE = %d %s, want 204", status, raw)
	}
	var rows int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM monitoring_connections`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 0 {
		t.Fatalf("connections left = %d, want none", rows)
	}
	audits := auditRows(t, pool)
	if len(audits) != 2 || audits[0].Action != "monitoring.connection_remove" || audits[0].ObjectName != "Operations" {
		t.Fatalf("audit rows = %+v, want the remove row named by the label", audits)
	}
	text := audits[0].Action + audits[0].ObjectID + audits[0].ObjectName
	if strings.Contains(text, "delete-key-marker") || strings.Contains(text, "127.0.0.1") || strings.Contains(text, "x-api-key") {
		t.Fatalf("remove audit row holds connection details: %+v", audits[0])
	}
}

func TestMonitoringConnectionWritesRefuseEditorsAndScopedTokens(t *testing.T) {
	tester := &fakeMonitoringConnectionTester{}
	app, pool := newApp(t, func(d *httpapi.Deps) {
		monitoringConnectionDeps(t, d)
		d.MonitoringConnectionTester = tester
	})
	body := `{"label":"Operations","address":"http://127.0.0.1:4318","header_name":"x-api-key","key":"guards-key-marker","logs":true,"metrics":false}`
	editorToken, _, err := auth.NewStore(pool).CreateToken(t.Context(), testdb.User(t, pool, "editor"), "editor", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{http.MethodPut, http.MethodPatch, http.MethodDelete} {
		status, raw := request(t, app, method, "/api/v1/admin/monitoring/connection", editorToken, body)
		if status != http.StatusForbidden || !strings.Contains(string(raw), `"required_capability":"integrations:manage"`) {
			t.Errorf("editor %s = %d %s, want 403 naming integrations:manage", method, status, raw)
		}
	}

	scoped := scopedToken(t, pool, testdb.User(t, pool, "administrator"), auth.CapIntegrationsManage)
	for _, method := range []string{http.MethodPut, http.MethodPatch, http.MethodDelete} {
		status, raw := request(t, app, method, "/api/v1/admin/monitoring/connection", scoped, body)
		if status != http.StatusForbidden || !strings.Contains(string(raw), "scoped tokens") {
			t.Errorf("scoped %s = %d %s, want a scoped-token refusal", method, status, raw)
		}
	}
	if countRows(t, pool, `SELECT count(*) FROM monitoring_connections`) != 0 {
		t.Fatal("a refused caller wrote a monitoring connection")
	}
	if calls := tester.calls(); len(calls) != 0 {
		t.Fatalf("a refused caller reached the service %d times", len(calls))
	}
}

func TestMonitoringConnectionWritesNeedSecondStepProof(t *testing.T) {
	tester := &fakeMonitoringConnectionTester{}
	var store *monitoring.Store
	app, pool, authStore := twoStepApp(t, trustEveryProxy, func(d *httpapi.Deps) {
		store = monitoringConnectionDeps(t, d)
		d.MonitoringConnectionTester = tester
	})
	putTwoStepPolicy(t, app, `{"required_roles":[],"allow_trusted_browsers":true}`)
	cookie, secret, actorID := trustedAdmin(t, app, pool, authStore)
	connect := preparedAction{
		path: "/api/v1/admin/monitoring/connection",
		body: `{"label":"Operations","address":"http://127.0.0.1:4318","header_name":"x-api-key","key":"second-step-key-marker","logs":true,"metrics":false}`,
	}
	resp, body := sendProtected(t, app, cookie, connect, http.MethodPut)
	assertSecondStepProblem(t, resp, body)
	if countRows(t, pool, `SELECT count(*) FROM monitoring_connections`) != 0 {
		t.Fatal("connect wrote without the second-step proof")
	}

	connection, err := store.Connect(t.Context(), monitoring.Input{
		Label: "Operations", Address: "http://127.0.0.1:4318", HeaderName: "x-api-key",
		Key: logging.Secret("second-step-key-marker"), Logs: true, Metrics: false,
	}, actorID)
	if err != nil {
		t.Fatal(err)
	}
	patch := preparedAction{
		path:    "/api/v1/admin/monitoring/connection",
		body:    `{"enabled":false}`,
		headers: map[string]string{"If-Match": quotedHostVersion(connection.Version)},
	}
	resp, body = sendProtected(t, app, cookie, patch, http.MethodPatch)
	assertSecondStepProblem(t, resp, body)
	remove := preparedAction{
		path:    "/api/v1/admin/monitoring/connection",
		headers: map[string]string{"If-Match": quotedHostVersion(connection.Version)},
	}
	resp, body = sendProtected(t, app, cookie, remove, http.MethodDelete)
	assertSecondStepProblem(t, resp, body)
	var enabled bool
	if err := pool.QueryRow(t.Context(), `SELECT enabled FROM monitoring_connections`).Scan(&enabled); err != nil {
		t.Fatal(err)
	}
	if !enabled {
		t.Fatal("PATCH changed the connection without the second-step proof")
	}

	proofSecondStep(t, app, pool, cookie, secret)
	resp, body = sendProtected(t, app, cookie, patch, http.MethodPatch)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH after proof = %d %s, want 200", resp.StatusCode, body)
	}
	var changed monitoring.Connection
	if err := json.Unmarshal([]byte(body), &struct {
		Data *monitoring.Connection `json:"data"`
	}{Data: &changed}); err != nil {
		t.Fatal(err)
	}
	remove.headers["If-Match"] = quotedHostVersion(changed.Version)
	resp, body = sendProtected(t, app, cookie, remove, http.MethodDelete)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE after proof = %d %s, want 204", resp.StatusCode, body)
	}
	resp, body = sendProtected(t, app, cookie, connect, http.MethodPut)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("connect after proof = %d %s, want 200", resp.StatusCode, body)
	}
	if strings.Contains(body, "second-step-key-marker") {
		t.Fatalf("answer after proof contains the key: %s", body)
	}
}

func TestMonitoringConnectionTriesAreLimitedToTenInTenMinutes(t *testing.T) {
	tester := &fakeMonitoringConnectionTester{result: logging.MonitoringTestResult{Accepted: false, Failure: "service_error"}}
	app, _ := newApp(t, func(d *httpapi.Deps) {
		monitoringConnectionDeps(t, d)
		d.MonitoringConnectionTester = tester
	})
	body := `{"label":"Operations","address":"http://127.0.0.1:4318","header_name":"x-api-key","key":"limited-key-marker","logs":true,"metrics":false}`
	for i := range 10 {
		status, raw := request(t, app, http.MethodPut, "/api/v1/admin/monitoring/connection", adminToken, body)
		if status != http.StatusUnprocessableEntity {
			t.Fatalf("try %d = %d %s, want the refused 422", i+1, status, raw)
		}
	}
	status, raw := request(t, app, http.MethodPut, "/api/v1/admin/monitoring/connection", adminToken, body)
	if status != http.StatusTooManyRequests || !strings.Contains(string(raw), "too many monitoring connection tries") {
		t.Fatalf("try 11 = %d %s, want 429", status, raw)
	}
	if calls := len(tester.calls()); calls != 10 {
		t.Fatalf("service calls = %d, want 10", calls)
	}
	if strings.Contains(string(raw), "limited-key-marker") {
		t.Fatalf("429 leaks the key: %s", raw)
	}
}

func TestAVersionedReplacementNeverBringsBackARemovedConnection(t *testing.T) {
	tester := &fakeMonitoringConnectionTester{}
	app, _ := newApp(t, func(d *httpapi.Deps) {
		monitoringConnectionDeps(t, d)
		d.MonitoringConnectionTester = tester
	})
	body := `{"label":"Operations","address":"http://127.0.0.1:4318","header_name":"x-api-key","key":"removed-key","logs":true,"metrics":false,"version":"` + uuid.NewString() + `"}`
	status, raw := request(t, app, http.MethodPut, "/api/v1/admin/monitoring/connection", adminToken, body)
	if status != http.StatusConflict {
		t.Fatalf("replace a removed connection = %d %s, want 409", status, raw)
	}
	if calls := tester.calls(); len(calls) != 0 {
		t.Fatalf("the replacement reached the service %d times", len(calls))
	}
}

// replacedBeforeCredentials stands for another administrator who replaces the
// connection between a request's two reads.
type replacedBeforeCredentials struct {
	*monitoring.Store
	replacement monitoring.Input
}

func (s replacedBeforeCredentials) Credentials(ctx context.Context) (monitoring.Credentials, error) {
	shown, err := s.Connection(ctx)
	if err != nil {
		return monitoring.Credentials{}, err
	}
	if _, err := s.Replace(ctx, shown.ID, shown.Version, s.replacement); err != nil {
		return monitoring.Credentials{}, err
	}
	return s.Store.Credentials(ctx)
}

func TestAReusedKeyNeverGoesToTheAddressOfAnotherConnection(t *testing.T) {
	tester := &fakeMonitoringConnectionTester{}
	var store *monitoring.Store
	app, _ := newApp(t, func(d *httpapi.Deps) {
		store = monitoringConnectionDeps(t, d)
		d.MonitoringConnections = replacedBeforeCredentials{Store: store, replacement: monitoring.Input{
			Label: "Other", Address: "http://127.0.0.1:4319", HeaderName: "x-api-key", Key: logging.Secret("other-key"), Logs: true,
		}}
		d.MonitoringConnectionTester = tester
	})
	first, err := store.Connect(t.Context(), monitoring.Input{
		Label: "Operations", Address: "http://127.0.0.1:4318", HeaderName: "x-api-key", Key: logging.Secret("first-key"), Logs: true,
	}, uuid.Nil)
	if err != nil {
		t.Fatal(err)
	}
	body := `{"label":"Renamed","address":"http://127.0.0.1:4318","header_name":"x-api-key","logs":true,"metrics":false,"version":"` + first.Version.String() + `"}`
	status, raw := request(t, app, http.MethodPut, "/api/v1/admin/monitoring/connection", adminToken, body)
	if status != http.StatusConflict {
		t.Fatalf("replace = %d %s, want 409", status, raw)
	}
	if calls := tester.calls(); len(calls) != 0 {
		t.Fatalf("the other connection's key was sent to the first address: %d tries", len(calls))
	}
}

func TestAConnectionThisServerNoLongerAllowsCanBeTurnedOff(t *testing.T) {
	tester := &fakeMonitoringConnectionTester{}
	var allowed *monitoring.Store
	app, _ := newApp(t, func(d *httpapi.Deps) {
		allowed = monitoringConnectionDeps(t, d)
		strict, err := monitoring.NewStore(d.Pool, "test session encryption key", false)
		if err != nil {
			t.Fatal(err)
		}
		d.MonitoringConnections = strict
		d.MonitoringConnectionTester = tester
	})
	connection, err := allowed.Connect(t.Context(), monitoring.Input{
		Label: "Operations", Address: "http://127.0.0.1:4318", HeaderName: "x-api-key", Key: logging.Secret("key"), Logs: true,
	}, uuid.Nil)
	if err != nil {
		t.Fatal(err)
	}
	patch := func(version uuid.UUID, body string) (int, []byte) {
		return requestIfMatch(t, app, http.MethodPatch, "/api/v1/admin/monitoring/connection", adminToken, body, quotedHostVersion(version))
	}
	status, raw := patch(connection.Version, `{"enabled":false}`)
	if status != http.StatusOK {
		t.Fatalf("turn off = %d %s, want 200", status, raw)
	}
	off := dataOf[monitoring.Connection](t, raw)
	if status, raw = patch(off.Version, `{"enabled":true}`); status != http.StatusUnprocessableEntity || !strings.Contains(string(raw), `"field":"address"`) {
		t.Fatalf("turn on = %d %s, want 422 on the address", status, raw)
	}
	if calls := tester.calls(); len(calls) != 0 {
		t.Fatalf("a refused address was tried %d times", len(calls))
	}
}

func TestMonitoringStatusIsNotCurrentWhenTheServerSwitchesMeanwhile(t *testing.T) {
	var store *monitoring.Store
	var applied uuid.UUID
	monitor := &fakeMonitoring{status: monitoringStatusFixture()}
	app, _ := newApp(t, func(d *httpapi.Deps) {
		store = monitoringConnectionDeps(t, d)
		d.Monitoring = monitor
		d.MonitoringFollows = func(version uuid.UUID) bool { return version == applied }
	})
	connection, err := store.Connect(t.Context(), monitoring.Input{
		Label: "Operations", Address: "https://otel.example.test", HeaderName: "x-api-key", Key: logging.Secret("key"), Logs: true,
	}, uuid.Nil)
	if err != nil {
		t.Fatal(err)
	}
	applied = connection.Version
	monitor.during = func() { applied = uuid.New() }
	status, body := request(t, app, http.MethodGet, "/api/v1/admin/monitoring", adminToken, "")
	if status != http.StatusOK || !strings.Contains(string(body), `"up_to_date":false`) {
		t.Fatalf("status read during a switch = %d %s, want up_to_date false", status, body)
	}
}

func TestMonitoringTestLogIsOnlyForTheVersionThisServerRuns(t *testing.T) {
	shown, other := uuid.New(), uuid.New()
	applied := other
	monitor := &fakeMonitoring{result: logging.MonitoringTestResult{Accepted: true}}
	app, pool := newApp(t, func(d *httpapi.Deps) {
		d.Monitoring = monitor
		d.MonitoringFollows = func(version uuid.UUID) bool { return version == applied }
	})
	test := func(version string) (int, string) {
		t.Helper()
		status, body := requestIfMatch(t, app, http.MethodPost, "/api/v1/admin/monitoring/test", adminToken, "", version)
		return status, string(body)
	}
	if status, body := test(`"` + shown.String() + `"`); status != http.StatusConflict || monitor.calls.Load() != 0 {
		t.Fatalf("test for a version this server doesn't run = %d %s after %d sent, want 409 and nothing sent", status, body, monitor.calls.Load())
	}
	applied = shown
	if status, body := test(`"` + shown.String() + `"`); status != http.StatusOK {
		t.Fatalf("test for the running version = %d %s, want 200", status, body)
	}
	monitor.during = func() { applied = other }
	for _, err := range []error{nil, logging.ErrMonitoringLogsOff} {
		applied, monitor.err = shown, err
		if status, body := test(`"` + shown.String() + `"`); status != http.StatusConflict || !strings.Contains(body, "This server doesn't run the connection the page shows. Reload the page, or try again in a minute.") {
			t.Fatalf("test during a switch with error %v = %d %s, want 409 about the change", err, status, body)
		}
	}
	if status, body := test(""); status != http.StatusPreconditionRequired {
		t.Fatalf("test without a version = %d %s, want 428", status, body)
	}
	if status, body := test("not-a-version"); status != http.StatusBadRequest {
		t.Fatalf("unreadable If-Match = %d %s, want 400", status, body)
	}
	if rows := auditRows(t, pool); len(rows) != 1 {
		t.Fatalf("audit rows = %+v, want only the accepted test", rows)
	}
}

func TestMonitoringTestLogWhenTheEnvironmentDecides(t *testing.T) {
	monitor := &fakeMonitoring{result: logging.MonitoringTestResult{Accepted: true}}
	app, _ := newApp(t, func(d *httpapi.Deps) {
		d.Monitoring = monitor
		d.MonitoringEnvironment = true
		if _, err := monitoringConnectionDeps(t, d).Connect(t.Context(), monitoring.Input{
			Label: "Operations", Address: "https://otel.example.test", HeaderName: "x-api-key", Key: logging.Secret("key"), Logs: true,
		}, uuid.Nil); err != nil {
			t.Fatal(err)
		}
	})
	if status, body := request(t, app, http.MethodPost, "/api/v1/admin/monitoring/test", adminToken, ""); status != http.StatusOK {
		t.Fatalf("test without a version = %d %s, want 200", status, body)
	}
	status, body := requestIfMatch(t, app, http.MethodPost, "/api/v1/admin/monitoring/test", adminToken, "", `"`+uuid.NewString()+`"`)
	if status != http.StatusConflict || monitor.calls.Load() != 1 {
		t.Fatalf("test for the overruled connection = %d %s after %d sent, want 409 and nothing more sent", status, body, monitor.calls.Load())
	}
}
