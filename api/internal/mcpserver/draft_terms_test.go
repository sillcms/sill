package mcpserver

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/terms"
)

// Acceptance check 3 of https://github.com/sillcms/sill/issues/404: while the
// site requires approval, set_entry_terms on a published entry fills its
// working draft and leaves the live terms alone.
func TestSetEntryTermsOnLiveEntryWaitsInDraft(t *testing.T) {
	server := newMCPTestServer(t)
	agentToken, _ := createToken(t, server.auth, auth.RoleEditor)
	session := server.connect(t, agentToken)
	termStore := terms.NewStore(server.pool, server.notifier)
	tag := func(slug string) terms.Term {
		term, err := termStore.Create(t.Context(), terms.Input{Taxonomy: "tag", Lang: "en", Slug: uniqueSlug(slug), Name: uniqueSlug(slug), SEO: json.RawMessage(`{}`)})
		if err != nil {
			t.Fatal(err)
		}
		return term
	}
	t1, t2 := tag("t1"), tag("t2")

	created := toolData[content.Entry](t, callTool(t, session, "create_entry", entryArguments(uniqueSlug("mcp-terms"), "Live")))
	callTool(t, session, "set_entry_terms", map[string]any{"id": created.ID.String(), "term_ids": []string{t1.ID.String()}})
	callTool(t, session, "publish_entry", map[string]any{"id": created.ID.String()})
	if _, err := server.pool.Exec(t.Context(), `INSERT INTO site_settings (id, require_approval) VALUES (true, true)
		ON CONFLICT (id) DO UPDATE SET require_approval = true`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := server.pool.Exec(context.Background(), `UPDATE site_settings SET require_approval = false`); err != nil {
			t.Error(err)
		}
	})
	server.notifier.Reset()

	got := toolData[[]terms.Term](t, callTool(t, session, "set_entry_terms",
		map[string]any{"id": created.ID.String(), "term_ids": []string{t1.ID.String(), t2.ID.String()}}))
	if len(got) != 2 {
		t.Fatalf("set_entry_terms returned %d terms, want t1 and t2", len(got))
	}
	var live []uuid.UUID
	if err := server.pool.QueryRow(t.Context(), `SELECT array_agg(term_id) FROM entry_terms WHERE entry_id = $1`, created.ID).Scan(&live); err != nil {
		t.Fatal(err)
	}
	if len(live) != 1 || live[0] != t1.ID {
		t.Fatalf("live terms = %v, want t1 only", live)
	}
	if tags := server.notifier.Tags(); len(tags) != 0 {
		t.Fatalf("publish tags = %v, want none", tags)
	}
}
