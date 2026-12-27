package mcpserver

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func liveTools(t *testing.T) []*mcp.Tool {
	t.Helper()
	server := newServer(Deps{})
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	serverSession, err := server.Connect(t.Context(), serverTransport, nil)
	if err != nil {
		t.Fatalf("connect server: %v", err)
	}
	defer func() { _ = serverSession.Close() }()

	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "v0"}, nil)
	session, err := client.Connect(t.Context(), clientTransport, nil)
	if err != nil {
		t.Fatalf("connect client: %v", err)
	}
	defer func() { _ = session.Close() }()
	result, err := session.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatalf("list tools: %v", err)
	}
	return result.Tools
}

func TestAgentSkillCatalogMatchesMCPServerTools(t *testing.T) {
	const endpoint = "https://cms.example.com/mcp"
	status, _, body := discoveryGet(t, NewDiscoveryHandler(endpoint), serverCardPath)
	if status != http.StatusOK {
		t.Fatalf("server card status = %d, want 200", status)
	}
	var card struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(body, &card); err != nil {
		t.Fatalf("decode server card: %v", err)
	}

	status, _, body = discoveryGet(t, NewAgentCatalogHandler(endpoint, "https://site.example.com", false), agentSkillPath)
	if status != http.StatusOK {
		t.Fatalf("skill catalog status = %d, want 200", status)
	}
	document := string(body)
	for _, tool := range card.Tools {
		if !strings.Contains(document, "- `"+tool.Name+"`:") {
			t.Errorf("skill catalog is missing MCP tool %q", tool.Name)
		}
	}
}

func TestDiscoveryNamesThePromptsWithoutTheirTexts(t *testing.T) {
	const endpoint = "https://cms.example.com/mcp"
	discovery := NewDiscoveryHandler(endpoint)
	for path, handler := range map[string]http.Handler{
		serverCardPath:     discovery,
		"/.well-known/mcp": discovery,
		agentSkillPath:     NewAgentCatalogHandler(endpoint, "https://site.example.com", false),
	} {
		status, _, body := discoveryGet(t, handler, path)
		if status != http.StatusOK {
			t.Fatalf("%s status = %d, want 200", path, status)
		}
		for _, spec := range promptSpecs {
			if !strings.Contains(string(body), spec.name) || !strings.Contains(string(body), spec.argument.name) {
				t.Errorf("%s does not list the prompt %s with its argument", path, spec.name)
			}
			heading, _, _ := strings.Cut(promptFile(spec.name), "\n")
			if strings.Contains(string(body), heading) {
				t.Errorf("%s holds the text of %s", path, spec.name)
			}
		}
	}
	if status, _, _ := discoveryGet(t, NewAgentCatalogHandler("", "https://site.example.com", true), agentSkillPath); status != http.StatusNotFound {
		t.Errorf("the skill document without an MCP address = %d, want 404", status)
	}
}

func discoveryGet(t *testing.T, handler http.Handler, path string) (int, http.Header, []byte) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	resp := httptest.NewRecorder()
	handler.ServeHTTP(resp, req)
	result := resp.Result()
	defer func() { _ = result.Body.Close() }()
	return result.StatusCode, result.Header, resp.Body.Bytes()
}

