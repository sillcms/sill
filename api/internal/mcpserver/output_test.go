package mcpserver

import (
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"net/http/httptest"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/media"
	"gocms/api/internal/menus"
	"gocms/api/internal/redirects"
	"gocms/api/internal/storage"
	"gocms/api/internal/terms"
	"gocms/api/internal/testdb"
)

// listedOutputSchemas returns each tool's outputSchema as a client sees it in tools/list.
func listedOutputSchemas(t *testing.T, session *mcp.ClientSession) map[string]*jsonschema.Resolved {
	t.Helper()
	result, err := session.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatalf("list tools: %v", err)
	}
	schemas := map[string]*jsonschema.Resolved{}
	for _, tool := range result.Tools {
		if tool.OutputSchema == nil {
			t.Errorf("%s has no outputSchema", tool.Name)
			continue
		}
		raw, err := json.Marshal(tool.OutputSchema)
		if err != nil {
			t.Fatalf("%s marshal outputSchema: %v", tool.Name, err)
		}
		var s jsonschema.Schema
		if err := json.Unmarshal(raw, &s); err != nil {
			t.Fatalf("%s decode outputSchema: %v", tool.Name, err)
		}
		if s.Type != "object" || len(s.Required) != 1 || s.Required[0] != "data" {
			t.Errorf("%s outputSchema = %s, want an object that requires data", tool.Name, raw)
		}
		resolved, err := s.Resolve(nil)
		if err != nil {
			t.Fatalf("%s resolve outputSchema: %v", tool.Name, err)
		}
		schemas[tool.Name] = resolved
	}
	return schemas
}

func TestOutputSchemasDeclareTheFieldsScriptsChainOn(t *testing.T) {
	session := inMemorySession(t)
	result, err := session.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatalf("list tools: %v", err)
	}
	listedOutputSchemas(t, session)
	for _, tool := range result.Tools {
		if tool.Name != "get_entry" {
			continue
		}
		var s struct {
			Properties struct {
				Data struct {
					Required   []string                   `json:"required"`
					Properties map[string]json.RawMessage `json:"properties"`
				} `json:"data"`
			} `json:"properties"`
		}
		raw, _ := json.Marshal(tool.OutputSchema)
		if err := json.Unmarshal(raw, &s); err != nil {
			t.Fatalf("decode get_entry outputSchema: %v", err)
		}
		required := map[string]bool{}
		for _, name := range s.Properties.Data.Required {
			required[name] = true
		}
		for _, name := range []string{"id", "slug", "status", "version", "translation_group", "body"} {
			if !required[name] {
				t.Errorf("get_entry outputSchema data does not require %q: %s", name, raw)
			}
		}
		var id struct {
			Type   string `json:"type"`
			Format string `json:"format"`
		}
		if err := json.Unmarshal(s.Properties.Data.Properties["id"], &id); err != nil || id.Type != "string" || id.Format != "uuid" {
			t.Errorf("get_entry data.id schema = %s, want a uuid string", s.Properties.Data.Properties["id"])
		}
		return
	}
	t.Fatal("get_entry not listed")
}

