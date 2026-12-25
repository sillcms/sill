package mcpserver

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
)

func TestSubmitEntryForReview(t *testing.T) {
	server := newMCPTestServer(t)
	agentToken, _ := createToken(t, server.auth, auth.RoleAuthor)
	_, reviewer := createToken(t, server.auth, auth.RoleEditor)
	session := server.connect(t, agentToken)

	created := toolData[content.Entry](t, callTool(t, session, "create_entry", entryArguments(uniqueSlug("mcp-review"), "For review")))
	review := toolData[content.Review](t, callTool(t, session, "submit_entry_for_review",
		map[string]any{"id": created.ID.String(), "reviewer_id": reviewer.ID.String()}))
	if review.State != content.ReviewInReview || review.ReviewerID == nil || *review.ReviewerID != reviewer.ID {
		t.Fatalf("submit_entry_for_review = %+v, want in_review with the named reviewer", review)
	}
	listed, err := server.entries.ListAll(t.Context(), content.ListFilter{ReviewState: content.ReviewInReview, Q: created.Slug})
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1 || listed[0].ID != created.ID || listed[0].ReviewState != content.ReviewInReview {
		t.Fatalf("in_review list = %+v, want the submitted entry", listed)
	}
}

// TestEntryToolsOmitAdminFields pins that MCP entry results never carry the
// admin-only review_state, review_note and focus_keyword, though the store sets
// them.
func TestEntryToolsOmitAdminFields(t *testing.T) {
	server := newMCPTestServer(t)
	agentToken, _ := createToken(t, server.auth, auth.RoleAuthor)
	_, reviewer := createToken(t, server.auth, auth.RoleEditor)
	session := server.connect(t, agentToken)

	slug := uniqueSlug("mcp-review-fields")
	created := toolData[content.Entry](t, callTool(t, session, "create_entry", entryArguments(slug, "Review fields")))
	toolData[content.Review](t, callTool(t, session, "submit_entry_for_review",
		map[string]any{"id": created.ID.String(), "reviewer_id": reviewer.ID.String()}))
	if _, err := server.entries.RequestChanges(t.Context(), created.ID, "Tighten the intro", &reviewer); err != nil {
		t.Fatal(err)
	}
	if _, err := server.pool.Exec(t.Context(), `UPDATE entries SET fields = '{"_focus_keyword":"zanzibar"}' WHERE id = $1`, created.ID); err != nil {
		t.Fatal(err)
	}
	listed, err := server.entries.ListAll(t.Context(), content.ListFilter{Q: slug})
	if err != nil || len(listed) != 1 || listed[0].ReviewNote == "" || listed[0].FocusKeyword == "" {
		t.Fatalf("store ListAll = %+v, %v; want the entry with its review note and focus keyword", listed, err)
	}

	update := entryArguments(slug, "Review fields, edited")
	update["id"] = created.ID.String()
	update["expected_version"] = created.Version
	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"list_entries", map[string]any{"q": slug}},
		{"get_entry", map[string]any{"id": created.ID.String()}},
		{"update_entry", update},
	} {
		result := callTool(t, session, c.tool, c.args)
		if result.IsError {
			t.Fatalf("%s: %s", c.tool, toolText(t, result))
		}
		structured, err := json.Marshal(result.StructuredContent)
		if err != nil {
			t.Fatal(err)
		}
		for _, out := range []string{toolText(t, result), string(structured)} {
			if strings.Contains(out, `"review_`) || strings.Contains(out, "focus_keyword") {
				t.Errorf("%s result has admin-only fields: %s", c.tool, out)
			}
		}
	}
}

// TestPublishToolsSubmitForReviewWhenApprovalRequired pins that while the
// site requires approval, an agent's publish sends the entry for review
// instead of making it live (https://github.com/sillcms/sill/issues/364).
func TestPublishToolsSubmitForReviewWhenApprovalRequired(t *testing.T) {
	server := newMCPTestServer(t)
	agentToken, _ := createToken(t, server.auth, auth.RoleEditor)
	session := server.connect(t, agentToken)
	if _, err := server.pool.Exec(t.Context(), `INSERT INTO site_settings (id, require_approval) VALUES (true, true)
		ON CONFLICT (id) DO UPDATE SET require_approval = true`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := server.pool.Exec(context.Background(), `UPDATE site_settings SET require_approval = false`); err != nil {
			t.Error(err)
		}
	})

	created := toolData[content.Entry](t, callTool(t, session, "create_entry", entryArguments(uniqueSlug("mcp-gate"), "Needs approval")))
	for range 2 {
		got := toolData[content.Entry](t, callTool(t, session, "publish_entry", map[string]any{"id": created.ID.String()}))
		if got.Status != "pending_review" {
			t.Fatalf("publish_entry status = %q, want pending_review", got.Status)
		}
	}
	stored, err := server.entries.ListAll(t.Context(), content.ListFilter{Q: created.Slug})
	if err != nil {
		t.Fatal(err)
	}
	if len(stored) != 1 || stored[0].Status != "draft" || stored[0].ReviewState != content.ReviewInReview {
		t.Fatalf("stored entry = %+v, want a draft in review", stored)
	}
}
