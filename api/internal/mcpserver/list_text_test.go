package mcpserver

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/model"
	"gocms/api/internal/testdb"
)

func listTextModel(t *testing.T) *model.Model {
	t.Helper()
	m, err := model.New(model.Type{Key: "post", Label: "Posts", Singular: "post", Plural: "posts", Icon: "box", ListColumns: []string{"title"}, Fields: []model.Field{model.Textarea("notes")}})
	if err != nil {
		t.Fatalf("model: %v", err)
	}
	return m
}

func listTextServer(t *testing.T) mcpTestServer {
	t.Helper()
	pool := testdb.Open(t)
	notifier := &testdb.Notifier{}
	authStore := auth.NewStore(pool)
	entryStore := content.NewStore(pool, notifier).WithModel(listTextModel(t))
	server := httptest.NewServer(NewHandler(Deps{Auth: authStore, Store: entryStore, MaxBodyBytes: 8 << 20}))
	t.Cleanup(server.Close)
	return mcpTestServer{url: server.URL, auth: authStore, entries: entryStore, notifier: notifier, pool: pool}
}

func portableText(size int) json.RawMessage {
	raw, err := json.Marshal([]any{map[string]any{
		"_type":    "block",
		"children": []any{map[string]any{"_type": "span", "text": strings.Repeat("x", size)}},
	}})
	if err != nil {
		panic(err)
	}
	return raw
}

func customFields(size int) json.RawMessage {
	if size == 0 {
		return json.RawMessage(`{}`)
	}
	raw, err := json.Marshal(map[string]string{"notes": strings.Repeat("y", size)})
	if err != nil {
		panic(err)
	}
	return raw
}

func seoText(size int) json.RawMessage {
	raw, err := json.Marshal(map[string]string{"description": strings.Repeat("z", size)})
	if err != nil {
		panic(err)
	}
	return raw
}

func insertListTextEntry(t *testing.T, pool *pgxpool.Pool, slug string, bodySize, fieldSize int, updatedAt string) uuid.UUID {
	t.Helper()
	return insertListTextEntryParts(t, pool, slug, portableText(bodySize), customFields(fieldSize), json.RawMessage(`{}`), "", updatedAt)
}

