package httpapi_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/deploy"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/testdb"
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

func requestIfMatch(t *testing.T, app *fiber.App, method, path, token, body, ifMatch string) (int, []byte) {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, reader)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if ifMatch != "" {
		req.Header.Set("If-Match", ifMatch)
	}
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response body: %v", err)
	}
	return resp.StatusCode, out
}

// quotedHostVersion takes a decoded connection's version or the bare JSON text.
func quotedHostVersion(version any) string {
	return fmt.Sprintf(`"%v"`, version)
}

func TestPublishingHostStatusReportsWhetherUploadsCanRun(t *testing.T) {
	status := func(configured, staticBuilds bool, defaultMode string) map[string]any {
		app, _ := newApp(t, func(d *httpapi.Deps) {
			d.PublishingUploadsConfigured = configured
			d.Settings.StaticBuilds = staticBuilds
			d.Settings.DefaultRenderMode = defaultMode
		})
		code, body := request(t, app, http.MethodGet, "/api/v1/admin/integrations/publishing", adminToken, "")
		if code != http.StatusOK {
			t.Fatalf("publishing status = %d %s, want 200", code, body)
		}
		return dataMap(t, body)
	}

	available := status(true, true, "static")
	if available["upload_available"] != true || available["upload_unavailable_reason"] != "" {
		t.Fatalf("static status availability = %v %q, want available without a reason", available["upload_available"], available["upload_unavailable_reason"])
	}
	live := status(true, true, "")
	if live["upload_available"] != false || live["upload_unavailable_reason"] != "render_mode" {
		t.Fatalf("live status availability = %v %q, want render_mode", live["upload_available"], live["upload_unavailable_reason"])
	}

	app, _ := newApp(t, func(d *httpapi.Deps) {
		d.PublishingUploadsConfigured = false
		d.Settings.StaticBuilds = true
		d.Settings.DefaultRenderMode = "static"
	})
	code, body := request(t, app, http.MethodGet, "/api/v1/admin/integrations/publishing", adminToken, "")
	if code != http.StatusOK {
		t.Fatalf("publisher-off status = %d %s, want 200", code, body)
	}
	off := dataMap(t, body)
	if off["upload_available"] != false || off["upload_unavailable_reason"] != "publisher_off" {
		t.Fatalf("publisher-off availability = %v %q, want publisher_off", off["upload_available"], off["upload_unavailable_reason"])
	}
	code, body = request(t, app, http.MethodPut, "/api/v1/admin/integrations/publishing/connection", adminToken, `{"kind":"cloudflare","key":"good-key","account_id":"acct-1","project":"site"}`)
	if code != http.StatusConflict {
		t.Fatalf("connect without the pages publisher = %d %s, want 409", code, body)
	}
}

func TestPublishingHostConnectionVersionsGuardWrites(t *testing.T) {
	app, _ := newApp(t)
	connect := `{"kind":"cloudflare","key":"good-key","account_id":"acct-1","project":"site"}`
	status, body := request(t, app, http.MethodPut, "/api/v1/admin/integrations/publishing/connection", adminToken, connect)
	if status != http.StatusOK {
		t.Fatalf("connect = %d %s", status, body)
	}
	created := dataMap(t, body)
	version, _ := created["version"].(string)
	if version == "" {
		t.Fatalf("connected version is empty: %s", body)
	}

	settings := `{"auto_publish":false,"enabled":true}`
	status, body = request(t, app, http.MethodPut, "/api/v1/admin/integrations/publishing/connection/settings", adminToken, settings)
	if status != http.StatusPreconditionRequired {
		t.Fatalf("settings without If-Match = %d %s, want 428", status, body)
	}
	status, body = requestIfMatch(t, app, http.MethodPut, "/api/v1/admin/integrations/publishing/connection/settings", adminToken, settings, "not-a-version")
	if status != http.StatusBadRequest {
		t.Fatalf("settings with malformed If-Match = %d %s, want 400", status, body)
	}
	status, body = requestIfMatch(t, app, http.MethodPut, "/api/v1/admin/integrations/publishing/connection/settings", adminToken, settings, quotedHostVersion(version))
	if status != http.StatusOK {
		t.Fatalf("settings with the shown version = %d %s, want 200", status, body)
	}
	saved := dataMap(t, body)
	nextVersion, _ := saved["version"].(string)
	if nextVersion == "" || nextVersion == version {
		t.Fatalf("settings answer version = %q, want a new one after %q", nextVersion, version)
	}
	status, body = requestIfMatch(t, app, http.MethodPut, "/api/v1/admin/integrations/publishing/connection/settings", adminToken, settings, quotedHostVersion(version))
	if status != http.StatusConflict || !strings.Contains(string(body), "changed since it was read") {
		t.Fatalf("settings with the old version = %d %s, want 409 changed", status, body)
	}

	status, body = request(t, app, http.MethodPost, "/api/v1/admin/integrations/publishing/connection/replace-key", adminToken, `{"key":"replacement-key"}`)
	if status != http.StatusPreconditionRequired {
		t.Fatalf("replace key without If-Match = %d %s, want 428", status, body)
	}
	status, body = requestIfMatch(t, app, http.MethodPost, "/api/v1/admin/integrations/publishing/connection/replace-key", adminToken, `{"key":"replacement-key"}`, quotedHostVersion(nextVersion))
	if status != http.StatusNoContent {
		t.Fatalf("replace key with the shown version = %d %s, want 204", status, body)
	}

	status, body = requestIfMatch(t, app, http.MethodDelete, "/api/v1/admin/integrations/publishing/connection", adminToken, "", quotedHostVersion(nextVersion))
	if status != http.StatusConflict {
		t.Fatalf("disconnect with the pre-replacement version = %d %s, want 409", status, body)
	}
	status, body = request(t, app, http.MethodGet, "/api/v1/admin/integrations/publishing", adminToken, "")
	if status != http.StatusOK {
		t.Fatalf("status after replacing the key = %d %s, want 200", status, body)
	}
	shown := dataMap(t, body)["connection"].(map[string]any)
	status, body = requestIfMatch(t, app, http.MethodDelete, "/api/v1/admin/integrations/publishing/connection", adminToken, "", quotedHostVersion(shown["version"]))
	if status != http.StatusNoContent {
		t.Fatalf("disconnect with the current version = %d %s, want 204", status, body)
	}
}

func TestReplacingAnUnreadablePublishingKeyTurnsPublishingOn(t *testing.T) {
	app, pool := newApp(t)
	connect := `{"kind":"cloudflare","key":"good-key","account_id":"acct-1","project":"site"}`
	status, body := request(t, app, http.MethodPut, "/api/v1/admin/integrations/publishing/connection", adminToken, connect)
	if status != http.StatusOK {
		t.Fatalf("connect = %d %s", status, body)
	}
	rotated, err := deploy.NewHostConnectionStore(pool, "another session encryption key")
	if err != nil {
		t.Fatal(err)
	}
	connectionID := dataOf[deploy.HostConnection](t, body).ID
	if _, err := rotated.CredentialsForPublish(t.Context(), &connectionID); err == nil {
		t.Fatal("the rotated store opened the connection key")
	}

	status, body = request(t, app, http.MethodGet, "/api/v1/admin/integrations/publishing", adminToken, "")
	if status != http.StatusOK {
		t.Fatalf("unreadable status = %d %s", status, body)
	}
	before := dataOf[publishingStatus](t, body)
	if before.Connection == nil || before.Connection.Key != "unreadable" || before.Connection.Enabled || before.Connection.AutoPublish {
		t.Fatalf("unreadable connection = %+v, want key unreadable and publishing off", before.Connection)
	}

	status, body = requestIfMatch(t, app, http.MethodPost, "/api/v1/admin/integrations/publishing/connection/replace-key", adminToken, `{"key":"replacement-key"}`, quotedHostVersion(before.Connection.Version))
	if status != http.StatusNoContent {
		t.Fatalf("replace the unreadable key = %d %s, want 204", status, body)
	}
	status, body = request(t, app, http.MethodGet, "/api/v1/admin/integrations/publishing", adminToken, "")
	if status != http.StatusOK {
		t.Fatalf("status after replacement = %d %s", status, body)
	}
	after := dataOf[publishingStatus](t, body)
	if after.Connection == nil || after.Connection.Key != "saved" || !after.Connection.Enabled || after.Connection.AutoPublish {
		t.Fatalf("connection after replacement = %+v, want a saved key, publishing on and automatic publishing off", after.Connection)
	}
}

