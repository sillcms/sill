package mcpserver

import (
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	serverCardPath        = "/.well-known/mcp/server-card.json"
	discoveryCacheControl = "public, max-age=3600"
)

type discoveryHandler struct {
	wellKnown []byte
	card      []byte
}

// NewDiscoveryHandler serves the public MCP well-known document and server card.
// endpoint must be the absolute URL where the streamable HTTP MCP server is mounted.
func NewDiscoveryHandler(endpoint string) http.Handler {
	_, tools, prompts := newMCPServer(Deps{})
	versions := mcp.SupportedProtocolVersions()
	authentication := map[string]any{
		"type":     "bearer",
		"required": true,
		"header":   "Authorization",
		"scheme":   "Bearer",
		"oauth":    false,
		"note":     "OAuth metadata is not published yet",
	}
	card := map[string]any{
		"serverInfo": map[string]string{
			"name":    implementationName,
			"version": implementationVersion,
		},
		"protocolVersion":           versions[0],
		"supportedProtocolVersions": versions,
		"transport": map[string]string{
			"type":     "streamable-http",
			"endpoint": endpoint,
		},
		"authentication": authentication,
		"tools":          tools,
		"prompts":        prompts,
	}
	wellKnown := map[string]any{
		"servers": []map[string]any{{
			"name":           implementationName,
			"version":        implementationVersion,
			"endpoint":       endpoint,
			"transport":      "streamable-http",
			"serverCard":     serverCardPath,
			"authentication": authentication,
			"tools":          tools,
			"prompts":        prompts,
		}},
	}
	return discoveryHandler{
		wellKnown: mustMarshalDiscovery(wellKnown),
		card:      mustMarshalDiscovery(card),
	}
}

func mustMarshalDiscovery(document map[string]any) []byte {
	raw, err := json.Marshal(document)
	if err != nil {
		panic(fmt.Errorf("marshal MCP discovery: %w", err))
	}
	return raw
}

func (h discoveryHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		setDiscoveryHeaders(w, "application/json")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD, OPTIONS")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body []byte
	contentType := "application/json"
	switch r.URL.Path {
	case "/.well-known/mcp":
		body = h.wellKnown
	case serverCardPath:
		body = h.card
		contentType = "application/mcp-server-card+json"
	default:
		http.NotFound(w, r)
		return
	}
	setDiscoveryHeaders(w, contentType)
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(body)
	}
}

func setDiscoveryHeaders(w http.ResponseWriter, contentType string) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", discoveryCacheControl)
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", "GET, HEAD, OPTIONS")
}
