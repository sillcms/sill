package mcpserver

import (
	"context"
	"strings"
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
	addTool(server, Deps{}, &tools, "probe_write", "probe", map[string]any{"type": "object"}, &mcp.ToolAnnotations{},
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
	if err != nil {
		t.Fatalf("call tool: %v", err)
	}
	if reached {
		t.Fatal("the handler ran with no principal")
	}
	if !result.IsError {
		t.Fatalf("result = %+v, want a tool error", result)
	}
	var text string
	for _, c := range result.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			text += tc.Text
		}
	}
	if !strings.Contains(text, "authentication required") {
		t.Fatalf("tool error = %q, want it to contain %q", text, "authentication required")
	}
}
