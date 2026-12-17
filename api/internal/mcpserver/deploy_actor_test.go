package mcpserver

import (
	"context"
	"testing"
	"time"

	"github.com/riverqueue/river"

	"gocms/api/internal/auth"
	"gocms/api/internal/deploy"
)

// TestRedirectToolsCreditTheTokenUser pins that /mcp, which sits outside the
// admin group that credits the signed-in user, still names the token's user.
func TestRedirectToolsCreditTheTokenUser(t *testing.T) {
	server := newMCPTestServer(t)
	token, user := createToken(t, server.auth, auth.RoleEditor)
	session := server.connect(t, token)

	created := toolData[struct {
		ID string `json:"id"`
	}](t, callTool(t, session, "create_redirect", map[string]any{"source_path": "/" + uniqueSlug("old"), "target": "/new/", "status": 301}))
	if res := callTool(t, session, "delete_redirect", map[string]any{"id": created.ID}); res.IsError {
		t.Fatalf("delete_redirect: %s", toolText(t, res))
	}

	worker := deploy.NewWorker(server.pool, deploy.Settings{Debounce: time.Millisecond},
		deploy.PublisherFunc(func(context.Context, deploy.PublishEvent) error { return nil }))
	if err := worker.Work(context.Background(), &river.Job[deploy.StaticDeployArgs]{Args: deploy.StaticDeployArgs{Reason: "content_changed"}}); err != nil {
		t.Fatalf("deploy worker: %v", err)
	}
	rows, err := server.pool.Query(t.Context(), `SELECT actor_id::text, summary FROM deploys`)
	if err != nil {
		t.Fatalf("read deploys: %v", err)
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var actor *string
		var summary string
		if err := rows.Scan(&actor, &summary); err != nil {
			t.Fatal(err)
		}
		n++
		if actor == nil || *actor != user.ID.String() {
			t.Fatalf("run actor = %v, want the token's user %s", actor, user.ID)
		}
		if want := "and 1 more change"; len(summary) < len(want) || summary[len(summary)-len(want):] != want {
			t.Fatalf("run summary = %q, want it to end %q", summary, want)
		}
	}
	if n != 1 {
		t.Fatalf("deploy runs = %d, want 1", n)
	}
}
