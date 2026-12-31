package httpapi_test

import (
	"encoding/json"
	"net/http"
	"strings"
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
