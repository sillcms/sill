package mcpserver

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"gocms/api/internal/audit"
	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/media"
	"gocms/api/internal/menus"
	"gocms/api/internal/redirects"
	"gocms/api/internal/storage"
	"gocms/api/internal/terms"
	"gocms/api/internal/testdb"
)

func TestToolsListAnnotations(t *testing.T) {
	server := newServer(Deps{})
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	serverSession, err := server.Connect(t.Context(), serverTransport, nil)
	if err != nil {
		t.Fatalf("connect server: %v", err)
	}
	defer serverSession.Close()

	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "v0"}, nil)
	session, err := client.Connect(t.Context(), clientTransport, nil)
	if err != nil {
		t.Fatalf("connect client: %v", err)
	}
	defer session.Close()

	result, err := session.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatalf("list tools: %v", err)
	}
	readOnly := map[string]bool{
		"list_entries": true, "get_entry": true, "list_terms": true, "list_menus": true,
		"get_menu": true, "list_redirects": true, "list_media": true, "list_revisions": true,
		"search_entries": true,
	}
	additive := map[string]bool{"create_entry": true, "create_redirect": true, "submit_entry_for_review": true}
	destructive := map[string]bool{
		"update_entry": true, "publish_entry": true, "unpublish_entry": true,
		"set_entry_terms": true, "restore_revision": true, "publish_entry_draft": true,
		"delete_entry": true, "delete_redirect": true,
	}
	if len(result.Tools) != len(readOnly)+len(additive)+len(destructive) {
		t.Fatalf("tool count = %d, want %d", len(result.Tools), len(readOnly)+len(additive)+len(destructive))
	}
	seen := map[string]bool{}
	for _, tool := range result.Tools {
		seen[tool.Name] = true
		switch {
		case readOnly[tool.Name]:
			if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
				t.Errorf("%s annotations = %+v, want ReadOnlyHint", tool.Name, tool.Annotations)
			}
		case additive[tool.Name]:
			if tool.Annotations == nil || tool.Annotations.DestructiveHint == nil || *tool.Annotations.DestructiveHint {
				t.Errorf("%s annotations = %+v, want DestructiveHint false", tool.Name, tool.Annotations)
			}
		case destructive[tool.Name]:
			if tool.Annotations == nil || tool.Annotations.DestructiveHint == nil || !*tool.Annotations.DestructiveHint {
				t.Errorf("%s annotations = %+v, want DestructiveHint true", tool.Name, tool.Annotations)
			}
		default:
			t.Errorf("unexpected tool %s", tool.Name)
		}
		if tool.Description == "" {
			t.Errorf("%s has no description", tool.Name)
		}
	}
	for name := range seen {
		delete(readOnly, name)
		delete(additive, name)
		delete(destructive, name)
	}
	if len(readOnly)+len(additive)+len(destructive) != 0 {
		t.Errorf("missing tools: read-only %v, additive %v, destructive %v", readOnly, additive, destructive)
	}
}

type bearerTransport struct{ token string }

func (t bearerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.Header = req.Header.Clone()
	clone.Header.Set("Authorization", "Bearer "+t.token)
	return http.DefaultTransport.RoundTrip(clone)
}

type mcpTestServer struct {
	url      string
	auth     *auth.Store
	entries  *content.Store
	notifier *testdb.Notifier
	pool     *pgxpool.Pool
}

func newMCPTestServer(t *testing.T) mcpTestServer {
	t.Helper()
	pool := testdb.Open(t)
	notifier := &testdb.Notifier{}
	driver, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatalf("media storage: %v", err)
	}
	authStore := auth.NewStore(pool)
	entryStore := content.NewStore(pool, notifier)
	handler := NewHandler(Deps{
		Auth:         authStore,
		Audit:        audit.NewStore(pool),
		Store:        entryStore,
		Redirects:    redirects.NewStore(pool, notifier),
		Media:        media.NewStore(pool, driver, notifier, testdb.Jobs(t, pool)),
		Menus:        menus.NewStore(pool, notifier),
		Terms:        terms.NewStore(pool, notifier),
		MaxBodyBytes: 8 << 20,
	})
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return mcpTestServer{url: server.URL, auth: authStore, entries: entryStore, notifier: notifier, pool: pool}
}