func TestTurningOnADisabledPublishingHostRetestsTheSavedKey(t *testing.T) {
	host := &countingPublishHost{Host: testPublishingHost{}}
	app, _ := newApp(t, func(d *httpapi.Deps) {
		d.PublishingHosts = map[string]deploy.Host{"cloudflare": host}
	})
	connect := `{"kind":"cloudflare","key":"good-key","account_id":"acct-1","project":"site"}`
	status, body := request(t, app, http.MethodPut, "/api/v1/admin/integrations/publishing/connection", adminToken, connect)
	if status != http.StatusOK {
		t.Fatalf("connect = %d %s", status, body)
	}
	version := dataOf[deploy.HostConnection](t, body).Version
	status, body = requestIfMatch(t, app, http.MethodPut, "/api/v1/admin/integrations/publishing/connection/settings", adminToken, `{"auto_publish":false,"enabled":false}`, quotedHostVersion(version))
	if status != http.StatusOK {
		t.Fatalf("disable = %d %s", status, body)
	}
	disabled := dataOf[deploy.HostConnection](t, body)
	host.publishChecks = 0

	status, body = requestIfMatch(t, app, http.MethodPut, "/api/v1/admin/integrations/publishing/connection/settings", adminToken, `{"auto_publish":false,"enabled":true}`, quotedHostVersion(disabled.Version))
	if status != http.StatusOK {
		t.Fatalf("enable = %d %s", status, body)
	}
	if host.publishChecks != 1 {
		t.Fatalf("upload-permission checks while turning publishing on = %d, want 1", host.publishChecks)
	}
}

func TestReplacingAnUnreadableKeyDoesNotTurnOnARestoredConnection(t *testing.T) {
	app, pool := newApp(t)
	connect := `{"kind":"cloudflare","key":"good-key","account_id":"acct-1","project":"site"}`
	status, body := request(t, app, http.MethodPut, "/api/v1/admin/integrations/publishing/connection", adminToken, connect)
	if status != http.StatusOK {
		t.Fatalf("connect = %d %s", status, body)
	}
	rotated, err := deploy.NewHostConnectionStore(pool, "another session encryption key")
	if err != nil {
		t.Fatal(err)
	}
	connectionID := dataOf[deploy.HostConnection](t, body).ID
	if _, err := rotated.CredentialsForPublish(t.Context(), &connectionID); err == nil {
		t.Fatal("the rotated store opened the connection key")
	}
	if _, err := pool.Exec(t.Context(), `UPDATE host_connections SET restored = true`); err != nil {
		t.Fatal(err)
	}

	status, body = request(t, app, http.MethodGet, "/api/v1/admin/integrations/publishing", adminToken, "")
	if status != http.StatusOK {
		t.Fatalf("unreadable restored status = %d %s", status, body)
	}
	before := dataOf[publishingStatus](t, body)
	status, body = requestIfMatch(t, app, http.MethodPost, "/api/v1/admin/integrations/publishing/connection/replace-key", adminToken, `{"key":"replacement-key"}`, quotedHostVersion(before.Connection.Version))
	if status != http.StatusNoContent {
		t.Fatalf("replace the unreadable restored key = %d %s, want 204", status, body)
	}
	status, body = request(t, app, http.MethodGet, "/api/v1/admin/integrations/publishing", adminToken, "")
	if status != http.StatusOK {
		t.Fatalf("status after replacement = %d %s", status, body)
	}
	after := dataOf[publishingStatus](t, body)
	if after.Connection == nil || after.Connection.Key != "saved" || after.Connection.Enabled || after.Connection.AutoPublish || !after.Connection.Restored {
		t.Fatalf("restored connection after replacement = %+v, want a saved key, publishing off and the restored mark", after.Connection)
	}
}

func TestPublishingHostLateDisconnectLeavesTheReplacementConnection(t *testing.T) {
	app, pool := newApp(t)
	connect := `{"kind":"cloudflare","key":"good-key","account_id":"acct-1","project":"site"}`
	status, body := request(t, app, http.MethodPut, "/api/v1/admin/integrations/publishing/connection", adminToken, connect)
	if status != http.StatusOK {
		t.Fatalf("connect A = %d %s", status, body)
	}
	first := dataMap(t, body)
	firstVersion, _ := first["version"].(string)
	firstID, _ := first["id"].(string)

	secondAdmin := testdb.User(t, pool, "administrator")
	secondToken, _, err := auth.NewStore(pool).CreateToken(t.Context(), secondAdmin, "second administrator", nil)
	if err != nil {
		t.Fatalf("create the second administrator token: %v", err)
	}
	status, body = request(t, app, http.MethodGet, "/api/v1/admin/integrations/publishing", secondToken, "")
	if status != http.StatusOK {
		t.Fatalf("second administrator status = %d %s", status, body)
	}
	status, body = requestIfMatch(t, app, http.MethodDelete, "/api/v1/admin/integrations/publishing/connection", secondToken, "", quotedHostVersion(firstVersion))
	if status != http.StatusNoContent {
		t.Fatalf("second administrator disconnect = %d %s, want 204", status, body)
	}
	status, body = request(t, app, http.MethodPut, "/api/v1/admin/integrations/publishing/connection", secondToken, connect)
	if status != http.StatusOK {
		t.Fatalf("connect B = %d %s", status, body)
	}
	replacement := dataMap(t, body)
	replacementID, _ := replacement["id"].(string)
	if replacementID == "" || replacementID == firstID {
		t.Fatalf("replacement id = %q, want a new connection different from %q", replacementID, firstID)
	}

	status, body = requestIfMatch(t, app, http.MethodDelete, "/api/v1/admin/integrations/publishing/connection", adminToken, "", quotedHostVersion(firstVersion))
	if status != http.StatusConflict {
		t.Fatalf("late disconnect with A's version = %d %s, want 409", status, body)
	}
	var storedID string
	if err := pool.QueryRow(t.Context(), `SELECT id::text FROM host_connections`).Scan(&storedID); err != nil {
		t.Fatal(err)
	}
	if storedID != replacementID {
		t.Fatalf("connection after the late disconnect = %s, want replacement %s", storedID, replacementID)
	}
}

func TestPublishingHostDatabaseErrorIsNotNoConnection(t *testing.T) {
	base := testdb.Open(t)
	broken := testdb.OpenWithParam(t, base, "pool_max_conns", "1")
	brokenStore, err := deploy.NewHostConnectionStore(broken, "test session encryption key")
	if err != nil {
		t.Fatal(err)
	}
	app, _ := newAppWithPool(t, base, func(d *httpapi.Deps) {
		d.HostConnections = brokenStore
	})
	broken.Close()

	status, body := request(t, app, http.MethodGet, "/api/v1/admin/integrations/publishing", adminToken, "")
	if status != http.StatusInternalServerError || bytes.Contains(body, []byte(`"connected":false`)) {
		t.Fatalf("status with a broken host-connection database = %d %s, want 500 rather than an empty connection", status, body)
	}
}

