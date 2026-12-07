package httpapi_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMCPInitializeThroughAdminApp(t *testing.T) {
	app, _ := newApp(t)
	body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"test","version":"v0"}}}`
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")

	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("unauthenticated MCP initialize: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated MCP initialize status = %d, want 401", resp.StatusCode)
	}

	req = httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+adminToken)
	resp, err = app.Test(req)
	if err != nil {
		t.Fatalf("MCP initialize: %v", err)
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read MCP initialize body: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("MCP initialize status = %d body %s, want 200", resp.StatusCode, out)
	}
	if !strings.Contains(string(out), `"serverInfo"`) || !strings.Contains(string(out), `"gocms"`) {
		t.Fatalf("MCP initialize body = %s, want gocms serverInfo", out)
	}
}