func insertListTextEntryParts(t *testing.T, pool *pgxpool.Pool, slug string, body, fields, seo json.RawMessage, excerpt, updatedAt string) uuid.UUID {
	t.Helper()
	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO entries (id, type, slug, lang, translation_group, status, title, body, seo, fields, excerpt, updated_at)
		VALUES ($1, 'post', $2, 'en', $3, 'draft', $2, $4::jsonb, $5::jsonb, $6::jsonb, $7, $8)`,
		id, slug, uuid.New(), body, seo, fields, excerpt, updatedAt); err != nil {
		t.Fatalf("insert %s: %v", slug, err)
	}
	return id
}

func listEntryRows(t *testing.T, result *mcp.CallToolResult) []map[string]json.RawMessage {
	t.Helper()
	if result.IsError {
		t.Fatalf("tool error: %s", toolText(t, result))
	}
	var envelope struct {
		Data []map[string]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal([]byte(toolText(t, result)), &envelope); err != nil {
		t.Fatalf("decode list rows: %v", err)
	}
	return envelope.Data
}

func hasTrue(rows []map[string]json.RawMessage, i int, name string) bool {
	var value bool
	return json.Unmarshal(rows[i][name], &value) == nil && value
}

func TestListEntriesCutsTextsAtOneMiB(t *testing.T) {
	server := listTextServer(t)
	prefix := uniqueSlug("list-text")
	_ = insertListTextEntry(t, server.pool, prefix+"-first", 340*1024, 0, "2026-01-01T00:00:04Z")
	_ = insertListTextEntry(t, server.pool, prefix+"-second", 250*1024, 300*1024, "2026-01-01T00:00:03Z")
	third := insertListTextEntry(t, server.pool, prefix+"-third", 200*1024, 0, "2026-01-01T00:00:02Z")
	insertListTextEntry(t, server.pool, prefix+"-short", 20, 0, "2026-01-01T00:00:01Z")
	token, _ := createToken(t, server.auth, auth.RoleAdministrator)
	session := server.connect(t, token)
	rows := listEntryRows(t, callTool(t, session, "list_entries", map[string]any{"q": prefix, "limit": 10}))
	if len(rows) != 4 {
		t.Fatalf("list_entries returned %d rows, want 4", len(rows))
	}
	for i, wantBody := range []bool{true, true, false, false} {
		_, body := rows[i]["body"]
		_, fields := rows[i]["fields"]
		if body != wantBody || fields != wantBody {
			t.Errorf("row %d body present %t fields present %t, want both %t", i, body, fields, wantBody)
		}
		if omitted := hasTrue(rows, i, "body_omitted"); omitted == wantBody {
			t.Errorf("row %d body_omitted true %t, want %t", i, omitted, !wantBody)
		}
		if _, present := rows[i]["body_omitted"]; present == wantBody {
			t.Errorf("row %d body_omitted present %t, want %t", i, present, !wantBody)
		}
		if rows[i]["title"] == nil || rows[i]["version"] == nil || rows[i]["id"] == nil {
			t.Errorf("row %d loses its small fields: %v", i, rows[i])
		}
	}

	entry := toolData[content.Entry](t, callTool(t, session, "get_entry", map[string]any{"id": third.String()}))
	if len(entry.Body) < 200*1024 {
		t.Errorf("get_entry body length = %d, want the full text of the omitted row", len(entry.Body))
	}
}

func TestListEntriesLeavesOutAShortEntryAfterAnOversizedFirstOne(t *testing.T) {
	server := listTextServer(t)
	prefix := uniqueSlug("list-text-top")
	oversized := insertListTextEntry(t, server.pool, prefix+"-oversized", 1100*1024, 0, "2026-01-01T00:00:02Z")
	insertListTextEntry(t, server.pool, prefix+"-short", 20, 0, "2026-01-01T00:00:01Z")

	token, _ := createToken(t, server.auth, auth.RoleAdministrator)
	session := server.connect(t, token)
	rows := listEntryRows(t, callTool(t, session, "list_entries", map[string]any{"q": prefix, "limit": 10}))
	if len(rows) != 2 {
		t.Fatalf("list_entries returned %d rows, want 2", len(rows))
	}
	for i := range rows {
		if _, body := rows[i]["body"]; body {
			t.Errorf("row %d has a body, want the oversized first row to end the texts", i)
		}
		if !hasTrue(rows, i, "body_omitted") {
			t.Errorf("row %d has no body_omitted true", i)
		}
	}
	entry := toolData[content.Entry](t, callTool(t, session, "get_entry", map[string]any{"id": oversized.String()}))
	if len(entry.Body) < 1100*1024 {
		t.Errorf("get_entry body length = %d, want the full oversized text", len(entry.Body))
	}
}

func TestListEntriesCountsSEOAndExcerptInTheTextLimit(t *testing.T) {
	server := listTextServer(t)
	prefix := uniqueSlug("list-text-seo")
	insertListTextEntryParts(t, server.pool, prefix+"-first", portableText(20), customFields(0), seoText(600*1024), "", "2026-01-01T00:00:03Z")
	insertListTextEntryParts(t, server.pool, prefix+"-second", portableText(20), customFields(0), json.RawMessage(`{}`), strings.Repeat("e", 500*1024), "2026-01-01T00:00:02Z")
	insertListTextEntryParts(t, server.pool, prefix+"-third", portableText(20), customFields(0), json.RawMessage(`{"title":"kept"}`), "kept", "2026-01-01T00:00:01Z")

	token, _ := createToken(t, server.auth, auth.RoleAdministrator)
	session := server.connect(t, token)
	rows := listEntryRows(t, callTool(t, session, "list_entries", map[string]any{"q": prefix, "limit": 10}))
	if len(rows) != 3 {
		t.Fatalf("list_entries returned %d rows, want 3", len(rows))
	}
	for i, wantBody := range []bool{true, false, false} {
		_, body := rows[i]["body"]
		if body != wantBody {
			t.Errorf("row %d body present %t, want %t", i, body, wantBody)
		}
		if hasTrue(rows, i, "body_omitted") == wantBody {
			t.Errorf("row %d body_omitted = %t, want %t", i, hasTrue(rows, i, "body_omitted"), !wantBody)
		}
		if rows[i]["seo"] == nil || rows[i]["excerpt"] == nil {
			t.Errorf("row %d loses seo or excerpt: seo %v excerpt %v", i, rows[i]["seo"], rows[i]["excerpt"])
		}
	}
	if string(rows[1]["seo"]) != `{}` {
		t.Errorf("row 1 seo = %s, want the empty object kept", rows[1]["seo"])
	}
	if string(rows[2]["seo"]) != `{"title":"kept"}` {
		t.Errorf("row 2 seo = %s, want the kept title", rows[2]["seo"])
	}
	var excerpt string
	if err := json.Unmarshal(rows[1]["excerpt"], &excerpt); err != nil || len(excerpt) != 500*1024 {
		t.Errorf("row 1 excerpt length = %d, want %d", len(excerpt), 500*1024)
	}
	if err := json.Unmarshal(rows[2]["excerpt"], &excerpt); err != nil || excerpt != "kept" {
		t.Errorf("row 2 excerpt = %q, want kept", excerpt)
	}
}

func findSchemaProperty(node any, name string) map[string]any {
	object, ok := node.(map[string]any)
	if !ok {
		return nil
	}
	if properties, ok := object["properties"].(map[string]any); ok {
		if found, ok := properties[name].(map[string]any); ok {
			return found
		}
	}
	for _, value := range object {
		switch child := value.(type) {
		case map[string]any:
			if found := findSchemaProperty(child, name); found != nil {
				return found
			}
		case []any:
			for _, item := range child {
				if found := findSchemaProperty(item, name); found != nil {
					return found
				}
			}
		}
	}
	return nil
}

func TestListEntriesOutputSchemaDescribesTheTextLimit(t *testing.T) {
	session := inMemorySession(t)
	listed, err := session.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatalf("list tools: %v", err)
	}
	for _, tool := range listed.Tools {
		if tool.Name != "list_entries" {
			continue
		}
		raw, err := json.Marshal(tool.OutputSchema)
		if err != nil {
			t.Fatalf("marshal output schema: %v", err)
		}
		var document any
		if err := json.Unmarshal(raw, &document); err != nil {
			t.Fatalf("decode output schema: %v", err)
		}
		var shape struct {
			Properties struct {
				Data struct {
					Items struct {
						Required []string `json:"required"`
					} `json:"items"`
				} `json:"data"`
			} `json:"properties"`
		}
		if err := json.Unmarshal(raw, &shape); err != nil {
			t.Fatalf("decode output schema shape: %v", err)
		}
		for _, name := range shape.Properties.Data.Items.Required {
			if name == "body" {
				t.Errorf("list_entries output schema requires body")
			}
		}
		omitted := findSchemaProperty(document, "body_omitted")
		if omitted == nil {
			t.Fatalf("list_entries output schema has no body_omitted: %s", raw)
		}
		description, _ := omitted["description"].(string)
		if !strings.Contains(description, "1 MiB") || !strings.Contains(description, "seo") || !strings.Contains(description, "excerpt") || !strings.Contains(description, "custom fields") {
			t.Errorf("body_omitted description = %q, want the 1 MiB limit over seo, excerpts and custom fields", description)
		}
		body := findSchemaProperty(document, "body")
		bodyDescription, _ := body["description"].(string)
		if !strings.Contains(bodyDescription, "body_omitted") {
			t.Errorf("body description = %q, want it to say when list_entries leaves body out", bodyDescription)
		}
		return
	}
	t.Fatal("list_entries not listed")
}

func TestSubscriptionsListenIsRefusedBeforeOpeningAStream(t *testing.T) {
	server := newMCPTestServer(t)
	token, _ := createToken(t, server.auth, auth.RoleAdministrator)

	session := server.connect(t, token)
	capabilities := session.InitializeResult().Capabilities
	if capabilities.Tools != nil && capabilities.Tools.ListChanged || capabilities.Prompts != nil && capabilities.Prompts.ListChanged {
		t.Fatalf("initialize offers list change subscriptions: %+v", capabilities)
	}

	body := `{"jsonrpc":"2.0","id":1,"method":"subscriptions/listen","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientInfo":{"name":"test","version":"1"},"io.modelcontextprotocol/clientCapabilities":{}},"notifications":{"toolsListChanged":true}}}`
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, server.url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("MCP-Protocol-Version", "2026-07-28")
	req.Header.Set("Mcp-Method", "subscriptions/listen")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("subscriptions/listen did not answer a refusal: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("subscriptions/listen status = %d, want 404", resp.StatusCode)
	}
	if strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		t.Errorf("subscriptions/listen opened an event stream")
	}
}

func TestSubscriptionsListenOnAnOlderProtocolGetsAnEmptyAcknowledgement(t *testing.T) {
	server := newMCPTestServer(t)
	token, _ := createToken(t, server.auth, auth.RoleAdministrator)

	body := `{"jsonrpc":"2.0","id":1,"method":"subscriptions/listen","params":{"notifications":{"toolsListChanged":true,"promptsListChanged":true}}}`
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, server.url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("MCP-Protocol-Version", "2025-11-25")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("subscriptions/listen did not answer: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("subscriptions/listen status = %d, want 200", resp.StatusCode)
	}
	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		t.Errorf("subscriptions/listen content type = %q, want an event stream", resp.Header.Get("Content-Type"))
	}
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("subscriptions/listen did not end at once: %v", err)
	}
	text := string(data)
	if !strings.Contains(text, `"method":"notifications/subscriptions/acknowledged"`) || !strings.Contains(text, `"notifications":{}`) {
		t.Errorf("subscriptions/listen stream = %q, want an empty acknowledgement", text)
	}
	if !strings.Contains(text, `"id":1`) {
		t.Errorf("subscriptions/listen stream = %q, want its result", text)
	}
}
