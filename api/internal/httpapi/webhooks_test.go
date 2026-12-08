package httpapi_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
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
