package httpapi_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/testdb"
)

func TestWebhookRoutesNeedWebhooksCapability(t *testing.T) {
	app, pool := newApp(t)
	body := `{"url":"https://hooks.example.test/in","events":["entry.published"],"secret":"0123456789abcdef-secret"}`

	editor := roleToken(t, pool, "editor")
	if status, _ := request(t, app, http.MethodPost, "/api/v1/admin/webhooks", editor, body); status != http.StatusForbidden {
		t.Fatalf("editor create status = %d, want 403", status)
	}

	status, raw := request(t, app, http.MethodPost, "/api/v1/admin/webhooks", adminToken, body)
	if status != http.StatusCreated || strings.Contains(string(raw), "0123456789abcdef-secret") {
		t.Fatalf("admin create = %d %s, want 201 without the secret", status, raw)
	}
	var created struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &created); err != nil || created.Data.ID == "" {
		t.Fatalf("create body %s: %v", raw, err)
	}

	bad := `{"url":"http://10.0.0.1/in","events":["entry.published"],"secret":"0123456789abcdef-secret"}`
	if status, raw := request(t, app, http.MethodPost, "/api/v1/admin/webhooks", adminToken, bad); status != http.StatusUnprocessableEntity {
		t.Fatalf("plain-http create = %d %s, want 422", status, raw)
	}
	if status, raw := request(t, app, http.MethodGet, "/api/v1/admin/webhooks", adminToken, ""); status != http.StatusOK ||
		!strings.Contains(string(raw), created.Data.ID) {
		t.Fatalf("list = %d %s", status, raw)
	}
	if status, _ := request(t, app, http.MethodDelete, "/api/v1/admin/webhooks/"+created.Data.ID, adminToken, ""); status != http.StatusNoContent {
		t.Fatalf("delete status = %d, want 204", status)
	}
	if status, _ := request(t, app, http.MethodDelete, "/api/v1/admin/webhooks/"+created.Data.ID, adminToken, ""); status != http.StatusNotFound {
		t.Fatalf("second delete status = %d, want 404", status)
	}
}

type webhookAnswer struct {
	Data struct {
		ID             string   `json:"id"`
		URL            string   `json:"url"`
		Name           string   `json:"name"`
		Languages      []string `json:"languages"`
		Enabled        bool     `json:"enabled"`
		DisabledReason string   `json:"disabled_reason"`
		Secret         string   `json:"secret"`
	} `json:"data"`
}

func webhookRequest(t *testing.T, app *fiber.App, method, path, token, body string, want int) (webhookAnswer, string) {
	t.Helper()
	status, raw := request(t, app, method, "/api/v1/admin/webhooks"+path, token, body)
	if status != want {
		t.Fatalf("%s %s = %d %s, want %d", method, path, status, raw, want)
	}
	var out webhookAnswer
	if method != http.MethodGet && status < 300 {
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("%s %s body %s: %v", method, path, raw, err)
		}
	}
	return out, string(raw)
}

