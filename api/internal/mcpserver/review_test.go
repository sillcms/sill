package mcpserver

import (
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
