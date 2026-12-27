package mcpserver

import (
	"testing"

	"gocms/api/internal/audit"
	"gocms/api/internal/auth"
)

func TestWriteToolsAreAuditedUnderTheTokenUser(t *testing.T) {
	s := newMCPTestServer(t)
	plaintext, user := createToken(t, s.auth, auth.RoleEditor)
	session := s.connect(t, plaintext)

	created := toolData[map[string]any](t, callTool(t, session, "create_entry", entryArguments(uniqueSlug("mcp-audit"), "MCP audit entry")))
	id, _ := created["id"].(string)
	if id == "" {
		t.Fatalf("created entry has no id: %+v", created)
	}
	callTool(t, session, "update_entry", map[string]any{
		"id": id, "type": "post", "slug": created["slug"], "lang": "en", "title": "MCP audit entry changed",
	})
	callTool(t, session, "delete_entry", map[string]any{"id": id})

	rows, err := s.pool.Query(t.Context(), `SELECT user_id, token_name, via, action, object_kind, object_id, object_name
		FROM audit_log ORDER BY created_at DESC, id ASC`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	type row struct {
		userID, tokenName, via, action, kind, objectID, objectName string
	}
	var got []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.userID, &r.tokenName, &r.via, &r.action, &r.kind, &r.objectID, &r.objectName); err != nil {
			t.Fatal(err)
		}
		got = append(got, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("audit rows = %d, want 3: %+v", len(got), got)
	}
	wantActions := []string{"entries.delete", "entries.save", "entries.create"}
	wantNames := []string{"MCP audit entry changed", "MCP audit entry changed", "MCP audit entry"}
	for i, want := range wantActions {
		if got[i].action != want || got[i].kind != "entry" || got[i].objectID != id || got[i].objectName != wantNames[i] {
			t.Errorf("row %d = %+v, want action %s entry %s named %q", i, got[i], want, id, wantNames[i])
		}
		if got[i].userID != user.ID.String() || got[i].tokenName != "mcp test" || got[i].via != audit.ViaMCP {
			t.Errorf("row %d identity = user %s token %q via %q, want %s/mcp test/%s", i, got[i].userID, got[i].tokenName, got[i].via, user.ID, audit.ViaMCP)
		}
	}
}

func TestEveryWriteToolHasAnAuditAction(t *testing.T) {
	_, tools, _ := newMCPServer(Deps{})
	seen := map[string]bool{}
	for _, tool := range tools {
		seen[tool.Name] = true
		if tool.Annotations != nil && tool.Annotations.ReadOnlyHint {
			continue
		}
		if _, ok := mcpAuditActions[tool.Name]; !ok {
			t.Errorf("write tool %s has no audit action", tool.Name)
		}
	}
	for name := range mcpAuditActions {
		if !seen[name] {
			t.Errorf("audit action %s names no tool", name)
		}
	}
}