func TestServerCardListsExactlyLiveToolsAndAnnotations(t *testing.T) {
	const endpoint = "http://localhost:8795/mcp"
	status, _, body := discoveryGet(t, NewDiscoveryHandler(endpoint), "/.well-known/mcp/server-card.json")
	if status != http.StatusOK {
		t.Fatalf("server card status = %d body %s, want 200", status, body)
	}
	var card struct {
		ServerInfo struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"serverInfo"`
		Transport struct {
			Type     string `json:"type"`
			Endpoint string `json:"endpoint"`
		} `json:"transport"`
		Authentication struct {
			Type     string `json:"type"`
			Required bool   `json:"required"`
			OAuth    bool   `json:"oauth"`
		} `json:"authentication"`
		Tools []struct {
			Name        string               `json:"name"`
			Description string               `json:"description"`
			Annotations *mcp.ToolAnnotations `json:"annotations"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(body, &card); err != nil {
		t.Fatalf("decode server card: %v", err)
	}
	if card.ServerInfo.Name != "gocms" || card.ServerInfo.Version != "v1" {
		t.Fatalf("serverInfo = %+v, want gocms v1", card.ServerInfo)
	}
	if card.Transport.Type != "streamable-http" || card.Transport.Endpoint != endpoint {
		t.Fatalf("transport = %+v, want streamable-http at %s", card.Transport, endpoint)
	}
	if card.Authentication.Type != "bearer" || !card.Authentication.Required || card.Authentication.OAuth {
		t.Fatalf("authentication = %+v, want required bearer auth without OAuth", card.Authentication)
	}

	live := liveTools(t)
	if len(card.Tools) != len(live) {
		t.Fatalf("card lists %d tools, live server has %d", len(card.Tools), len(live))
	}
	liveByName := map[string]*mcp.Tool{}
	for _, tool := range live {
		liveByName[tool.Name] = tool
	}
	seen := map[string]bool{}
	for _, cardTool := range card.Tools {
		liveTool, ok := liveByName[cardTool.Name]
		if !ok {
			t.Errorf("card lists unregistered tool %s", cardTool.Name)
			continue
		}
		seen[cardTool.Name] = true
		if cardTool.Description != liveTool.Description {
			t.Errorf("%s description = %q, live description %q", cardTool.Name, cardTool.Description, liveTool.Description)
		}
		if !reflect.DeepEqual(cardTool.Annotations, liveTool.Annotations) {
			t.Errorf("%s annotations = %+v, live annotations %+v", cardTool.Name, cardTool.Annotations, liveTool.Annotations)
		}
		if cardTool.Annotations == nil {
			t.Errorf("%s has no safety annotations", cardTool.Name)
		}
	}
	for name := range liveByName {
		if !seen[name] {
			t.Errorf("card omits registered tool %s", name)
		}
	}
}

func TestDiscoveryContentTypeCacheAndWellKnownDocument(t *testing.T) {
	const endpoint = "http://localhost:8795/mcp"
	handler := NewDiscoveryHandler(endpoint)

	status, header, _ := discoveryGet(t, handler, "/.well-known/mcp/server-card.json")
	if status != http.StatusOK {
		t.Fatalf("server card status = %d, want 200", status)
	}
	if got := header.Get("Content-Type"); got != "application/mcp-server-card+json" {
		t.Fatalf("server card Content-Type = %q, want application/mcp-server-card+json", got)
	}
	if got := header.Get("Cache-Control"); got != "public, max-age=3600" {
		t.Fatalf("server card Cache-Control = %q, want public, max-age=3600", got)
	}
	if got := header.Get("Access-Control-Allow-Origin"); got != "*" {
		t.Fatalf("server card Access-Control-Allow-Origin = %q, want *", got)
	}

	status, header, body := discoveryGet(t, handler, "/.well-known/mcp")
	if status != http.StatusOK {
		t.Fatalf("well-known status = %d, want 200", status)
	}
	if got := header.Get("Content-Type"); got != "application/json" {
		t.Fatalf("well-known Content-Type = %q, want application/json", got)
	}
	if got := header.Get("Cache-Control"); got != "public, max-age=3600" {
		t.Fatalf("well-known Cache-Control = %q, want public, max-age=3600", got)
	}
	var document struct {
		Servers []struct {
			Endpoint   string `json:"endpoint"`
			Transport  string `json:"transport"`
			ServerCard string `json:"serverCard"`
			Tools      []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"servers"`
	}
	if err := json.Unmarshal(body, &document); err != nil {
		t.Fatalf("decode well-known document: %v", err)
	}
	if len(document.Servers) != 1 {
		t.Fatalf("well-known server count = %d, want 1", len(document.Servers))
	}
	server := document.Servers[0]
	if server.Endpoint != endpoint || server.Transport != "streamable-http" || server.ServerCard != "/.well-known/mcp/server-card.json" {
		t.Fatalf("well-known server = %+v, want endpoint, streamable-http transport and server card path", server)
	}
	if len(server.Tools) == 0 {
		t.Fatal("well-known server has no tools")
	}
}
