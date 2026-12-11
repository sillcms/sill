package mcpserver

import (
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/auth"
)

func TestReadTokenCallsOnlyReadOnlyTools(t *testing.T) {
	server := newMCPTestServer(t)
	user, err := server.auth.CreateUser(t.Context(), uuid.NewString()+"@example.test", "Reader", auth.RoleEditor)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	plaintext, _, err := server.auth.IssueToken(t.Context(), user.ID, auth.Credential{}, auth.NewToken{Name: "reader", Access: auth.AccessRead})
	if err != nil {
		t.Fatalf("issue token: %v", err)
	}
	session := server.connect(t, plaintext)

	if listed := callTool(t, session, "list_entries", map[string]any{}); listed.IsError {
		t.Fatalf("list_entries with a read token: %s", toolText(t, listed))
	}
	created := callTool(t, session, "create_entry", entryArguments(uniqueSlug("read-token"), "Refused"))
	if !created.IsError || toolText(t, created) != "forbidden" {
		t.Fatalf("create_entry with a read token = %v %q, want forbidden", created.IsError, toolText(t, created))
	}
}

func TestScopedTokenToolsFollowScopes(t *testing.T) {
	server := newMCPTestServer(t)
	user, err := server.auth.CreateUser(t.Context(), uuid.NewString()+"@example.test", "Scoped", auth.RoleEditor)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	plaintext, _, err := server.auth.IssueToken(t.Context(), user.ID, auth.Credential{}, auth.NewToken{
		Name: "entries only", Scopes: []string{string(auth.CapEntriesRead)},
	})
	if err != nil {
		t.Fatalf("issue token: %v", err)
	}
	session := server.connect(t, plaintext)

	if listed := callTool(t, session, "list_entries", map[string]any{}); listed.IsError {
		t.Fatalf("list_entries with entries:read: %s", toolText(t, listed))
	}
	redirects := callTool(t, session, "list_redirects", map[string]any{})
	if !redirects.IsError || toolText(t, redirects) != "forbidden" {
		t.Fatalf("list_redirects without its scope = %v %q, want forbidden", redirects.IsError, toolText(t, redirects))
	}
}
