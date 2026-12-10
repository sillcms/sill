package httpapi

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/auth"
)

// A save made with an API token shows on the list as that token, an agent,
// acting for its user, with the note the save carried.
func TestEntryListShowsAgentAndNote(t *testing.T) {
	app, pool := testApp(t)
	ctx := t.Context()
	authStore := auth.NewStore(pool)
	editor, err := authStore.CreateUser(ctx, uuid.NewString()+"@example.test", "Omer Katz", auth.RoleEditor)
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := authStore.CreateToken(ctx, editor.ID, "Claude", nil)
	if err != nil {
		t.Fatal(err)
	}
	slug := "agent-" + uuid.NewString()[:8]
	status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries", token, map[string]any{
		"type": "post", "slug": slug, "lang": "en", "title": "Gift cards FAQ", "revision_note": "Updated refund answer",
	})
	if status != http.StatusCreated {
		t.Fatalf("create = %d %s", status, raw)
	}

	status, raw = apiRequest(t, app, http.MethodGet, "/api/v1/admin/entries?q="+slug, token, nil)
	if status != http.StatusOK {
		t.Fatalf("list = %d %s", status, raw)
	}
	var page struct {
		Data []struct {
			RevisionNote string `json:"revision_note"`
			UpdatedBy    struct {
				ID    uuid.UUID `json:"id"`
				Name  string    `json:"name"`
				Agent string    `json:"agent"`
			} `json:"updated_by"`
		} `json:"data"`
		TagCounts []json.RawMessage `json:"tag_counts"`
	}
	if err := json.Unmarshal(raw, &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Data) != 1 {
		t.Fatalf("listed %d entries, want 1: %s", len(page.Data), raw)
	}
	got := page.Data[0]
	if got.RevisionNote != "Updated refund answer" || got.UpdatedBy.ID != editor.ID ||
		got.UpdatedBy.Name != "Omer Katz" || got.UpdatedBy.Agent != "Claude" {
		t.Errorf("row = %+v, want the note and Claude acting for Omer Katz", got)
	}
	if page.TagCounts == nil {
		t.Errorf("tag_counts missing: %s", raw)
	}
}
