package mcpserver

import (
	"fmt"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/db"
	"gocms/api/internal/testdb"
)

func TestSearchEntries(t *testing.T) {
	pool := testdb.Open(t)
	authStore := auth.NewStore(pool)
	server := httptest.NewServer(NewHandler(Deps{Auth: authStore, Store: content.NewStore(pool, &testdb.Notifier{}), MaxBodyBytes: 1 << 20}))
	t.Cleanup(server.Close)
	adminToken, admin := createToken(t, authStore, auth.RoleAdministrator)
	contributorToken, contributor := createToken(t, authStore, auth.RoleContributor)

	if _, err := pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix) VALUES ('de', 'de') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatalf("insert language: %v", err)
	}
	word := "zq" + uuid.NewString()[:8]
	insert := func(lang, status, title string, author uuid.UUID) {
		t.Helper()
		body := `[{"_type":"block","children":[{"_type":"span","text":"The harbour keeps the ` + word + ` lamp lit all night."}]}]`
		if _, err := pool.Exec(t.Context(), `INSERT INTO entries (id, type, slug, lang, translation_group, title, status, body, author_id)
			VALUES (gen_random_uuid(), 'post', $1, $2, gen_random_uuid(), $3, $4, $5::jsonb, $6)`,
			uniqueSlug("search"), lang, title, status, body, author); err != nil {
			t.Fatalf("insert entry: %v", err)
		}
	}
	insert("en", "draft", "Admin draft "+word, admin.ID)
	insert("de", "published", "Deutscher Beitrag", admin.ID)
	insert("en", "trash", "Trashed "+word, admin.ID)
	insert("en", "draft", "Contributor draft", contributor.ID)

	adminSession := mcpTestServer{url: server.URL}.connect(t, adminToken)

	all := toolData[[]content.EntryHit](t, callTool(t, adminSession, "search_entries", map[string]any{"query": word}))
	if len(all) != 3 {
		t.Fatalf("admin search = %d hits, want 3 (trash excluded)", len(all))
	}
	if all[0].Title != "Admin draft "+word {
		t.Errorf("first hit = %q, want the title match ranked first", all[0].Title)
	}
	for _, h := range all {
		if h.Status == "trash" {
			t.Errorf("search returned trashed entry %q", h.Title)
		}
		if h.Snippet == "" || h.Rank <= 0 || h.ID == uuid.Nil || h.Lang == "" {
			t.Errorf("hit %+v is missing snippet, rank, id or language", h)
		}
	}

	german := toolData[[]content.EntryHit](t, callTool(t, adminSession, "search_entries", map[string]any{"query": word, "lang": "de"}))
	if len(german) != 1 || german[0].Lang != "de" || german[0].Title != "Deutscher Beitrag" {
		t.Fatalf("search lang=de = %+v, want only the German entry", german)
	}

	contributorSession := mcpTestServer{url: server.URL}.connect(t, contributorToken)
	own := toolData[[]content.EntryHit](t, callTool(t, contributorSession, "search_entries", map[string]any{"query": word}))
	if len(own) != 1 || own[0].Title != "Contributor draft" {
		t.Fatalf("contributor search = %+v, want only their own draft, none of the administrator's", own)
	}
}

func TestSearchEntriesClampsLimit(t *testing.T) {
	pool := testdb.Open(t)
	authStore := auth.NewStore(pool)
	server := httptest.NewServer(NewHandler(Deps{Auth: authStore, Store: content.NewStore(pool, &testdb.Notifier{}), MaxBodyBytes: 1 << 20}))
	t.Cleanup(server.Close)
	token, _ := createToken(t, authStore, auth.RoleAdministrator)

	word := "zq" + uuid.NewString()[:8]
	if _, err := pool.Exec(t.Context(), `INSERT INTO entries (id, type, slug, lang, translation_group, title)
		SELECT gen_random_uuid(), 'post', $1 || '-' || n, 'en', gen_random_uuid(), $1 || ' ' || n
		FROM generate_series(1, 120) AS n`, word); err != nil {
		t.Fatalf("insert entries: %v", err)
	}

	session := mcpTestServer{url: server.URL}.connect(t, token)
	for _, tc := range []struct {
		limit any
		want  int
	}{
		{nil, 20},
		{0, 20},
		{5, 5},
		{500, 100},
	} {
		args := map[string]any{"query": word}
		if tc.limit != nil {
			args["limit"] = tc.limit
		}
		hits := toolData[[]content.EntryHit](t, callTool(t, session, "search_entries", args))
		if len(hits) != tc.want {
			t.Errorf("search limit %v = %d hits, want %d", tc.limit, len(hits), tc.want)
		}
	}
}

func TestSearchEntriesRejectsUnknownMode(t *testing.T) {
	pool := testdb.Open(t)
	authStore := auth.NewStore(pool)
	server := httptest.NewServer(NewHandler(Deps{Auth: authStore, Store: content.NewStore(pool, &testdb.Notifier{}), MaxBodyBytes: 1 << 20}))
	t.Cleanup(server.Close)
	token, _ := createToken(t, authStore, auth.RoleAdministrator)
	session := mcpTestServer{url: server.URL}.connect(t, token)

	keyword := callTool(t, session, "search_entries", map[string]any{"query": "anything", "mode": "keyword"})
	if keyword.IsError {
		t.Fatalf("mode keyword failed: %s", toolText(t, keyword))
	}
	result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "search_entries", Arguments: map[string]any{"query": "anything", "mode": "semantic"}})
	if err == nil && !result.IsError {
		t.Fatal("search_entries mode semantic succeeded, want it rejected")
	}
}

func TestSafeToolErrorNamesSearchTimeout(t *testing.T) {
	err := safeToolError(t.Context(), "search_entries", fmt.Errorf("search entries: %w", content.ErrSearchTimeout))
	if got, want := err.Error(), "search timed out"; got != want {
		t.Fatalf("safeToolError = %q, want %q", got, want)
	}
}

func TestSafeToolErrorGivesAPersonFacingConflict(t *testing.T) {
	msg := "what you may publish changed; reload the page and try again"
	if got := safeToolError(t.Context(), "publish_entry", db.Conflict(msg)); got == nil || got.Error() != msg {
		t.Errorf("safeToolError = %v, want %q", got, msg)
	}
}
