package mcpserver

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/media"
	"gocms/api/internal/storage"
	"gocms/api/internal/testdb"
)

func TestListEntriesFiltersBeforeTheLimit(t *testing.T) {
	pool := testdb.Open(t)
	notifier := &testdb.Notifier{}
	authStore := auth.NewStore(pool)
	server := httptest.NewServer(NewHandler(Deps{Auth: authStore, Store: content.NewStore(pool, notifier), MaxBodyBytes: 1 << 20}))
	t.Cleanup(server.Close)
	token, _ := createToken(t, authStore, auth.RoleAdministrator)

	if _, err := pool.Exec(t.Context(), `INSERT INTO entries (id, type, slug, lang, translation_group, title, updated_at)
		VALUES (gen_random_uuid(), 'page', 'old-page', 'en', gen_random_uuid(), 'Old page', now() - interval '1 day')`); err != nil {
		t.Fatalf("insert page: %v", err)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO entries (id, type, slug, lang, translation_group, title)
		SELECT gen_random_uuid(), 'post', 'post-' || n, 'en', gen_random_uuid(), 'Post ' || n
		FROM generate_series(1, 500) AS n`); err != nil {
		t.Fatalf("insert posts: %v", err)
	}

	session := mcpTestServer{url: server.URL}.connect(t, token)
	pages := toolData[[]content.Entry](t, callTool(t, session, "list_entries", map[string]any{"type": "page"}))
	if len(pages) != 1 || pages[0].Slug != "old-page" {
		t.Fatalf("list_entries type=page = %d entries, want the one page behind 500 newer posts", len(pages))
	}

	first := toolData[[]content.Entry](t, callTool(t, session, "list_entries", map[string]any{"type": "post", "limit": 2}))
	second := toolData[[]content.Entry](t, callTool(t, session, "list_entries", map[string]any{"type": "post", "limit": 2, "offset": 2}))
	if len(first) != 2 || len(second) != 2 || first[1].ID == second[0].ID {
		t.Fatalf("list_entries offset did not page: first %d, second %d", len(first), len(second))
	}

	found := toolData[[]content.Entry](t, callTool(t, session, "list_entries", map[string]any{"q": "OLD PAGE"}))
	if len(found) != 1 || found[0].Slug != "old-page" {
		t.Fatalf("list_entries q=OLD PAGE = %d entries, want only old-page", len(found))
	}
	group := toolData[[]content.Entry](t, callTool(t, session, "list_entries", map[string]any{"translation_group": found[0].TranslationGroup.String()}))
	if len(group) != 1 || group[0].ID != found[0].ID {
		t.Fatalf("list_entries translation_group = %d entries, want only old-page", len(group))
	}
}

func TestListMediaRejectsNegativeOffset(t *testing.T) {
	pool := testdb.Open(t)
	driver, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatalf("media storage: %v", err)
	}
	authStore := auth.NewStore(pool)
	server := httptest.NewServer(NewHandler(Deps{Auth: authStore, Media: media.NewStore(pool, driver, &testdb.Notifier{}, testdb.Jobs(t, pool)), MaxBodyBytes: 1 << 20}))
	t.Cleanup(server.Close)
	token, _ := createToken(t, authStore, auth.RoleAdministrator)

	session := mcpTestServer{url: server.URL}.connect(t, token)
	result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "list_media", Arguments: map[string]any{"offset": -1}})
	if err == nil && !result.IsError {
		t.Fatal("list_media offset -1 succeeded, want it rejected")
	}
	if err == nil {
		if text := toolText(t, result); text == "" || containsSQL(text) {
			t.Fatalf("list_media offset -1 error = %q, want a validation message without SQL", text)
		}
	}
}

func containsSQL(s string) bool {
	for _, word := range []string{"OFFSET", "SQLSTATE", "SELECT"} {
		if strings.Contains(s, word) {
			return true
		}
	}
	return false
}