func (s mcpTestServer) connect(t *testing.T, token string) *mcp.ClientSession {
	t.Helper()
	transport := &mcp.StreamableClientTransport{
		Endpoint:             s.url,
		HTTPClient:           &http.Client{Transport: bearerTransport{token: token}},
		DisableStandaloneSSE: true,
		MaxRetries:           -1,
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "v0"}, nil)
	session, err := client.Connect(t.Context(), transport, nil)
	if err != nil {
		t.Fatalf("connect MCP client: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func createToken(t *testing.T, authStore *auth.Store, role auth.Role) (string, auth.User) {
	t.Helper()
	user, err := authStore.CreateUser(t.Context(), uuid.NewString()+"@example.test", "Test user", role)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	plaintext, _, err := authStore.CreateToken(t.Context(), user.ID, "mcp test", nil)
	if err != nil {
		t.Fatalf("create token: %v", err)
	}
	return plaintext, user
}

func callTool(t *testing.T, session *mcp.ClientSession, name string, arguments any) *mcp.CallToolResult {
	t.Helper()
	result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: arguments})
	if err != nil {
		t.Fatalf("call %s: %v", name, err)
	}
	return result
}

func toolData[T any](t *testing.T, result *mcp.CallToolResult) T {
	t.Helper()
	if result.IsError {
		t.Fatalf("tool error: %s", toolText(t, result))
	}
	var envelope struct {
		Data T `json:"data"`
	}
	if err := json.Unmarshal([]byte(toolText(t, result)), &envelope); err != nil {
		t.Fatalf("decode tool output: %v", err)
	}
	return envelope.Data
}

func toolText(t *testing.T, result *mcp.CallToolResult) string {
	t.Helper()
	if len(result.Content) != 1 {
		t.Fatalf("tool content count = %d, want 1", len(result.Content))
	}
	text, ok := result.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("tool content type = %T, want TextContent", result.Content[0])
	}
	return text.Text
}

func uniqueSlug(prefix string) string {
	return prefix + "-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
}

func entryArguments(slug, title string) map[string]any {
	return map[string]any{"type": "post", "slug": slug, "lang": "en", "title": title}
}