func TestWebhookSecretIsShownOnlyWhenMade(t *testing.T) {
	app, pool := newApp(t)
	const input = `{"name":"Search","url":"https://hooks.example.test/in","events":["entry.published"]}`
	created, _ := webhookRequest(t, app, http.MethodPost, "", adminToken, input, http.StatusCreated)
	if len(created.Data.Secret) != 64 || !created.Data.Enabled {
		t.Fatalf("created = %+v, want it on and with a secret", created.Data)
	}
	rotated, _ := webhookRequest(t, app, http.MethodPost, "/"+created.Data.ID+"/rotate-secret", adminToken, "", http.StatusOK)
	if len(rotated.Data.Secret) != 64 || rotated.Data.Secret == created.Data.Secret {
		t.Errorf("rotated secret = %q, want a new one", rotated.Data.Secret)
	}
	for _, want := range []bool{true, false} {
		_, list := webhookRequest(t, app, http.MethodGet, "", adminToken, "", http.StatusOK)
		if strings.Contains(list, `"previous_secret_expires_at":null`) == want {
			t.Errorf("list = %s, want an old secret that signs %v", list, want)
		}
		if status, raw := request(t, app, http.MethodDelete, "/api/v1/admin/webhooks/"+created.Data.ID+"/previous-secret", adminToken, ""); status != http.StatusNoContent {
			t.Errorf("end the old secret = %d %s, want 204", status, raw)
		}
	}
	edit := `{"name":"Index","url":"https://hooks.example.test/new","events":["entry.deleted"],"languages":["en"]}`
	edited, _ := webhookRequest(t, app, http.MethodPut, "/"+created.Data.ID, adminToken, edit, http.StatusOK)
	if edited.Data.Name != "Index" || edited.Data.URL != "https://hooks.example.test/new" || len(edited.Data.Languages) != 1 {
		t.Errorf("edited = %+v", edited.Data)
	}
	_, list := webhookRequest(t, app, http.MethodGet, "", adminToken, "", http.StatusOK)
	for _, secret := range []string{created.Data.Secret, rotated.Data.Secret} {
		if strings.Contains(list, secret) || edited.Data.Secret != "" {
			t.Errorf("a secret is shown again: %s", list)
		}
	}

	// A repeated create must neither make a second endpoint nor need the secret
	// to be stored for the answer.
	for _, want := range []int{http.StatusCreated, http.StatusConflict} {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/webhooks", strings.NewReader(input))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+adminToken)
		req.Header.Set("Idempotency-Key", "create-once")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("create with a key = %d %s, want %d", resp.StatusCode, raw, want)
		}
		var answer webhookAnswer
		var stored bool
		if err := json.Unmarshal(raw, &answer); err != nil {
			t.Fatal(err)
		}
		if err := pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM idempotency_keys k WHERE k::text LIKE '%"secret"%' OR convert_from(coalesce(k.response_body, ''), 'UTF8') LIKE '%"secret"%')`).
			Scan(&stored); err != nil || stored {
			t.Errorf("the secret is stored for a replay: %v, %v", stored, err)
		}
	}
}

func webhookTokens(t *testing.T, pool *pgxpool.Pool) func(role string, scopes ...string) string {
	store := auth.NewStore(pool)
	return func(role string, scopes ...string) string {
		t.Helper()
		plaintext, _, err := store.IssueToken(t.Context(), testdb.User(t, pool, role), auth.Credential{}, auth.NewToken{Name: "webhooks", Scopes: scopes})
		if err != nil {
			t.Fatal(err)
		}
		return plaintext
	}
}

func TestWebhookReadersSeeNoSecretsAndChangeNothing(t *testing.T) {
	app, pool := newApp(t)
	created, _ := webhookRequest(t, app, http.MethodPost, "", adminToken,
		`{"url":"https://hooks.example.test/services/path-token?key=query-token","events":["entry.published"]}`, http.StatusCreated)
	id := created.Data.ID
	if _, err := pool.Exec(t.Context(), `INSERT INTO webhook_deliveries (id, endpoint_id, event, payload, status, response_body, error)
		VALUES (5, $1, 'entry.published', '{"slug":"unpublished-since"}', 'failed', 'no route /services/path-token', 'webhook: bad header error-token')`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE webhook_endpoints SET last_error = 'webhook: bad header error-token'`); err != nil {
		t.Fatal(err)
	}
	token := webhookTokens(t, pool)
	for _, tc := range []struct {
		name, token            string
		manage, payload, reply bool
	}{
		{"administrator", adminToken, true, true, true},
		{"editor", token("editor"), false, true, false},
		{"token that may only manage webhooks", token("administrator", "webhooks:manage"), true, false, false},
		{"token that may only read integrations", token("administrator", "integrations:read"), false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, list := webhookRequest(t, app, http.MethodGet, "", tc.token, "", http.StatusOK)
			if got := strings.Contains(list, "path-token") && strings.Contains(list, "query-token"); got != tc.manage || !strings.Contains(list, "https://hooks.example.test/") {
				t.Errorf("list shows the whole address %v, want %v: %s", got, tc.manage, list)
			}
			_, log := webhookRequest(t, app, http.MethodGet, "/deliveries?status=failed&endpoint_id="+id, tc.token, "", http.StatusOK)
			if !strings.Contains(log, `"id":5`) || strings.Contains(log, "path-token") || strings.Contains(log, "unpublished-since") {
				t.Errorf("log = %s, want the delivery without its texts", log)
			}
			_, detail := webhookRequest(t, app, http.MethodGet, "/deliveries/5", tc.token, "", http.StatusOK)
			if strings.Contains(detail, "unpublished-since") != tc.payload || strings.Contains(detail, "no route") != tc.reply {
				t.Errorf("detail = %s, want payload %v and response %v", detail, tc.payload, tc.reply)
			}
			for from, text := range map[string]string{"list": list, "log": log, "detail": detail} {
				if strings.Contains(text, "error-token") != tc.manage || strings.Contains(text, "Only people who manage webhooks") == tc.manage {
					t.Errorf("%s = %s, want the error's own text %v", from, text, tc.manage)
				}
			}
		})
	}
	writes := [][2]string{
		{http.MethodPost, ""}, {http.MethodPut, "/" + id}, {http.MethodDelete, "/" + id}, {http.MethodPost, "/" + id + "/enable"},
		{http.MethodPost, "/" + id + "/disable"}, {http.MethodPost, "/" + id + "/rotate-secret"}, {http.MethodPost, "/" + id + "/test"},
		{http.MethodPost, "/deliveries/5/retry"}, {http.MethodDelete, "/" + id + "/previous-secret"},
	}
	for name, refused := range map[string]string{"editor": token("editor"), "read scope": token("administrator", "integrations:read", "entries:read")} {
		for _, w := range writes {
			if status, _ := request(t, app, w[0], "/api/v1/admin/webhooks"+w[1], refused, "{}"); status != http.StatusForbidden {
				t.Errorf("%s: %s %s = %d, want 403", name, w[0], w[1], status)
			}
		}
	}
	for _, scopes := range [][]string{{"webhooks:manage"}, {"webhooks:manage", "entries:read"}, {"webhooks:manage", "entries:edit_any"}} {
		webhookRequest(t, app, http.MethodPost, "/deliveries/5/retry", token("administrator", scopes...), "", http.StatusForbidden)
	}
	resender := token("administrator", "webhooks:manage", "entries:read", "entries:edit_any")
	if status, raw := request(t, app, http.MethodPost, "/api/v1/admin/webhooks/deliveries/5/retry", resender, ""); status != http.StatusAccepted {
		t.Errorf("resend with the entry scopes = %d %s, want 202", status, raw)
	}
	for _, path := range []string{"", "/deliveries", "/deliveries/5"} {
		webhookRequest(t, app, http.MethodGet, path, token("author"), "", http.StatusForbidden)
		webhookRequest(t, app, http.MethodGet, path, token("administrator", "entries:read"), "", http.StatusForbidden)
	}
	webhookRequest(t, app, http.MethodGet, "/deliveries?status=lost", adminToken, "", http.StatusUnprocessableEntity)
	webhookRequest(t, app, http.MethodGet, "/deliveries?endpoint_id=x", adminToken, "", http.StatusUnprocessableEntity)
	webhookRequest(t, app, http.MethodGet, "/deliveries/x", adminToken, "", http.StatusBadRequest)
	webhookRequest(t, app, http.MethodGet, "/deliveries/6", adminToken, "", http.StatusNotFound)
}

