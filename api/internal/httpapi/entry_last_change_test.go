package httpapi

import (
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/auth"
)

type lastChangeRow struct {
	RevisionNote string `json:"revision_note"`
	UpdatedBy    struct {
		ID    uuid.UUID `json:"id"`
		Name  string    `json:"name"`
		Agent string    `json:"agent"`
	} `json:"updated_by"`
}

type lastChangePage struct {
	Data      []lastChangeRow   `json:"data"`
	TagCounts []json.RawMessage `json:"tag_counts"`
}

func createLastChangeEntry(t *testing.T, app *fiber.App, token, slug, note string) {
	t.Helper()
	body := map[string]any{
		"type": "post", "slug": slug, "lang": "en", "title": "Gift cards FAQ",
	}
	if note != "" {
		body["revision_note"] = note
	}
	status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries", token, body)
	if status != http.StatusCreated {
		t.Fatalf("create = %d %s", status, raw)
	}
}

func listLastChange(t *testing.T, app *fiber.App, token, slug string) lastChangePage {
	t.Helper()
	status, raw := apiRequest(t, app, http.MethodGet, "/api/v1/admin/entries?q="+slug, token, nil)
	if status != http.StatusOK {
		t.Fatalf("list = %d %s", status, raw)
	}
	var page lastChangePage
	if err := json.Unmarshal(raw, &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Data) != 1 {
		t.Fatalf("listed %d entries, want 1: %s", len(page.Data), raw)
	}
	return page
}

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
	createLastChangeEntry(t, app, token, slug, "Updated refund answer")

	page := listLastChange(t, app, token, slug)
	got := page.Data[0]
	if got.RevisionNote != "Updated refund answer" || got.UpdatedBy.ID != editor.ID ||
		got.UpdatedBy.Name != "Omer Katz" || got.UpdatedBy.Agent != "Claude" {
		t.Errorf("row = %+v, want the note and Claude acting for Omer Katz", got)
	}
	if page.TagCounts == nil {
		t.Error("tag_counts missing")
	}
}

func TestEntryListShowsUnnamedTokenAsAgent(t *testing.T) {
	app, pool := testApp(t)
	ctx := t.Context()
	authStore := auth.NewStore(pool)
	editor, err := authStore.CreateUser(ctx, uuid.NewString()+"@example.test", "Omer Katz", auth.RoleEditor)
	if err != nil {
		t.Fatal(err)
	}
	token, meta, err := authStore.CreateToken(ctx, editor.ID, "   ", nil)
	if err != nil {
		t.Fatal(err)
	}
	slug := "unnamed-agent-" + uuid.NewString()[:8]
	createLastChangeEntry(t, app, token, slug, "")

	got := listLastChange(t, app, token, slug).Data[0]
	wantAgent := "API token ending " + meta.Last4
	if got.UpdatedBy.ID != editor.ID || got.UpdatedBy.Agent != wantAgent {
		t.Errorf("row = %+v, want %q acting for Omer Katz", got, wantAgent)
	}
}

func TestEntryListShowsOAuthAgent(t *testing.T) {
	app, pool := testApp(t)
	ctx := t.Context()
	authStore := auth.NewStore(pool)
	editor, err := authStore.CreateUser(ctx, uuid.NewString()+"@example.test", "Omer Katz", auth.RoleEditor)
	if err != nil {
		t.Fatal(err)
	}
	clientID := "agent-client-" + uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO oauth_clients (client_id, name, redirect_uris) VALUES ($1, 'Zed', $2)`,
		clientID, []string{"https://agent.example/callback"}); err != nil {
		t.Fatalf("create OAuth client: %v", err)
	}
	token := "oauth-" + uuid.NewString()
	hash := sha256.Sum256([]byte(token))
	if _, err := pool.Exec(ctx, `INSERT INTO oauth_access_tokens (token_hash, user_id, client_id, scopes, expires_at)
		VALUES ($1, $2, $3, $4, now() + interval '1 hour')`, hash[:], editor.ID, clientID,
		[]string{string(auth.CapEntriesRead), string(auth.CapEntriesCreate)}); err != nil {
		t.Fatalf("create OAuth access token: %v", err)
	}
	slug := "oauth-agent-" + uuid.NewString()[:8]
	createLastChangeEntry(t, app, token, slug, "")

	got := listLastChange(t, app, token, slug).Data[0]
	if got.UpdatedBy.ID != editor.ID || got.UpdatedBy.Name != "Omer Katz" || got.UpdatedBy.Agent != "Zed" {
		t.Errorf("row = %+v, want Zed acting for Omer Katz", got)
	}
}