func TestAuthorTokenCapabilitiesAndPublishTags(t *testing.T) {
	server := newMCPTestServer(t)
	authorToken, author := createToken(t, server.auth, auth.RoleAuthor)
	session := server.connect(t, authorToken)

	slug := uniqueSlug("mcp-author")
	created := toolData[content.Entry](t, callTool(t, session, "create_entry", entryArguments(slug, "First title")))
	if created.AuthorID == nil || *created.AuthorID != author.ID || created.Status != "draft" {
		t.Fatalf("created author/status = %v/%q", created.AuthorID, created.Status)
	}

	updateArgs := entryArguments(slug, "Updated title")
	updateArgs["id"] = created.ID.String()
	updated := toolData[content.Entry](t, callTool(t, session, "update_entry", updateArgs))
	if updated.Title != "Updated title" {
		t.Fatalf("updated title = %q", updated.Title)
	}

	other, err := server.auth.CreateUser(t.Context(), uuid.NewString()+"@example.test", "Other author", auth.RoleAuthor)
	if err != nil {
		t.Fatalf("create other user: %v", err)
	}
	otherEntry, err := server.entries.Create(t.Context(), content.Input{
		Type: "post", Slug: uniqueSlug("other-author"), Lang: "en", Title: "Other author's entry",
	}, &other)
	if err != nil {
		t.Fatalf("create other entry: %v", err)
	}
	deleted := callTool(t, session, "delete_entry", map[string]any{"id": otherEntry.ID.String()})
	if !deleted.IsError || toolText(t, deleted) != "forbidden" {
		t.Fatalf("delete other entry error = %v %q, want forbidden tool error", deleted.IsError, toolText(t, deleted))
	}

	published := toolData[content.Entry](t, callTool(t, session, "publish_entry", map[string]any{"id": created.ID.String()}))
	if published.Status != "published" {
		t.Fatalf("published status = %q", published.Status)
	}
	batches := server.notifier.Calls()
	if len(batches) != 1 {
		t.Fatalf("publish notifier batches = %#v, want one", batches)
	}
	wantTags := []string{
		"entry:" + created.ID.String(),
		"group:" + created.TranslationGroup.String(),
		"list:post:en",
		"lang:en",
	}
	if !reflect.DeepEqual(batches[0], wantTags) {
		t.Fatalf("publish tags = %#v, want %#v", batches[0], wantTags)
	}

	liveEdit := entryArguments(slug, "Live edit")
	liveEdit["id"] = created.ID.String()
	liveEdit["expected_version"] = published.Version - 1
	if stale := callTool(t, session, "update_entry", liveEdit); !stale.IsError {
		t.Fatal("update_entry with a stale expected_version succeeded")
	}
	liveEdit["expected_version"] = published.Version
	drafted := toolData[content.Entry](t, callTool(t, session, "update_entry", liveEdit))
	if !drafted.HasDraft || drafted.Title != "Live edit" || len(server.notifier.Calls()) != 1 {
		t.Fatalf("update of a published entry = %+v with %d notifier batches, want a working draft and no purge",
			drafted, len(server.notifier.Calls()))
	}
	live := toolData[content.Entry](t, callTool(t, session, "publish_entry_draft", map[string]any{"id": created.ID.String()}))
	if live.Title != "Live edit" || live.HasDraft || len(server.notifier.Calls()) != 2 {
		t.Fatalf("publish_entry_draft = %+v with %d notifier batches, want the edit live and one purge",
			live, len(server.notifier.Calls()))
	}
}

func TestMissingAndBadTokensGetUnauthorizedBeforeMCP(t *testing.T) {
	server := newMCPTestServer(t)
	body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`
	for _, token := range []string{"", auth.TokenPrefix + strings.Repeat("0", 64)} {
		req, err := http.NewRequest(http.MethodPost, server.url, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("post initialize: %v", err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("token %q status = %d, want 401", token, resp.StatusCode)
		}
	}
}

func TestEntryToolsRefuseABodyOverTheByteLimit(t *testing.T) {
	server := newMCPTestServer(t)
	token, _ := createToken(t, server.auth, auth.RoleAdministrator)
	session := server.connect(t, token)
	created := toolData[content.Entry](t, callTool(t, session, "create_entry", entryArguments(uniqueSlug("mcp-size"), "Small")))

	args := entryArguments(uniqueSlug("mcp-size"), "Large")
	args["body"] = []map[string]any{{"_type": "block", "children": []any{}, "pad": strings.Repeat("x", content.MaxBodyBytes)}}
	if res := callTool(t, session, "create_entry", args); !res.IsError || !strings.Contains(toolText(t, res), "2 MiB") {
		t.Fatalf("create_entry over the limit: isError %v, want an error naming 2 MiB", res.IsError)
	}
	args["id"] = created.ID.String()
	if res := callTool(t, session, "update_entry", args); !res.IsError || !strings.Contains(toolText(t, res), "2 MiB") {
		t.Fatalf("update_entry over the limit: isError %v, want an error naming 2 MiB", res.IsError)
	}
}

func TestBodiesUpToTheAdminLimitAreAccepted(t *testing.T) {
	server := newMCPTestServer(t)
	token, _ := createToken(t, server.auth, auth.RoleAdministrator)
	// Above the SDK's 4 MiB default, below the 8 MiB limit the server was given.
	pad := strings.Repeat("x", 5<<20)
	body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"` + pad + `"}}}`
	req, err := http.NewRequest(http.MethodPost, server.url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("post initialize: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200 for a body under the configured limit", resp.StatusCode)
	}
}
