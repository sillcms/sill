package mcpserver

import (
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestListLimitsMatchTheAdminAPI(t *testing.T) {
	server := newServer(Deps{})
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	serverSession, err := server.Connect(t.Context(), serverTransport, nil)
	if err != nil {
		t.Fatalf("connect server: %v", err)
	}
	defer serverSession.Close()
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "v0"}, nil).Connect(t.Context(), clientTransport, nil)
	if err != nil {
		t.Fatalf("connect client: %v", err)
	}
	defer session.Close()

	for _, tc := range []struct {
		tool  string
		limit int
	}{
		{"list_terms", 0}, {"list_terms", -1},
		{"list_media", 0}, {"list_media", -1}, {"list_media", 101},
	} {
		result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: tc.tool, Arguments: map[string]any{"limit": tc.limit}})
		var msg string
		if err != nil {
			msg = err.Error()
		} else if result.IsError {
			msg = toolText(t, result)
		}
		if !strings.Contains(msg, "limit") {
			t.Errorf("%s limit %d: error %q, want the limit rejected", tc.tool, tc.limit, msg)
		}
	}
}