func TestPublishingHostKeyCheckReportsAMissingProject(t *testing.T) {
	app, _ := newApp(t)

	check := `{"kind":"cloudflare","key":"good-key","account_id":"acct-1","project":"missing"}`
	status, body := request(t, app, http.MethodPost, "/api/v1/admin/integrations/publishing/test", adminToken, check)
	if status != http.StatusUnprocessableEntity || !strings.Contains(string(body), `"field":"project"`) {
		t.Fatalf("missing project key check = %d %s, want 422 on project", status, body)
	}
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
	if !strings.Contains(string(body), `"name":"site"`) || !strings.Contains(string(body), `"production_branch":"main"`) {
		t.Fatalf("key check projects are not snake_case JSON: %s", body)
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

	status, body = request(t, app, http.MethodPut, "/api/v1/admin/integrations/publishing/connection", adminToken, connect)
	if status != http.StatusConflict {
		t.Fatalf("second connect = %d %s, want 409", status, body)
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
	if state.Connection.FirstPublishDone || state.Connection.LastPublishedAt != nil || state.Connection.LastFailedAt != nil || state.Connection.LastFailureReason != "" {
		t.Fatalf("new connection upload state = %+v, want no publish and no failure", state.Connection)
	}
	if bytes.Contains(body, []byte("good-key")) || bytes.Contains(body, []byte("token_sealed")) {
		t.Fatalf("status answer exposes secret material: %s", body)
	}
}

func TestPublishingHostConnectRefusesAKeyThatCannotPublish(t *testing.T) {
	app, pool := newApp(t)
	connect := `{"kind":"cloudflare","key":"read-key","account_id":"acct-1","project":"site"}`
	status, body := request(t, app, http.MethodPut, "/api/v1/admin/integrations/publishing/connection", adminToken, connect)
	if status != http.StatusUnprocessableEntity || !strings.Contains(string(body), `"field":"key"`) ||
		!strings.Contains(string(body), "can't publish to it") || !strings.Contains(string(body), "Account, Cloudflare Pages, Edit") {
		t.Fatalf("connect with a read-only key = %d %s, want 422 on key naming the missing Pages Edit permission", status, body)
	}
	if countRows(t, pool, `SELECT count(*) FROM host_connections`) != 0 {
		t.Fatal("a read-only key connected the publishing host")
	}
}

func TestPublishingHostKeyCheckWithAProjectRefusesAKeyThatCannotPublish(t *testing.T) {
	app, _ := newApp(t)
	check := `{"kind":"cloudflare","key":"read-key","account_id":"acct-1","project":"site"}`
	status, body := request(t, app, http.MethodPost, "/api/v1/admin/integrations/publishing/test", adminToken, check)
	if status != http.StatusUnprocessableEntity || !strings.Contains(string(body), `"field":"key"`) ||
		!strings.Contains(string(body), "can't publish to it") || !strings.Contains(string(body), "Account, Cloudflare Pages, Edit") {
		t.Fatalf("project key check with a read-only key = %d %s, want 422 on key naming the missing Pages Edit permission", status, body)
	}
}

func TestPublishingHostReplaceKeyRefusesAKeyThatCannotPublish(t *testing.T) {
	app, pool := newApp(t)
	connect := `{"kind":"cloudflare","key":"good-key","account_id":"acct-1","project":"site"}`
	status, body := request(t, app, http.MethodPut, "/api/v1/admin/integrations/publishing/connection", adminToken, connect)
	if status != http.StatusOK {
		t.Fatalf("connect = %d %s", status, body)
	}
	version := dataOf[deploy.HostConnection](t, body).Version

	status, body = requestIfMatch(t, app, http.MethodPost, "/api/v1/admin/integrations/publishing/connection/replace-key", adminToken, `{"key":"read-key"}`, quotedHostVersion(version))
	if status != http.StatusUnprocessableEntity || !strings.Contains(string(body), `"field":"key"`) ||
		!strings.Contains(string(body), "can't publish to it") || !strings.Contains(string(body), "Account, Cloudflare Pages, Edit") {
		t.Fatalf("replace with a read-only key = %d %s, want 422 on key naming the missing Pages Edit permission", status, body)
	}
	creds, err := mustHostConnectionStore(t, pool).CredentialsForCheck(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if creds.Token != "good-key" {
		t.Fatalf("stored token after the refused replacement = %q, want good-key", creds.Token)
	}
}

func TestPublishingHostRetestRefusesAKeyThatCannotPublish(t *testing.T) {
	app, pool := newApp(t)
	hostStore := mustHostConnectionStore(t, pool)
	if _, err := hostStore.Connect(t.Context(), deploy.HostConnectionInput{
		Kind: "cloudflare", AccountID: "acct-1", Project: "site", ProjectID: "project-id", Address: "https://site.pages.dev",
	}, "read-key"); err != nil {
		t.Fatal(err)
	}

	status, body := request(t, app, http.MethodPost, "/api/v1/admin/integrations/publishing/connection/test", adminToken, `{}`)
	if status != http.StatusUnprocessableEntity || !strings.Contains(string(body), `"field":"key"`) ||
		!strings.Contains(string(body), "can't publish to it") || !strings.Contains(string(body), "Account, Cloudflare Pages, Edit") {
		t.Fatalf("retest of a read-only key = %d %s, want 422 on key naming the missing Pages Edit permission", status, body)
	}
}

func TestReenablingARestoredPublishingHostRefusesAKeyThatCannotPublish(t *testing.T) {
	app, pool := newApp(t)
	hostStore := mustHostConnectionStore(t, pool)
	connection, err := hostStore.Connect(t.Context(), deploy.HostConnectionInput{
		Kind: "cloudflare", AccountID: "acct-1", Project: "site", ProjectID: "project-id", Address: "https://site.pages.dev",
	}, "read-key")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE host_connections SET restored = true, first_publish_done = true, enabled = false, auto_publish = false`); err != nil {
		t.Fatal(err)
	}

	status, body := requestIfMatch(t, app, http.MethodPut, "/api/v1/admin/integrations/publishing/connection/settings", adminToken, `{"auto_publish":true,"enabled":true}`, quotedHostVersion(connection.Version))
	if status != http.StatusUnprocessableEntity || !strings.Contains(string(body), `"field":"key"`) ||
		!strings.Contains(string(body), "can't publish to it") || !strings.Contains(string(body), "Account, Cloudflare Pages, Edit") {
		t.Fatalf("restored enable with a read-only key = %d %s, want 422 on key naming the missing Pages Edit permission", status, body)
	}
	var enabled bool
	if err := pool.QueryRow(t.Context(), `SELECT enabled FROM host_connections`).Scan(&enabled); err != nil {
		t.Fatal(err)
	}
	if enabled {
		t.Fatal("a read-only key enabled the restored connection")
	}
}

type replacingHostConnectionStore struct {
	*deploy.HostConnectionStore
	afterConnection func()
}

func (s *replacingHostConnectionStore) Connection(ctx context.Context) (deploy.HostConnection, error) {
	connection, err := s.HostConnectionStore.Connection(ctx)
	if err == nil && s.afterConnection != nil {
		after := s.afterConnection
		s.afterConnection = nil
		after()
	}
	return connection, err
}

func TestPublishingHostRetestAuditsTheConnectionWhoseKeyItTested(t *testing.T) {
	pool := testdb.Open(t)
	hostStore := mustHostConnectionStore(t, pool)
	first, err := hostStore.Connect(t.Context(), deploy.HostConnectionInput{
		Kind: "cloudflare", AccountID: "acct-1", Project: "site", ProjectID: "project-id", Address: "https://site.pages.dev",
	}, "good-key")
	if err != nil {
		t.Fatal(err)
	}
	replacing := &replacingHostConnectionStore{HostConnectionStore: hostStore}
	app, _ := newAppWithPool(t, pool, func(d *httpapi.Deps) {
		d.HostConnections = replacing
	})
	var replacementID uuid.UUID
	replacing.afterConnection = func() {
		if _, err := pool.Exec(t.Context(), `DELETE FROM host_connections`); err != nil {
			t.Errorf("delete the first connection between the retest reads: %v", err)
		}
		replacement, err := hostStore.Connect(t.Context(), deploy.HostConnectionInput{
			Kind: "cloudflare", AccountID: "acct-1", Project: "site", ProjectID: "project-id", Address: "https://site.pages.dev",
		}, "replacement-key")
		if err != nil {
			t.Errorf("connect the replacement between the retest reads: %v", err)
		}
		replacementID = replacement.ID
	}
	if replacementID == first.ID {
		t.Fatal("test setup made the replacement before the retest")
	}

	status, body := request(t, app, http.MethodPost, "/api/v1/admin/integrations/publishing/connection/test", adminToken, `{}`)
	if status != http.StatusOK {
		t.Fatalf("retest = %d %s, want 200", status, body)
	}
	var objectID string
	if err := pool.QueryRow(t.Context(), `SELECT object_id FROM audit_log WHERE action = 'publishing.host_retest'`).Scan(&objectID); err != nil {
		t.Fatal(err)
	}
	if objectID != replacementID.String() {
		t.Fatalf("retest audit object id = %s, want the tested replacement connection %s", objectID, replacementID)
	}
}

func TestPublishingHostAutomaticPublishingNeedsTheFirstManualPublish(t *testing.T) {
	app, pool := newApp(t)
	connect := `{"kind":"cloudflare","key":"good-key","account_id":"acct-1","project":"site"}`
	status, body := request(t, app, http.MethodPut, "/api/v1/admin/integrations/publishing/connection", adminToken, connect)
	if status != http.StatusOK {
		t.Fatalf("connect = %d %s", status, body)
	}
	version := dataOf[deploy.HostConnection](t, body).Version

	status, body = requestIfMatch(t, app, http.MethodPut, "/api/v1/admin/integrations/publishing/connection/settings", adminToken, `{"auto_publish":true,"enabled":true}`, quotedHostVersion(version))
	if status != http.StatusUnprocessableEntity || !strings.Contains(string(body), `"field":"auto_publish"`) {
		t.Fatalf("automatic publishing before the first manual publish = %d %s, want 422 on auto_publish", status, body)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE host_connections SET first_publish_done = true`); err != nil {
		t.Fatal(err)
	}
	status, body = requestIfMatch(t, app, http.MethodPut, "/api/v1/admin/integrations/publishing/connection/settings", adminToken, `{"auto_publish":true,"enabled":true}`, quotedHostVersion(version))
	if status != http.StatusOK {
		t.Fatalf("automatic publishing after the first manual publish = %d %s, want 200", status, body)
	}
}

func TestPublishingHostReplaceKeyRefusesAConnectionChangedDuringTheCheck(t *testing.T) {
	var changeConnection func()
	host := publishingHostTestHook{Host: testPublishingHost{}, beforeTest: func() { changeConnection() }}
	app, pool := newApp(t, func(d *httpapi.Deps) {
		d.PublishingHosts = map[string]deploy.Host{"cloudflare": host}
	})
	hostStore := mustHostConnectionStore(t, pool)
	changeConnection = func() {
		if _, err := pool.Exec(t.Context(), `DELETE FROM host_connections`); err != nil {
			t.Errorf("delete the first connection during the key check: %v", err)
		}
		if _, err := hostStore.Connect(t.Context(), deploy.HostConnectionInput{
			Kind: "cloudflare", AccountID: "acct-1", Project: "other", ProjectID: "other-id", Address: "https://other.pages.dev",
		}, "other-token"); err != nil {
			t.Errorf("connect another project during the key check: %v", err)
		}
	}
	connect := `{"kind":"cloudflare","key":"good-key","account_id":"acct-1","project":"site"}`
	status, body := request(t, app, http.MethodPut, "/api/v1/admin/integrations/publishing/connection", adminToken, connect)
	if status != http.StatusOK {
		t.Fatalf("connect = %d %s", status, body)
	}
	version := dataOf[deploy.HostConnection](t, body).Version

	status, body = requestIfMatch(t, app, http.MethodPost, "/api/v1/admin/integrations/publishing/connection/replace-key", adminToken, `{"key":"replacement-key"}`, quotedHostVersion(version))
	if status != http.StatusConflict {
		t.Fatalf("replace key after the connection changed = %d %s, want 409", status, body)
	}
	creds, err := hostStore.CredentialsForCheck(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if creds.Token != "other-token" || creds.Project != "other" {
		t.Fatalf("connection after the refused replacement = %+v, want the other project's token unchanged", creds)
	}
}

func TestPublishingHostSettingsRefuseAConnectionChangedDuringTheRetest(t *testing.T) {
	var changeRestored func()
	host := publishingHostTestHook{Host: testPublishingHost{}, beforeTest: func() { changeRestored() }}
	app, pool := newApp(t, func(d *httpapi.Deps) {
		d.PublishingHosts = map[string]deploy.Host{"cloudflare": host}
	})
	hostStore := mustHostConnectionStore(t, pool)
	connection, err := hostStore.Connect(t.Context(), deploy.HostConnectionInput{
		Kind: "cloudflare", AccountID: "acct-1", Project: "site", ProjectID: "project-id", Address: "https://site.pages.dev",
	}, "good-key")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE host_connections SET restored = true, first_publish_done = true, enabled = false, auto_publish = false`); err != nil {
		t.Fatal(err)
	}
	changeRestored = func() {
		if _, err := pool.Exec(t.Context(), `UPDATE host_connections SET restored = false`); err != nil {
			t.Errorf("change the restored state during the retest: %v", err)
		}
	}

	status, body := requestIfMatch(t, app, http.MethodPut, "/api/v1/admin/integrations/publishing/connection/settings", adminToken, `{"auto_publish":false,"enabled":true}`, quotedHostVersion(connection.Version))
	if status != http.StatusConflict {
		t.Fatalf("settings after the connection changed = %d %s, want 409", status, body)
	}
	var enabled bool
	if err := pool.QueryRow(t.Context(), `SELECT enabled FROM host_connections`).Scan(&enabled); err != nil {
		t.Fatal(err)
	}
	if enabled {
		t.Fatal("the conflicting settings write enabled the connection")
	}
}

func TestPublishingHostConnectValidatesIdentifiersBeforeCallingTheHost(t *testing.T) {
	for _, tc := range []struct {
		name  string
		body  string
		field string
	}{
		{"account", `{"kind":"cloudflare","key":"good-key","account_id":"https://bad.example","project":"site"}`, "account_id"},
		{"account over 32 characters", `{"kind":"cloudflare","key":"good-key","account_id":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","project":"site"}`, "account_id"},
		{"empty project", `{"kind":"cloudflare","key":"good-key","account_id":"acct-1","project":""}`, "project"},
		{"project shape", `{"kind":"cloudflare","key":"good-key","account_id":"acct-1","project":"Bad_Name"}`, "project"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, _ := newApp(t)
			status, body := request(t, app, http.MethodPut, "/api/v1/admin/integrations/publishing/connection", adminToken, tc.body)
			if status != http.StatusUnprocessableEntity || !strings.Contains(string(body), `"field":"`+tc.field+`"`) {
				t.Fatalf("connect = %d %s, want 422 on %s", status, body, tc.field)
			}
		})
	}
}

func TestPublishingHostSettingsReplaceKeyRetestAndDisconnect(t *testing.T) {
	app, pool := newApp(t)
	connect := `{"kind":"cloudflare","key":"good-key","account_id":"acct-1","project":"site"}`
	status, body := request(t, app, http.MethodPut, "/api/v1/admin/integrations/publishing/connection", adminToken, connect)
	if status != http.StatusOK {
		t.Fatalf("connect = %d %s", status, body)
	}
	version := dataOf[deploy.HostConnection](t, body).Version

	status, body = request(t, app, http.MethodPost, "/api/v1/admin/integrations/publishing/connection/test", adminToken, `{}`)
	if status != http.StatusOK || bytes.Contains(body, []byte("good-key")) {
		t.Fatalf("retest = %d %s", status, body)
	}

	status, body = requestIfMatch(t, app, http.MethodPut, "/api/v1/admin/integrations/publishing/connection/settings", adminToken, `{"auto_publish":true,"enabled":false}`, quotedHostVersion(version))
	if status != http.StatusOK {
		t.Fatalf("disable = %d %s", status, body)
	}
	disabled := dataOf[deploy.HostConnection](t, body)
	if disabled.Enabled || disabled.AutoPublish {
		t.Fatalf("disabled connection = %+v, want off and no automatic publishing", disabled)
	}

	status, body = requestIfMatch(t, app, http.MethodPut, "/api/v1/admin/integrations/publishing/connection/settings", adminToken, `{"auto_publish":false,"enabled":true}`, quotedHostVersion(disabled.Version))
	if status != http.StatusOK {
		t.Fatalf("enable = %d %s", status, body)
	}
	enabled := dataOf[deploy.HostConnection](t, body)
	if !enabled.Enabled || enabled.AutoPublish {
		t.Fatalf("enabled connection = %+v, want enabled without automatic publishing", enabled)
	}

	var before []byte
	if err := pool.QueryRow(t.Context(), `SELECT token_sealed FROM host_connections`).Scan(&before); err != nil {
		t.Fatal(err)
	}
	status, body = requestIfMatch(t, app, http.MethodPost, "/api/v1/admin/integrations/publishing/connection/replace-key", adminToken, `{"key":"bad-key"}`, quotedHostVersion(enabled.Version))
	if status != http.StatusUnprocessableEntity || !strings.Contains(string(body), `"field":"key"`) {
		t.Fatalf("replace with a bad key = %d %s, want 422 on key", status, body)
	}
	var afterBad []byte
	if err := pool.QueryRow(t.Context(), `SELECT token_sealed FROM host_connections`).Scan(&afterBad); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, afterBad) {
		t.Fatal("a refused replacement key changed the stored key")
	}

	status, body = requestIfMatch(t, app, http.MethodPost, "/api/v1/admin/integrations/publishing/connection/replace-key", adminToken, `{"key":"replacement-key"}`, quotedHostVersion(enabled.Version))
	if status != http.StatusNoContent || bytes.Contains(body, []byte("replacement-key")) {
		t.Fatalf("replace key = %d %s, want 204 without the key", status, body)
	}
	var after []byte
	if err := pool.QueryRow(t.Context(), `SELECT token_sealed FROM host_connections`).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(before, after) || bytes.Contains(after, []byte("replacement-key")) {
		t.Fatal("the replacement key was not sealed over the old one")
	}
	status, body = request(t, app, http.MethodPost, "/api/v1/admin/integrations/publishing/connection/test", adminToken, `{}`)
	if status != http.StatusOK {
		t.Fatalf("retest after replacement = %d %s", status, body)
	}

	status, body = request(t, app, http.MethodGet, "/api/v1/admin/integrations/publishing", adminToken, "")
	if status != http.StatusOK {
		t.Fatalf("status before disconnect = %d %s", status, body)
	}
	version = dataOf[publishingStatus](t, body).Connection.Version
	status, body = requestIfMatch(t, app, http.MethodDelete, "/api/v1/admin/integrations/publishing/connection", adminToken, "", quotedHostVersion(version))
	if status != http.StatusNoContent {
		t.Fatalf("disconnect = %d %s", status, body)
	}
	if countRows(t, pool, `SELECT count(*) FROM host_connections`) != 0 {
		t.Fatal("disconnect left the connection row")
	}
	status, _ = requestIfMatch(t, app, http.MethodDelete, "/api/v1/admin/integrations/publishing/connection", adminToken, "", quotedHostVersion(version))
	if status != http.StatusConflict {
		t.Fatalf("second disconnect = %d, want 409", status)
	}

	rows, err := pool.Query(t.Context(), `SELECT action FROM audit_log WHERE object_kind = 'publishing_host' ORDER BY created_at, id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var actions []string
	for rows.Next() {
		var action string
		if err := rows.Scan(&action); err != nil {
			t.Fatal(err)
		}
		actions = append(actions, action)
	}
	want := []string{"publishing.host_connect", "publishing.host_retest", "publishing.host_settings", "publishing.host_settings", "publishing.host_replace_key", "publishing.host_retest", "publishing.host_disconnect"}
	if strings.Join(actions, ",") != strings.Join(want, ",") {
		t.Fatalf("audit actions = %v, want %v", actions, want)
	}
}

func TestPublishingHostKeyChecksAreLimitedAndFailuresCountDouble(t *testing.T) {
	app, _ := newApp(t)
	check := `{"kind":"cloudflare","key":"bad-key","account_id":"acct-1"}`
	for i := 1; i <= 5; i++ {
		status, body := request(t, app, http.MethodPost, "/api/v1/admin/integrations/publishing/test", adminToken, check)
		if status != http.StatusUnprocessableEntity {
			t.Fatalf("bad key check %d = %d %s, want 422", i, status, body)
		}
	}
	status, body := request(t, app, http.MethodPost, "/api/v1/admin/integrations/publishing/test", adminToken, check)
	if status != http.StatusTooManyRequests {
		t.Fatalf("sixth failed key check = %d %s, want 429 because failures count double", status, body)
	}
}

func TestPublishingHostRetestSharesTheKeyCheckLimit(t *testing.T) {
	const retest = "/api/v1/admin/integrations/publishing/connection/test"
	for _, tc := range []struct {
		name, savedKey string
		status, checks int
	}{
		{"an accepted key", "good-key", http.StatusOK, 10},
		{"a refused key counts double", "bad-key", http.StatusUnprocessableEntity, 5},
		{"a key that cannot publish counts double", "read-key", http.StatusUnprocessableEntity, 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, pool := newApp(t)
			if _, err := mustHostConnectionStore(t, pool).Connect(t.Context(), deploy.HostConnectionInput{
				Kind: "cloudflare", AccountID: "acct-1", Project: "site", ProjectID: "project-id", Address: "https://site.pages.dev",
			}, tc.savedKey); err != nil {
				t.Fatal(err)
			}
			for i := 1; i <= tc.checks; i++ {
				status, body := request(t, app, http.MethodPost, retest, adminToken, `{}`)
				if status != tc.status {
					t.Fatalf("retest %d = %d %s, want %d", i, status, body, tc.status)
				}
			}
			status, body := request(t, app, http.MethodPost, retest, adminToken, `{}`)
			if status != http.StatusTooManyRequests {
				t.Errorf("retest after %d = %d %s, want 429", tc.checks, status, body)
			}
			status, body = request(t, app, http.MethodPost, "/api/v1/admin/integrations/publishing/test", adminToken, `{"kind":"cloudflare","key":"good-key","account_id":"acct-1"}`)
			if status != http.StatusTooManyRequests {
				t.Errorf("key check after %d retests = %d %s, want 429 from the shared limit", tc.checks, status, body)
			}
		})
	}
}

func TestPublishingHostRoutesRefuseRolesAndScopedTokens(t *testing.T) {
	app, pool := newApp(t)
	editor := roleToken(t, pool, "editor")
	status, body := request(t, app, http.MethodGet, "/api/v1/admin/integrations/publishing", editor, "")
	if status != http.StatusOK {
		t.Fatalf("editor read = %d %s, want 200", status, body)
	}
	status, body = request(t, app, http.MethodGet, "/api/v1/admin/integrations/publishing", roleToken(t, pool, "author"), "")
	if status != http.StatusForbidden {
		t.Fatalf("author read = %d %s, want 403", status, body)
	}
	check := `{"kind":"cloudflare","key":"good-key","account_id":"acct-1"}`
	status, body = request(t, app, http.MethodPost, "/api/v1/admin/integrations/publishing/test", editor, check)
	if status != http.StatusForbidden || !strings.Contains(string(body), `"required_capability":"integrations:manage"`) {
		t.Fatalf("editor key check = %d %s, want 403 naming integrations:manage", status, body)
	}

	adminID := testdb.User(t, pool, "administrator")
	scoped := scopedToken(t, pool, adminID, auth.CapIntegrationsManage)
	for _, route := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPost, "/api/v1/admin/integrations/publishing/test", check},
		{http.MethodPut, "/api/v1/admin/integrations/publishing/connection", `{"kind":"cloudflare","key":"good-key","account_id":"acct-1","project":"site"}`},
		{http.MethodPost, "/api/v1/admin/integrations/publishing/connection/test", `{}`},
		{http.MethodDelete, "/api/v1/admin/integrations/publishing/connection", ""},
		{http.MethodPost, "/api/v1/admin/integrations/publishing/connection/replace-key", `{"key":"replacement-key"}`},
	} {
		status, body = request(t, app, route.method, route.path, scoped, route.body)
		if status != http.StatusForbidden || !strings.Contains(string(body), "scoped tokens") {
			t.Errorf("scoped %s %s = %d %s, want a scoped-token refusal", route.method, route.path, status, body)
		}
	}
	if countRows(t, pool, `SELECT count(*) FROM host_connections`) != 0 {
		t.Fatal("a scoped token wrote a host connection")
	}
}

func TestPublishingHostCredentialWritesNeedSecondStepProof(t *testing.T) {
	app, pool, store := twoStepApp(t, trustEveryProxy)
	putTwoStepPolicy(t, app, `{"required_roles":[],"allow_trusted_browsers":true}`)
	cookie, secret, actorID := trustedAdmin(t, app, pool, store)
	connect := preparedAction{
		path: "/api/v1/admin/integrations/publishing/connection",
		body: `{"kind":"cloudflare","key":"good-key","account_id":"acct-1","project":"site"}`,
		unchanged: func() bool {
			return countRows(t, pool, `SELECT count(*) FROM host_connections`) == 0
		},
	}
	resp, body := sendProtected(t, app, cookie, connect, http.MethodPut)
	assertSecondStepProblem(t, resp, body)
	if !connect.unchanged() {
		t.Fatal("connect wrote without the second-step proof")
	}

	hostStore := mustHostConnectionStore(t, pool)
	connection, err := hostStore.Connect(t.Context(), deploy.HostConnectionInput{
		Kind: "cloudflare", AccountID: "acct-1", Project: "site", ProjectID: "project-id", Address: "https://site.pages.dev", CreatedBy: actorID,
	}, "good-key")
	if err != nil {
		t.Fatal(err)
	}
	for _, action := range []preparedAction{
		{path: "/api/v1/admin/integrations/publishing/connection/test", body: `{}`},
		{path: "/api/v1/admin/integrations/publishing/connection/replace-key", body: `{"key":"replacement-key"}`},
		{path: "/api/v1/admin/integrations/publishing/connection", body: ``},
	} {
		method := http.MethodPost
		if action.path == "/api/v1/admin/integrations/publishing/connection" {
			method = http.MethodDelete
		}
		resp, body := sendProtected(t, app, cookie, action, method)
		assertSecondStepProblem(t, resp, body)
	}

	proofSecondStep(t, app, pool, cookie, secret)
	if err := hostStore.Disconnect(t.Context(), connection.ID, connection.Version, connection.Restored); err != nil {
		t.Fatal(err)
	}
	resp, body = sendProtected(t, app, cookie, connect, http.MethodPut)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("connect after proof = %d %s, want 200", resp.StatusCode, body)
	}
}

func TestTurningOnADisabledPublishingHostNeedsSecondStepProof(t *testing.T) {
	app, pool, store := twoStepApp(t, trustEveryProxy)
	putTwoStepPolicy(t, app, `{"required_roles":[],"allow_trusted_browsers":true}`)
	cookie, secret, actorID := trustedAdmin(t, app, pool, store)
	hostStore := mustHostConnectionStore(t, pool)
	connection, err := hostStore.Connect(t.Context(), deploy.HostConnectionInput{
		Kind: "cloudflare", AccountID: "acct-1", Project: "site", ProjectID: "project-id", Address: "https://site.pages.dev", CreatedBy: actorID,
	}, "good-key")
	if err != nil {
		t.Fatal(err)
	}
	connection, err = hostStore.UpdateSettings(t.Context(), connection.ID, connection.Version, connection.Restored, false, false)
	if err != nil {
		t.Fatal(err)
	}
	enable := preparedAction{
		path:    "/api/v1/admin/integrations/publishing/connection/settings",
		body:    `{"auto_publish":false,"enabled":true}`,
		headers: map[string]string{"If-Match": quotedHostVersion(connection.Version)},
	}
	resp, body := sendProtected(t, app, cookie, enable, http.MethodPut)
	assertSecondStepProblem(t, resp, body)
	var enabled bool
	if err := pool.QueryRow(t.Context(), `SELECT enabled FROM host_connections WHERE id = $1`, connection.ID).Scan(&enabled); err != nil {
		t.Fatal(err)
	}
	if enabled {
		t.Fatal("settings turned publishing on without the second-step proof")
	}

	proofSecondStep(t, app, pool, cookie, secret)
	resp, body = sendProtected(t, app, cookie, enable, http.MethodPut)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("enable after proof = %d %s, want 200", resp.StatusCode, body)
	}
	if err := pool.QueryRow(t.Context(), `SELECT enabled FROM host_connections WHERE id = $1`, connection.ID).Scan(&enabled); err != nil {
		t.Fatal(err)
	}
	if !enabled {
		t.Fatal("the proven enable did not turn publishing on")
	}
}

func TestReenablingARestoredPublishingHostRetestsTheSavedKey(t *testing.T) {
	app, pool := newApp(t)
	hostStore := mustHostConnectionStore(t, pool)
	connection, err := hostStore.Connect(t.Context(), deploy.HostConnectionInput{
		Kind: "cloudflare", AccountID: "acct-1", Project: "site", ProjectID: "project-id", Address: "https://site.pages.dev",
	}, "good-key")
	if err != nil {
		t.Fatal(err)
	}
	if err := hostStore.ReplaceToken(t.Context(), connection.ID, connection.Version, connection.Restored, "bad-key"); err != nil {
		t.Fatal(err)
	}
	connection, err = hostStore.Connection(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE host_connections SET restored = true, first_publish_done = true, enabled = false, auto_publish = false`); err != nil {
		t.Fatal(err)
	}

	status, body := requestIfMatch(t, app, http.MethodPut, "/api/v1/admin/integrations/publishing/connection/settings", adminToken, `{"auto_publish":true,"enabled":true}`, quotedHostVersion(connection.Version))
	if status != http.StatusUnprocessableEntity || !strings.Contains(string(body), `"field":"key"`) {
		t.Fatalf("enable with a refused saved key = %d %s, want 422 on key", status, body)
	}
	var restored, enabled bool
	if err := pool.QueryRow(t.Context(), `SELECT restored, enabled FROM host_connections WHERE id = $1`, connection.ID).Scan(&restored, &enabled); err != nil {
		t.Fatal(err)
	}
	if !restored || enabled {
		t.Fatalf("connection restored=%v enabled=%v after a refused retest, want restored and off", restored, enabled)
	}
}

func TestReenablingARestoredPublishingHostSharesTheKeyCheckLimit(t *testing.T) {
	app, pool := newApp(t)
	hostStore := mustHostConnectionStore(t, pool)
	connection, err := hostStore.Connect(t.Context(), deploy.HostConnectionInput{
		Kind: "cloudflare", AccountID: "acct-1", Project: "site", ProjectID: "project-id", Address: "https://site.pages.dev",
	}, "good-key")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE host_connections SET restored = true, first_publish_done = true, enabled = false, auto_publish = false`); err != nil {
		t.Fatal(err)
	}
	check := `{"kind":"cloudflare","key":"good-key","account_id":"acct-1"}`
	for i := range 10 {
		status, body := request(t, app, http.MethodPost, "/api/v1/admin/integrations/publishing/test", adminToken, check)
		if status != http.StatusOK {
			t.Fatalf("key check %d = %d %s, want 200", i+1, status, body)
		}
	}

	status, body := requestIfMatch(t, app, http.MethodPut, "/api/v1/admin/integrations/publishing/connection/settings", adminToken, `{"auto_publish":true,"enabled":true}`, quotedHostVersion(connection.Version))
	if status != http.StatusTooManyRequests {
		t.Fatalf("restored enable after ten key checks = %d %s, want 429", status, body)
	}
	var enabled bool
	if err := pool.QueryRow(t.Context(), `SELECT enabled FROM host_connections`).Scan(&enabled); err != nil {
		t.Fatal(err)
	}
	if enabled {
		t.Fatal("a rate-limited restored enable switched the connection on")
	}
}

func TestReenablingARestoredPublishingHostNeedsSecondStepProof(t *testing.T) {
	app, pool, store := twoStepApp(t, trustEveryProxy)
	putTwoStepPolicy(t, app, `{"required_roles":[],"allow_trusted_browsers":true}`)
	cookie, secret, actorID := trustedAdmin(t, app, pool, store)
	hostStore := mustHostConnectionStore(t, pool)
	connection, err := hostStore.Connect(t.Context(), deploy.HostConnectionInput{
		Kind: "cloudflare", AccountID: "acct-1", Project: "site", ProjectID: "project-id", Address: "https://site.pages.dev", CreatedBy: actorID,
	}, "good-key")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE host_connections SET restored = true, first_publish_done = true, enabled = false, auto_publish = false`); err != nil {
		t.Fatal(err)
	}
	enable := preparedAction{
		path:    "/api/v1/admin/integrations/publishing/connection/settings",
		body:    `{"auto_publish":true,"enabled":true}`,
		headers: map[string]string{"If-Match": quotedHostVersion(connection.Version)},
	}
	resp, body := sendProtected(t, app, cookie, enable, http.MethodPut)
	assertSecondStepProblem(t, resp, body)
	var restored bool
	if err := pool.QueryRow(t.Context(), `SELECT restored FROM host_connections WHERE id = $1`, connection.ID).Scan(&restored); err != nil {
		t.Fatal(err)
	}
	if !restored {
		t.Fatal("settings cleared the restored mark without the second-step proof")
	}

	proofSecondStep(t, app, pool, cookie, secret)
	resp, body = sendProtected(t, app, cookie, enable, http.MethodPut)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("enable after proof = %d %s, want 200", resp.StatusCode, body)
	}
	if err := pool.QueryRow(t.Context(), `SELECT restored FROM host_connections WHERE id = $1`, connection.ID).Scan(&restored); err != nil {
		t.Fatal(err)
	}
	if restored {
		t.Fatal("the proven enable did not clear the restored mark")
	}
}

