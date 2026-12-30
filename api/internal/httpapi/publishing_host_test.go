package httpapi_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"gocms/api/internal/deploy"
)

type publishingStatus struct {
	Connected   bool                    `json:"connected"`
	Environment *deploy.HostEnvironment `json:"environment"`
	Connection  *deploy.HostConnection  `json:"connection"`
}

type publishingTestResult struct {
	OK       bool                 `json:"ok"`
	Projects []deploy.HostProject `json:"projects"`
}

func TestPublishingHostConnectsOnlyAfterTheHostAcceptsTheKey(t *testing.T) {
	app, pool := newApp(t)

	status, body := request(t, app, http.MethodGet, "/api/v1/admin/integrations/publishing", adminToken, "")
	if status != http.StatusOK {
		t.Fatalf("empty status = %d %s", status, body)
	}
	empty := dataOf[publishingStatus](t, body)
	if empty.Connected || empty.Connection != nil {
		t.Fatalf("empty status = %+v, want nothing connected", empty)
	}

	check := `{"kind":"cloudflare","key":"bad-key","account_id":"acct-1"}`
	status, body = request(t, app, http.MethodPost, "/api/v1/admin/integrations/publishing/test", adminToken, check)
	if status != http.StatusUnprocessableEntity || !strings.Contains(string(body), `"field":"key"`) {
		t.Fatalf("bad key check = %d %s, want 422 on key", status, body)
	}

	check = `{"kind":"cloudflare","key":"good-key","account_id":"acct-1"}`
	status, body = request(t, app, http.MethodPost, "/api/v1/admin/integrations/publishing/test", adminToken, check)
	if status != http.StatusOK {
		t.Fatalf("key check = %d %s", status, body)
	}
	tested := dataOf[publishingTestResult](t, body)
	if !tested.OK || len(tested.Projects) != 1 || tested.Projects[0].Name != "site" {
		t.Fatalf("key check result = %+v, want the host's site project", tested)
	}
	if countRows(t, pool, `SELECT count(*) FROM host_connections`) != 0 {
		t.Fatal("checking a key stored it")
	}

	connect := `{"kind":"cloudflare","key":"good-key","account_id":"acct-1","project":"site"}`
	status, body = request(t, app, http.MethodPut, "/api/v1/admin/integrations/publishing/connection", adminToken, connect)
	if status != http.StatusOK {
		t.Fatalf("connect = %d %s", status, body)
	}
	if bytes.Contains(body, []byte("good-key")) || bytes.Contains(body, []byte("token_sealed")) {
		t.Fatalf("connect answer exposes secret material: %s", body)
	}
	connected := dataOf[deploy.HostConnection](t, body)
	if connected.Key != "saved" || connected.Kind != "cloudflare" || connected.Project != "site" ||
		connected.ProjectID != "project-id" || connected.Address != "https://site.pages.dev" || !connected.Enabled {
		t.Fatalf("connection = %+v", connected)
	}

	var sealed []byte
	if err := pool.QueryRow(t.Context(), `SELECT token_sealed FROM host_connections`).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	if len(sealed) == 0 || bytes.Contains(sealed, []byte("good-key")) {
		t.Fatalf("stored token is not ciphertext: %q", sealed)
	}

	status, body = request(t, app, http.MethodGet, "/api/v1/admin/integrations/publishing", adminToken, "")
	if status != http.StatusOK {
		t.Fatalf("connected status = %d %s", status, body)
	}
	state := dataOf[publishingStatus](t, body)
	if !state.Connected || state.Connection == nil || state.Connection.Project != "site" || state.Connection.Key != "saved" {
		t.Fatalf("connected status = %+v", state)
	}
	encoded, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(encoded, []byte("good-key")) {
		t.Fatalf("status answer exposes the token: %s", encoded)
	}
}
