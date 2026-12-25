package mcpserver

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	agentDiscoveryPath = "/.well-known/agent.json"
	ardCatalogPath     = "/.well-known/ard.json"
	agentSkillsIndex   = "/.well-known/agent-skills/index.json"
	agentSkillPath     = "/.well-known/agent-skills/gocms-content/SKILL.md"
	agentCatalogMaxAge = "public, max-age=3600"
	agentSkillsSchema  = "https://schemas.agentskills.io/discovery/0.2.0/schema.json"
	ardSpecification   = "0.91"
)

type agentCatalogHandler struct {
	endpoint     string
	publicOrigin *url.URL
	publicAPI    bool
	documents    map[string]agentCatalogDocument
}

type agentCatalogDocument struct {
	contentType string
	body        []byte
}

// NewAgentCatalogHandler serves discovery documents for the enabled public interfaces.
func NewAgentCatalogHandler(endpoint, siteURL string, publicAPI bool) http.Handler {
	_, tools, prompts := newMCPServer(Deps{})
	skill := agentSkillDocument(endpoint, tools, prompts)
	digest := sha256.Sum256(skill)
	index := map[string]any{
		"$schema": agentSkillsSchema,
		"skills": []map[string]string{{
			"name":        "gocms-content",
			"type":        "skill-md",
			"description": "Manage Sill content through its authenticated MCP tools.",
			"url":         agentSkillPath,
			"digest":      "sha256:" + hex.EncodeToString(digest[:]),
		}},
	}
	documents := map[string]agentCatalogDocument{}
	if endpoint != "" || publicAPI {
		documents[agentDiscoveryPath] = agentCatalogDocument{contentType: "application/json"}
	}
	if endpoint != "" {
		documents[agentSkillsIndex] = agentCatalogDocument{contentType: "application/json", body: mustMarshalAgentCatalog(index)}
		documents[agentSkillPath] = agentCatalogDocument{contentType: "text/markdown; charset=utf-8", body: skill}
	}
	return agentCatalogHandler{endpoint: endpoint, publicOrigin: catalogOrigin(siteURL), publicAPI: publicAPI, documents: documents}
}

// NewARDHandler serves the ARD v0.91 catalog for the enabled public interfaces.
func NewARDHandler(mcpEndpoint, siteURL string, publicAPI bool) http.Handler {
	return agentCatalogHandler{endpoint: mcpEndpoint, publicOrigin: catalogOrigin(siteURL), publicAPI: publicAPI, documents: map[string]agentCatalogDocument{
		ardCatalogPath: {contentType: "application/json"},
	}}
}

func agentSkillDocument(endpoint string, tools []toolMetadata, prompts []*mcp.Prompt) []byte {
	var document strings.Builder
	fmt.Fprintf(&document, "---\nname: gocms-content\ndescription: Manage Sill content through its authenticated MCP tools.\nmetadata:\n  mcp-endpoint: %s\n---\n\n# Sill content\n\nConnect to the authenticated MCP server at %s.\n\n## Tools\n\n", endpoint, endpoint)
	for _, tool := range tools {
		fmt.Fprintf(&document, "- `%s`: %s\n", tool.Name, tool.Description)
	}
	document.WriteString("\n## Prompts\n\nReady-made tasks the server offers to a person whose token can use the tools each needs.\n\n")
	for _, prompt := range prompts {
		fmt.Fprintf(&document, "- `%s` (`%s`): %s\n", prompt.Name, prompt.Arguments[0].Name, prompt.Description)
	}
	return []byte(document.String())
}

func mustMarshalAgentCatalog(document any) []byte {
	raw, err := json.Marshal(document)
	if err != nil {
		panic(fmt.Errorf("marshal agent catalog: %w", err))
	}
	return raw
}

func (h agentCatalogHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	document, ok := h.documents[r.URL.Path]
	if !ok || h.publicOrigin == nil || (r.URL.Path == ardCatalogPath && h.endpoint == "" && !h.publicAPI) {
		if h.publicOrigin == nil {
			w.Header().Set("Cache-Control", "no-store")
		}
		http.NotFound(w, r)
		return
	}
	if r.URL.Path == agentDiscoveryPath {
		document.body = mustMarshalAgentCatalog(h.agentDiscovery(r))
	}
	if r.URL.Path == ardCatalogPath {
		document.body = mustMarshalAgentCatalog(h.ardCatalog(r))
	}
	w.Header().Set("Content-Type", document.contentType)
	w.Header().Set("Cache-Control", agentCatalogMaxAge)
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(document.body)
	}
}

func (h agentCatalogHandler) agentDiscovery(r *http.Request) map[string]any {
	services := map[string]map[string]string{}
	if h.publicAPI {
		services["publicAPI"] = map[string]string{"url": h.publicURL("/openapi.json"), "type": "application/vnd.oai.openapi+json"}
	}
	if h.endpoint != "" {
		services["mcp"] = map[string]string{"url": h.endpoint, "type": "streamable-http"}
	}
	return map[string]any{"name": "Sill", "description": "Public interfaces for Sill content.", "services": services}
}

func (h agentCatalogHandler) ardCatalog(r *http.Request) map[string]any {
	entries := make([]map[string]string, 0, 2)
	publisher := h.publisher()
	if h.publicAPI {
		// ARD v0.91 requires identifier, displayName, type, and an absolute url.
		entries = append(entries, map[string]string{"identifier": "urn:air:" + publisher + ":public-api", "displayName": "Sill Public API", "type": "application/vnd.oai.openapi+json", "url": h.publicURL("/openapi.json")})
	}
	if h.endpoint != "" {
		entries = append(entries, map[string]string{"identifier": "urn:air:" + publisher + ":mcp", "displayName": "Sill MCP server", "type": "application/mcp-server-card+json", "url": h.publicURL("/.well-known/mcp/server-card.json")})
	}
	return map[string]any{"specVersion": ardSpecification, "entries": entries}
}

func catalogOrigin(raw string) *url.URL {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil
	}
	return &url.URL{Scheme: u.Scheme, Host: u.Host}
}

func (h agentCatalogHandler) publicURL(path string) string {
	u := *h.publicOrigin
	u.Path = path
	return u.String()
}

func (h agentCatalogHandler) publisher() string {
	return h.publicOrigin.Hostname()
}