func TestWebhookSwitchTestAndRetryRoutes(t *testing.T) {
	app, pool := newApp(t)
	created, _ := webhookRequest(t, app, http.MethodPost, "", adminToken, `{"url":"https://hooks.example.test/in","events":["entry.published"]}`, http.StatusCreated)
	path := "/" + created.Data.ID
	off, _ := webhookRequest(t, app, http.MethodPost, path+"/disable", adminToken, "", http.StatusOK)
	if off.Data.Enabled || off.Data.DisabledReason != "manual" {
		t.Errorf("disabled = %+v", off.Data)
	}
	if _, raw := request(t, app, http.MethodGet, "/api/v1/admin/integrations", adminToken, ""); !strings.Contains(string(raw), `"webhooks":{"endpoints":1,"off":1}`) {
		t.Errorf("integrations = %s, want one endpoint, switched off", raw)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO webhook_deliveries (id, endpoint_id, event, payload, status) VALUES
		(1001, $1, 'entry.published', '{}', 'waiting'), (1002, $1, 'entry.published', '{}', 'failed')`, created.Data.ID); err != nil {
		t.Fatal(err)
	}
	webhookRequest(t, app, http.MethodPost, "/deliveries/1002/retry", adminToken, "", http.StatusConflict)
	if on, _ := webhookRequest(t, app, http.MethodPost, path+"/enable", adminToken, `{"send_waiting":false}`, http.StatusOK); !on.Data.Enabled {
		t.Errorf("enabled = %+v", on.Data)
	}
	webhookRequest(t, app, http.MethodPost, path+"/disable", adminToken, "", http.StatusOK)
	webhookRequest(t, app, http.MethodPost, path+"/enable", adminToken, "", http.StatusOK)
	// Nothing is sent while the request runs: both only queue a job.
	for _, action := range []string{"/deliveries/1002/retry", path + "/test"} {
		if status, raw := request(t, app, http.MethodPost, "/api/v1/admin/webhooks"+action, adminToken, ""); status != http.StatusAccepted || !strings.Contains(string(raw), `"status":"pending"`) {
			t.Errorf("%s = %d %s, want 202 and a pending delivery", action, status, raw)
		}
	}
	var statuses string
	if err := pool.QueryRow(t.Context(), `SELECT string_agg(status, ',' ORDER BY event, id) FROM webhook_deliveries`).Scan(&statuses); err != nil || statuses != "dropped,pending,pending" {
		t.Errorf("deliveries = %s, %v", statuses, err)
	}
}

func TestWebhookAddressStaysWhileDeliveriesAreQueued(t *testing.T) {
	const (
		oldAddress = "https://hooks.example.test/in"
		moved      = `{"name":"Moved","url":"https://elsewhere.example.test/in","events":["entry.published"]}`
		row        = `INSERT INTO webhook_deliveries (id, endpoint_id, event, payload, status) VALUES (5, $1, 'entry.published', '{"slug":"unpublished-since"}', `
	)
	for _, tc := range []struct {
		name, queue string
		off         bool
	}{
		{"waiting while the endpoint is off", row + `'waiting')`, true},
		{"planned for a retry", row + `'pending')`, false},
		{"job without a delivery in the log", `INSERT INTO river_job (kind, queue, max_attempts, args)
			VALUES ('webhook_delivery', 'webhooks', 10, jsonb_build_object('endpoint_id', $1::uuid, 'event', 'entry.published', 'payload', '{}'::jsonb))`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, pool := newApp(t)
			token := webhookTokens(t, pool)
			created, _ := webhookRequest(t, app, http.MethodPost, "", adminToken, `{"url":"`+oldAddress+`","events":["entry.published"]}`, http.StatusCreated)
			path := "/" + created.Data.ID
			if tc.off {
				webhookRequest(t, app, http.MethodPost, path+"/disable", adminToken, "", http.StatusOK)
			}
			if _, err := pool.Exec(t.Context(), tc.queue, created.Data.ID); err != nil {
				t.Fatal(err)
			}
			manager := token("administrator", "webhooks:manage")
			for _, refused := range []string{
				manager, token("administrator", "webhooks:manage", "entries:read"), token("administrator", "webhooks:manage", "entries:edit_any"),
			} {
				if _, raw := webhookRequest(t, app, http.MethodPut, path, refused, moved, http.StatusForbidden); !strings.Contains(raw, "entries:read and entries:edit_any") {
					t.Errorf("refusal = %s, want it to name the missing scopes", raw)
				}
			}
			on, _ := webhookRequest(t, app, http.MethodPost, path+"/enable", manager, "", http.StatusOK)
			if on.Data.URL != oldAddress || on.Data.Name != "" || !on.Data.Enabled {
				t.Errorf("after the refusals = %+v, want the endpoint on and unchanged", on.Data)
			}
			sender := token("administrator", "webhooks:manage", "entries:read", "entries:edit_any")
			webhookRequest(t, app, http.MethodPut, path, sender, moved, http.StatusOK)
		})
	}
}

func TestWebhooksScopeAloneStillManagesEndpoints(t *testing.T) {
	app, pool := newApp(t)
	manager := webhookTokens(t, pool)("administrator", "webhooks:manage")
	created, _ := webhookRequest(t, app, http.MethodPost, "", manager, `{"url":"https://hooks.example.test/in","events":["entry.published"]}`, http.StatusCreated)
	path := "/" + created.Data.ID
	if _, err := pool.Exec(t.Context(), `INSERT INTO webhook_deliveries (id, endpoint_id, event, payload, status) VALUES
		(5, $1, 'entry.published', '{}', 'pending'), (6, $1, 'entry.published', '{}', 'waiting')`, created.Data.ID); err != nil {
		t.Fatal(err)
	}
	edited, _ := webhookRequest(t, app, http.MethodPut, path, manager,
		`{"name":"Index","url":"https://hooks.example.test/in","events":["entry.deleted"],"languages":["en"]}`, http.StatusOK)
	if edited.Data.Name != "Index" || len(edited.Data.Languages) != 1 {
		t.Errorf("edited with deliveries queued = %+v", edited.Data)
	}
	webhookRequest(t, app, http.MethodPost, path+"/disable", manager, "", http.StatusOK)
	webhookRequest(t, app, http.MethodPost, path+"/enable", manager, `{"send_waiting":false}`, http.StatusOK)
	moved, _ := webhookRequest(t, app, http.MethodPut, path, manager, `{"url":"https://elsewhere.example.test/in","events":["entry.published"]}`, http.StatusOK)
	if moved.Data.URL != "https://elsewhere.example.test/in" {
		t.Errorf("moved with nothing queued = %+v", moved.Data)
	}
}

func TestWebhookTestsThatWaitAreLimitedAndHoldNoAddress(t *testing.T) {
	app, pool := newApp(t)
	manager := webhookTokens(t, pool)("administrator", "webhooks:manage")
	created, _ := webhookRequest(t, app, http.MethodPost, "", manager, `{"url":"https://hooks.example.test/in","events":["entry.published"]}`, http.StatusCreated)
	path := "/" + created.Data.ID
	for range 5 {
		if status, raw := request(t, app, http.MethodPost, "/api/v1/admin/webhooks"+path+"/test", manager, ""); status != http.StatusAccepted {
			t.Fatalf("test = %d %s, want 202", status, raw)
		}
	}
	if _, raw := webhookRequest(t, app, http.MethodPost, path+"/test", manager, "", http.StatusConflict); !strings.Contains(raw, "5 test events are already waiting") || !strings.Contains(raw, `"code":"conflict"`) {
		t.Errorf("sixth test = %s, want a conflict with the reason", raw)
	}
	moved, _ := webhookRequest(t, app, http.MethodPut, path, manager, `{"url":"https://elsewhere.example.test/in","events":["entry.published"]}`, http.StatusOK)
	if moved.Data.URL != "https://elsewhere.example.test/in" {
		t.Errorf("moved with only tests waiting = %+v", moved.Data)
	}
}