// A copy restored under another session encryption key has both marks at once.
func TestARestoredConnectionWithAnUnreadableKeyAsksForANewKey(t *testing.T) {
	app, pool := newApp(t)
	rotated, err := deploy.NewHostConnectionStore(pool, "another session encryption key")
	if err != nil {
		t.Fatal(err)
	}
	connection, err := rotated.Connect(t.Context(), deploy.HostConnectionInput{
		Kind: "cloudflare", AccountID: "acct-1", Project: "site", ProjectID: "project-id", Address: "https://site.pages.dev",
	}, "good-key")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE host_connections SET restored = true, enabled = false`); err != nil {
		t.Fatal(err)
	}
	want := `"field":"key","message":"the saved key can't be read any more; replace it"`

	status, body := requestIfMatch(t, app, http.MethodPut, "/api/v1/admin/integrations/publishing/connection/settings", adminToken, `{"auto_publish":false,"enabled":true}`, quotedHostVersion(connection.Version))
	if status != http.StatusUnprocessableEntity || !strings.Contains(string(body), want) {
		t.Fatalf("turn on with an unreadable key = %d %s, want 422 on key", status, body)
	}
	status, body = request(t, app, http.MethodPost, "/api/v1/admin/integrations/publishing/connection/test", adminToken, `{}`)
	if status != http.StatusUnprocessableEntity || !strings.Contains(string(body), want) {
		t.Fatalf("test the unreadable stored key = %d %s, want 422 on key", status, body)
	}
}

// A late request for connection A must not be judged against connection B: no
// call to the host with A's key, and the answer says the connection changed.
func TestPublishingHostLateWritesAreRefusedBeforeAnyCheck(t *testing.T) {
	var hostCalls int
	host := publishingHostTestHook{Host: testPublishingHost{}, beforeTest: func() { hostCalls++ }}
	app, pool := newApp(t, func(d *httpapi.Deps) {
		d.PublishingHosts = map[string]deploy.Host{"cloudflare": host}
	})
	connect := `{"kind":"cloudflare","key":"good-key","account_id":"acct-1","project":"site"}`
	status, body := request(t, app, http.MethodPut, "/api/v1/admin/integrations/publishing/connection", adminToken, connect)
	if status != http.StatusOK {
		t.Fatalf("connect A = %d %s", status, body)
	}
	versionA := dataOf[deploy.HostConnection](t, body).Version
	status, body = requestIfMatch(t, app, http.MethodDelete, "/api/v1/admin/integrations/publishing/connection", adminToken, "", quotedHostVersion(versionA))
	if status != http.StatusNoContent {
		t.Fatalf("disconnect A = %d %s", status, body)
	}
	status, body = request(t, app, http.MethodPut, "/api/v1/admin/integrations/publishing/connection", adminToken, connect)
	if status != http.StatusOK {
		t.Fatalf("connect B = %d %s", status, body)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE host_connections SET enabled = false`); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct{ name, method, path, body string }{
		{"replace key", http.MethodPost, "/api/v1/admin/integrations/publishing/connection/replace-key", `{"key":"bad-key"}`},
		{"automatic on", http.MethodPut, "/api/v1/admin/integrations/publishing/connection/settings", `{"auto_publish":true,"enabled":true}`},
		{"turn on", http.MethodPut, "/api/v1/admin/integrations/publishing/connection/settings", `{"auto_publish":false,"enabled":true}`},
		{"disconnect", http.MethodDelete, "/api/v1/admin/integrations/publishing/connection", ""},
	} {
		status, body = requestIfMatch(t, app, tc.method, tc.path, adminToken, tc.body, quotedHostVersion(versionA))
		if status != http.StatusConflict || !strings.Contains(string(body), "changed since it was read") {
			t.Errorf("late %s with A's version = %d %s, want 409 changed", tc.name, status, body)
		}
	}
	if hostCalls != 0 {
		t.Errorf("host calls made for stale requests = %d, want 0", hostCalls)
	}
}