func inMemorySession(t *testing.T) *mcp.ClientSession {
	t.Helper()
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	serverSession, err := newServer(Deps{}).Connect(t.Context(), serverTransport, nil)
	if err != nil {
		t.Fatalf("connect server: %v", err)
	}
	t.Cleanup(func() { _ = serverSession.Close() })
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "v0"}, nil).Connect(t.Context(), clientTransport, nil)
	if err != nil {
		t.Fatalf("connect client: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func TestEveryToolResultValidatesAgainstItsOutputSchema(t *testing.T) {
	pool := testdb.Open(t)
	notifier := &testdb.Notifier{}
	driver, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatalf("media storage: %v", err)
	}
	authStore := auth.NewStore(pool)
	termStore := terms.NewStore(pool, notifier)
	menuStore := menus.NewStore(pool, notifier)
	mediaStore := media.NewStore(pool, driver, notifier, testdb.Jobs(t, pool))
	server := httptest.NewServer(NewHandler(Deps{
		Auth:         authStore,
		Store:        content.NewStore(pool, notifier),
		Redirects:    redirects.NewStore(pool, notifier),
		Media:        mediaStore,
		Menus:        menuStore,
		Terms:        termStore,
		MaxBodyBytes: 1 << 20,
	}))
	t.Cleanup(server.Close)
	token, admin := createToken(t, authStore, auth.RoleAdministrator)
	session := mcpTestServer{url: server.URL}.connect(t, token)
	schemas := listedOutputSchemas(t, session)

	term, err := termStore.Create(t.Context(), terms.Input{Taxonomy: "category", Lang: "en", Slug: uniqueSlug("cat"), Name: "Category"})
	if err != nil {
		t.Fatalf("create term: %v", err)
	}
	url := "/docs/"
	menu, err := menuStore.Put(t.Context(), uniqueSlug("main"), "en", menus.Input{Name: "Main", Items: []menus.Item{
		{Label: "Docs", URL: &url, Children: []menus.Item{{Label: "Section", Kind: menus.KindHeading}}},
	}})
	if err != nil {
		t.Fatalf("put menu: %v", err)
	}
	var img bytes.Buffer
	if err := png.Encode(&img, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	if _, err := mediaStore.Create(t.Context(), "pixel.png", "alt", "", nil, &img, 1<<20, &admin); err != nil {
		t.Fatalf("create media: %v", err)
	}

	called := map[string]bool{}
	call := func(name string, arguments any) json.RawMessage {
		t.Helper()
		result := callTool(t, session, name, arguments)
		if result.IsError {
			t.Fatalf("%s tool error: %s", name, toolText(t, result))
		}
		structured, err := json.Marshal(result.StructuredContent)
		if err != nil || result.StructuredContent == nil {
			t.Fatalf("%s structuredContent = %v (%v), want an object", name, result.StructuredContent, err)
		}
		var instance any
		if err := json.Unmarshal(structured, &instance); err != nil {
			t.Fatalf("%s decode structuredContent: %v", name, err)
		}
		if err := schemas[name].Validate(instance); err != nil {
			t.Errorf("%s structuredContent does not match its outputSchema: %v\n%s", name, err, structured)
		}
		var fromText any
		if err := json.Unmarshal([]byte(toolText(t, result)), &fromText); err != nil {
			t.Fatalf("%s text content is not JSON: %v", name, err)
		}
		textJSON, _ := json.Marshal(fromText)
		if !bytes.Equal(textJSON, structured) {
			t.Errorf("%s text content differs from structuredContent:\n%s\n%s", name, textJSON, structured)
		}
		called[name] = true
		var envelope struct {
			Data json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(structured, &envelope); err != nil {
			t.Fatalf("%s decode data: %v", name, err)
		}
		return envelope.Data
	}
	decode := func(raw json.RawMessage, v any) {
		t.Helper()
		if err := json.Unmarshal(raw, v); err != nil {
			t.Fatalf("decode %s: %v", raw, err)
		}
	}

	slug := uniqueSlug("structured")
	args := entryArguments(slug, "Structured")
	args["body"] = []any{map[string]any{"_type": "block", "children": []any{map[string]any{"_type": "span", "text": "Hi"}}}}
	var entry content.Entry
	decode(call("create_entry", args), &entry)
	id := entry.ID.String()
	call("get_entry", map[string]any{"id": id})
	call("list_entries", map[string]any{"q": slug})
	var hits []content.EntryHit
	decode(call("search_entries", map[string]any{"query": "Structured", "limit": 1}), &hits)
	if len(hits) != 1 {
		t.Fatalf("search_entries returned %d hits, want 1", len(hits))
	}
	args["id"] = id
	args["title"] = "Structured again"
	decode(call("update_entry", args), &entry)
	decode(call("publish_entry", map[string]any{"id": id}), &entry)
	args["title"] = "Structured draft"
	args["expected_version"] = entry.Version
	call("update_entry", args)
	var review content.Review
	decode(call("submit_entry_for_review", map[string]any{"id": id}), &review)
	if review.State != content.ReviewInReview {
		t.Fatalf("submit_entry_for_review state = %q, want in_review", review.State)
	}
	call("publish_entry_draft", map[string]any{"id": id})
	var revisions []content.Revision
	decode(call("list_revisions", map[string]any{"entry_id": id}), &revisions)
	if len(revisions) == 0 {
		t.Fatal("list_revisions returned no revisions")
	}
	call("restore_revision", map[string]any{"entry_id": id, "revision_id": revisions[0].ID.String()})
	call("set_entry_terms", map[string]any{"id": id, "term_ids": []string{term.ID.String()}})
	call("list_terms", map[string]any{"taxonomy": "category"})
	call("unpublish_entry", map[string]any{"id": id})
	call("delete_entry", map[string]any{"id": id})

	call("list_menus", map[string]any{})
	call("get_menu", map[string]any{"id": menu.ID.String()})
	call("list_media", map[string]any{})
	var redirect redirects.Redirect
	decode(call("create_redirect", map[string]any{"source_path": "/" + uniqueSlug("old"), "target": "/new/", "status": 301}), &redirect)
	call("list_redirects", map[string]any{})
	call("delete_redirect", map[string]any{"id": redirect.ID.String()})

	for name := range schemas {
		if !called[name] {
			t.Errorf("%s was not exercised against its outputSchema", name)
		}
	}
}
