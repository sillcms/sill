package mcpserver

import (
	"context"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type probeInput struct{}

type probeOutput struct {
	OK bool `json:"ok"`
}

// A write tool with no token user behind the request must fail before its
// handler runs, so no handler has to repeat the check.
func TestWriteToolWithoutAPrincipalNeverReachesItsHandler(t *testing.T) {
	server := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "v0"}, nil)
	var tools []toolMetadata
	reached := false
	addTool(server, &tools, "probe_write", "probe", map[string]any{"type": "object"}, &mcp.ToolAnnotations{},
		func(context.Context, *mcp.CallToolRequest, probeInput) (probeOutput, error) {
			reached = true
			return probeOutput{OK: true}, nil
		})
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	serverSession, err := server.Connect(t.Context(), serverTransport, nil)
	if err != nil {
		t.Fatalf("connect server: %v", err)
	}
	t.Cleanup(func() { _ = serverSession.Close() })
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "v0"}, nil).Connect(t.Context(), clientTransport, nil)
	if err != nil {
		t.Fatalf("connect client: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })

	result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "probe_write", Arguments: map[string]any{}})
	if reached {
		t.Fatal("the handler ran with no principal")
	}
	if err == nil && (result == nil || !result.IsError) {
		t.Fatalf("result = %+v, want an authentication error", result)
	}
	if err == nil && len(result.Content) > 0 {
		if text, ok := result.Content[0].(*mcp.TextContent); ok && text.Text != "authentication required" {
			t.Fatalf("error text = %q, want %q", text.Text, "authentication required")
		}
	}
}