func TestAWriteForAConnectionThatIsGoneIsAConflict(t *testing.T) {
	app, pool := newApp(t)
	version := publishedHost(t, pool).Version
	const connection = "/api/v1/admin/integrations/publishing/connection"
	status, body := requestIfMatch(t, app, http.MethodDelete, connection, adminToken, "", quotedHostVersion(version))
	if status != http.StatusNoContent {
		t.Fatalf("disconnect = %d %s", status, body)
	}
	for _, tc := range []struct{ name, method, path, body string }{
		{"replace key", http.MethodPost, connection + "/replace-key", `{"key":"replacement-key"}`},
		{"automatic off", http.MethodPut, connection + "/settings", `{"auto_publish":false,"enabled":true}`},
		{"disconnect", http.MethodDelete, connection, ""},
	} {
		status, body = requestIfMatch(t, app, tc.method, tc.path, adminToken, tc.body, quotedHostVersion(version))
		if status != http.StatusConflict || !strings.Contains(string(body), "changed since it was read") {
			t.Errorf("%s for a connection that is gone = %d %s, want 409 changed", tc.name, status, body)
		}
		status, body = request(t, app, tc.method, tc.path, adminToken, tc.body)
		if status != http.StatusPreconditionRequired {
			t.Errorf("%s without a version = %d %s, want 428", tc.name, status, body)
		}
	}
}

