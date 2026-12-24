package mcpserver

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/terms"
	"gocms/api/internal/testdb"
)

func TestToolsTakeDeclaredTaxonomies(t *testing.T) {
	pool := testdb.Open(t)
	m := testdb.TaxonomyModel(t, testdb.Topic)
	authStore := auth.NewStore(pool)
	entries := content.NewStore(pool, &testdb.Notifier{}).WithModel(m)
	store := terms.NewStore(pool, &testdb.Notifier{}).WithModel(m)
	server := httptest.NewServer(NewHandler(Deps{Auth: authStore, Store: entries, Terms: store, MaxBodyBytes: 1 << 20}))
	t.Cleanup(server.Close)
	s := mcpTestServer{url: server.URL}

	topic, err := store.Create(t.Context(), terms.Input{Taxonomy: "topic", Lang: "en", Slug: "climate", Name: "Climate"})
	if err != nil {
		t.Fatal(err)
	}
	token, editor := createToken(t, authStore, auth.RoleEditor)
	session := s.connect(t, token)
	if list := toolData[[]terms.Term](t, callTool(t, session, "list_terms", map[string]any{"taxonomy": "topic"})); len(list) != 1 || list[0].ID != topic.ID {
		t.Errorf("list_terms = %+v, want the topic", list)
	}
	if result, err := session.ListTools(t.Context(), nil); err != nil {
		t.Fatal(err)
	} else {
		for _, tool := range result.Tools {
			if tool.Name != "list_terms" {
				continue
			}
			schema, _ := tool.InputSchema.(map[string]any)
			properties, _ := schema["properties"].(map[string]any)
			taxonomy, _ := properties["taxonomy"].(map[string]any)
			if keys, _ := taxonomy["enum"].([]any); len(keys) != 3 || keys[2] != "topic" {
				t.Errorf("list_terms takes the taxonomies %v, want category, tag and topic", taxonomy["enum"])
			}
		}
	}

	set := func(typ string, id uuid.UUID) string {
		t.Helper()
		entry, err := entries.Create(t.Context(), content.Input{Type: typ, Slug: uniqueSlug(typ), Lang: "en", Title: "Entry"}, &editor)
		if err != nil {
			t.Fatal(err)
		}
		return toolText(t, callTool(t, session, "set_entry_terms", map[string]any{"id": entry.ID, "term_ids": []uuid.UUID{id}}))
	}
	if got := set("event", topic.ID); !strings.Contains(got, `"slug":"climate"`) {
		t.Errorf("set_entry_terms on an event = %s, want the topic", got)
	}
	if got := set("page", topic.ID); !strings.Contains(got, "taxonomy of the entry's content type") {
		t.Errorf("set_entry_terms on a page = %s, want a refusal", got)
	}

	authorToken, _ := createToken(t, authStore, auth.RoleAuthor)
	if result := callTool(t, s.connect(t, authorToken), "list_terms", map[string]any{"taxonomy": "topic"}); !result.IsError || strings.Contains(toolText(t, result), "climate") {
		t.Errorf("list_terms without terms:manage = %s, want a refusal", toolText(t, result))
	}
}