func TestTurningOnAConnectionRemovedDuringTheRequestIsAConflict(t *testing.T) {
	pool := testdb.Open(t)
	hostStore := mustHostConnectionStore(t, pool)
	connection, err := hostStore.Connect(t.Context(), deploy.HostConnectionInput{
		Kind: "cloudflare", AccountID: "acct-1", Project: "site", ProjectID: "project-id", Address: "https://site.pages.dev",
	}, "good-key")
	if err != nil {
		t.Fatal(err)
	}
	if connection, err = hostStore.UpdateSettings(t.Context(), connection.ID, connection.Version, connection.Restored, false, false); err != nil {
		t.Fatal(err)
	}
	removing := &replacingHostConnectionStore{HostConnectionStore: hostStore, afterConnection: func() {
		if err := hostStore.Disconnect(t.Context(), connection.ID, connection.Version, connection.Restored); err != nil {
			t.Errorf("disconnect during the request: %v", err)
		}
	}}
	app, _ := newAppWithPool(t, pool, func(d *httpapi.Deps) { d.HostConnections = removing })

	status, body := requestIfMatch(t, app, http.MethodPut, "/api/v1/admin/integrations/publishing/connection/settings", adminToken, `{"auto_publish":false,"enabled":true}`, quotedHostVersion(connection.Version))
	if status != http.StatusConflict || !strings.Contains(string(body), "changed since it was read") {
		t.Fatalf("turning on a connection removed during the request = %d %s, want 409 changed", status, body)
	}
}

func TestAScopedTokenCannotTurnOnAnyPublishingHostThatIsOff(t *testing.T) {
	app, pool := newApp(t)
	connect := `{"kind":"cloudflare","key":"good-key","account_id":"acct-1","project":"site"}`
	status, body := request(t, app, http.MethodPut, "/api/v1/admin/integrations/publishing/connection", adminToken, connect)
	if status != http.StatusOK {
		t.Fatalf("connect = %d %s", status, body)
	}
	version := dataOf[deploy.HostConnection](t, body).Version
	status, body = requestIfMatch(t, app, http.MethodPut, "/api/v1/admin/integrations/publishing/connection/settings", adminToken, `{"auto_publish":false,"enabled":false}`, quotedHostVersion(version))
	if status != http.StatusOK {
		t.Fatalf("switch off = %d %s", status, body)
	}
	off := dataOf[deploy.HostConnection](t, body)
	scoped := scopedToken(t, pool, testdb.User(t, pool, "administrator"), auth.CapIntegrationsManage)

	status, body = requestIfMatch(t, app, http.MethodPut, "/api/v1/admin/integrations/publishing/connection/settings", scoped, `{"auto_publish":false,"enabled":true}`, quotedHostVersion(off.Version))
	if status != http.StatusForbidden || !strings.Contains(string(body), "scoped tokens") {
		t.Fatalf("scoped token turning on a switched-off host = %d %s, want a scoped-token refusal", status, body)
	}
	if countRows(t, pool, `SELECT count(*) FROM host_connections WHERE enabled`) != 0 {
		t.Fatal("the scoped token turned publishing on")
	}
}

// publishedHost connects a host that already had its first publish by hand and
// whose automatic publishing is off.
func publishedHost(t *testing.T, pool *pgxpool.Pool) deploy.HostConnection {
	t.Helper()
	hostStore := mustHostConnectionStore(t, pool)
	if _, err := hostStore.Connect(t.Context(), deploy.HostConnectionInput{
		Kind: "cloudflare", AccountID: "acct-1", Project: "site", ProjectID: "project-id", Address: "https://site.pages.dev",
	}, "good-key"); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE host_connections SET first_publish_done = true`); err != nil {
		t.Fatal(err)
	}
	connection, err := hostStore.Connection(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return connection
}

func TestAScopedTokenCannotTurnOnAutomaticPublishing(t *testing.T) {
	app, pool := newApp(t)
	connection := publishedHost(t, pool)
	scoped := scopedToken(t, pool, testdb.User(t, pool, "administrator"), auth.CapIntegrationsManage)
	const path = "/api/v1/admin/integrations/publishing/connection/settings"

	status, body := requestIfMatch(t, app, http.MethodPut, path, scoped, `{"auto_publish":true,"enabled":true}`, quotedHostVersion(connection.Version))
	if status != http.StatusForbidden || !strings.Contains(string(body), "scoped tokens") {
		t.Fatalf("scoped token turning on automatic publishing = %d %s, want a scoped-token refusal", status, body)
	}
	if countRows(t, pool, `SELECT count(*) FROM host_connections WHERE auto_publish`) != 0 {
		t.Fatal("the scoped token turned automatic publishing on")
	}

	status, body = requestIfMatch(t, app, http.MethodPut, path, adminToken, `{"auto_publish":true,"enabled":true}`, quotedHostVersion(connection.Version))
	if status != http.StatusOK {
		t.Fatalf("unscoped caller turning on automatic publishing = %d %s, want 200", status, body)
	}
	version := dataOf[deploy.HostConnection](t, body).Version
	status, body = requestIfMatch(t, app, http.MethodPut, path, scoped, `{"auto_publish":false,"enabled":true}`, quotedHostVersion(version))
	if status != http.StatusOK {
		t.Fatalf("scoped token turning off automatic publishing = %d %s, want 200", status, body)
	}
}

func TestTurningOnAutomaticPublishingNeedsSecondStepProof(t *testing.T) {
	app, pool, store := twoStepApp(t, trustEveryProxy)
	putTwoStepPolicy(t, app, `{"required_roles":[],"allow_trusted_browsers":true}`)
	cookie, secret, _ := trustedAdmin(t, app, pool, store)
	settings := func(body string, version uuid.UUID) preparedAction {
		return preparedAction{
			path:    "/api/v1/admin/integrations/publishing/connection/settings",
			body:    body,
			headers: map[string]string{"If-Match": quotedHostVersion(version)},
		}
	}
	on := settings(`{"auto_publish":true,"enabled":true}`, publishedHost(t, pool).Version)

	resp, body := sendProtected(t, app, cookie, on, http.MethodPut)
	assertSecondStepProblem(t, resp, body)
	if countRows(t, pool, `SELECT count(*) FROM host_connections WHERE auto_publish`) != 0 {
		t.Fatal("automatic publishing was turned on without the second-step proof")
	}

	proofSecondStep(t, app, pool, cookie, secret)
	resp, body = sendProtected(t, app, cookie, on, http.MethodPut)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("automatic publishing on after proof = %d %s, want 200", resp.StatusCode, body)
	}
	version := dataOf[deploy.HostConnection](t, []byte(body)).Version

	if _, err := pool.Exec(t.Context(), `UPDATE admin_sessions SET second_step_at = NULL`); err != nil {
		t.Fatal(err)
	}
	resp, body = sendProtected(t, app, cookie, settings(`{"auto_publish":false,"enabled":true}`, version), http.MethodPut)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("automatic publishing off without a fresh proof = %d %s, want 200", resp.StatusCode, body)
	}
}
