package sitecache

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestMCPDiscoveryServedWithoutRenderer(t *testing.T) {
	const endpoint = "https://cms.example.com/mcp"
	var renders atomic.Int64
	origin := httptest.NewServer(htmlOrigin(&renders, ""))
	t.Cleanup(origin.Close)
	app, err := NewApp(Config{
		Origin:       origin.URL,
		APIOrigin:    "http://cms-api.test",
		SiteURL:      "https://site.example.com",
		MCPPublicURL: endpoint,
		Cache:        NewMemoryStore(1 << 20),
		Timeout:      time.Second,
	})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}

	for _, path := range []string{"/.well-known/mcp", "/.well-known/mcp/server-card.json"} {
		status, header, body := request(t, app, http.MethodGet, path, nil)
		if status != http.StatusOK {
			t.Fatalf("GET %s status = %d body %s, want 200", path, status, body)
		}
		if got := header.Get("Cache-Control"); got != "public, max-age=3600" {
			t.Fatalf("GET %s Cache-Control = %q, want public, max-age=3600", path, got)
		}
	}

	_, header, body := request(t, app, http.MethodGet, "/.well-known/mcp/server-card.json", nil)
	if got := header.Get("Content-Type"); got != "application/mcp-server-card+json" {
		t.Fatalf("server card Content-Type = %q, want application/mcp-server-card+json", got)
	}
	var card struct {
		Transport struct {
			Type     string `json:"type"`
			Endpoint string `json:"endpoint"`
		} `json:"transport"`
	}
	if err := json.Unmarshal(body, &card); err != nil {
		t.Fatalf("decode server card: %v", err)
	}
	if card.Transport.Type != "streamable-http" || card.Transport.Endpoint != endpoint {
		t.Fatalf("transport = %+v, want streamable-http at %s", card.Transport, endpoint)
	}

	_, _, body = request(t, app, http.MethodGet, "/.well-known/mcp", nil)
	var document struct {
		Servers []struct {
			Endpoint string `json:"endpoint"`
		} `json:"servers"`
	}
	if err := json.Unmarshal(body, &document); err != nil {
		t.Fatalf("decode well-known document: %v", err)
	}
	if len(document.Servers) != 1 || document.Servers[0].Endpoint != endpoint {
		t.Fatalf("well-known servers = %+v, want one endpoint %s", document.Servers, endpoint)
	}
	if got := renders.Load(); got != 0 {
		t.Fatalf("renderer calls = %d, want discovery answered directly", got)
	}
}

func TestMCPDiscoveryEmptyPublicURLIsNormalNotFound(t *testing.T) {
	var renders atomic.Int64
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		renders.Add(1)
		http.NotFound(w, r)
	}))
	t.Cleanup(origin.Close)
	cache := NewMemoryStore(1 << 20)
	app, err := NewApp(Config{
		Origin:    origin.URL,
		APIOrigin: "http://cms-api.test",
		Cache:     cache,
		Timeout:   time.Second,
	})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}

	paths := []string{"/.well-known/mcp", "/.well-known/mcp/server-card.json", "/.well-known/agent-skills/index.json", "/.well-known/agent-skills/gocms-content/SKILL.md"}
	for _, path := range paths {
		status, _, body := request(t, app, http.MethodGet, path, nil)
		if status != http.StatusNotFound {
			t.Fatalf("GET %s status = %d body %s, want 404", path, status, body)
		}
		if _, ok, err := cache.Get(t.Context(), path); err != nil || ok {
			t.Fatalf("cache entry for %s = %v, %v; want none", path, ok, err)
		}
	}
	if got := renders.Load(); got != 2 {
		t.Fatalf("renderer calls = %d, want only MCP paths to reach the renderer", got)
	}
}

func TestAgentCatalogsServedWithoutRenderer(t *testing.T) {
	const endpoint = "https://cms.example.com/mcp"
	var renders atomic.Int64
	origin := httptest.NewServer(htmlOrigin(&renders, ""))
	t.Cleanup(origin.Close)
	app, err := NewApp(Config{
		Origin:       origin.URL,
		APIOrigin:    "http://cms-api.test",
		SiteURL:      "https://site.example.com",
		MCPPublicURL: endpoint,
		Cache:        NewMemoryStore(1 << 20),
		Timeout:      time.Second,
	})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}

	for _, path := range []string{"/.well-known/ard.json", "/.well-known/agent.json", "/.well-known/agent-skills/index.json"} {
		status, _, body := request(t, app, http.MethodGet, path, nil)
		if status != http.StatusOK {
			t.Fatalf("GET %s status = %d body %s, want 200", path, status, body)
		}
		if !json.Valid(body) {
			t.Fatalf("GET %s body is not JSON: %s", path, body)
		}
	}

	_, _, body := request(t, app, http.MethodGet, "/.well-known/ard.json", nil)
	var ard struct {
		SpecVersion string `json:"specVersion"`
		Entries     []struct {
			Identifier  string `json:"identifier"`
			DisplayName string `json:"displayName"`
			Type        string `json:"type"`
			URL         string `json:"url"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(body, &ard); err != nil {
		t.Fatalf("decode ARD: %v", err)
	}
	if ard.SpecVersion != "0.91" || len(ard.Entries) != 2 || ard.Entries[0].Identifier != "urn:air:site.example.com:public-api" || ard.Entries[0].DisplayName == "" || ard.Entries[0].Type == "" || ard.Entries[0].URL != "https://site.example.com/openapi.json" || ard.Entries[1].URL != "https://site.example.com/.well-known/mcp/server-card.json" {
		t.Fatalf("ARD = %+v, want complete public API and MCP entries", ard)
	}
	_, _, body = request(t, app, http.MethodGet, "/.well-known/agent.json", nil)
	var agent struct {
		Services map[string]struct {
			URL string `json:"url"`
		} `json:"services"`
	}
	if err := json.Unmarshal(body, &agent); err != nil {
		t.Fatalf("decode agent.json: %v", err)
	}
	if got := agent.Services["publicAPI"].URL; got != "https://site.example.com/openapi.json" {
		t.Fatalf("public API URL = %q, want configured site origin", got)
	}

	_, _, body = request(t, app, http.MethodGet, "/.well-known/agent-skills/index.json", nil)
	var index struct {
		Schema string `json:"$schema"`
		Skills []struct {
			Name   string `json:"name"`
			Type   string `json:"type"`
			URL    string `json:"url"`
			Digest string `json:"digest"`
		} `json:"skills"`
	}
	if err := json.Unmarshal(body, &index); err != nil {
		t.Fatalf("decode agent skills index: %v", err)
	}
	if index.Schema != "https://schemas.agentskills.io/discovery/0.2.0/schema.json" || len(index.Skills) != 1 || index.Skills[0].Name != "gocms-content" || index.Skills[0].Type != "skill-md" {
		t.Fatalf("agent skills index = %+v, want v0.2 Go CMS skill", index)
	}
	_, _, artifact := request(t, app, http.MethodGet, index.Skills[0].URL, nil)
	digest := sha256.Sum256(artifact)
	if got, want := fmt.Sprintf("sha256:%x", digest), index.Skills[0].Digest; got != want {
		t.Fatalf("skill digest = %q, want %q", got, want)
	}
	if got := renders.Load(); got != 0 {
		t.Fatalf("renderer calls = %d, want discovery answered directly", got)
	}
}

func TestAgentCatalogIgnoresForwardedHeaders(t *testing.T) {
	var renders atomic.Int64
	origin := httptest.NewServer(htmlOrigin(&renders, ""))
	t.Cleanup(origin.Close)
	app, err := NewApp(Config{
		Origin:    origin.URL,
		APIOrigin: "http://cms-api.test",
		SiteURL:   "https://site.example.com",
		Cache:     NewMemoryStore(1 << 20),
		Timeout:   time.Second,
	})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}

	_, _, body := request(t, app, http.MethodGet, "/.well-known/agent.json", map[string]string{"X-Forwarded-Proto": "javascript"})
	var agent struct {
		Services map[string]struct {
			URL string `json:"url"`
		} `json:"services"`
	}
	if err := json.Unmarshal(body, &agent); err != nil {
		t.Fatalf("decode agent.json: %v", err)
	}
	if got := agent.Services["publicAPI"].URL; got != "https://site.example.com/openapi.json" {
		t.Fatalf("public API URL = %q, want configured site origin", got)
	}
}

func TestAgentCatalogRequiresConfiguredSiteURL(t *testing.T) {
	var renders atomic.Int64
	origin := httptest.NewServer(htmlOrigin(&renders, ""))
	t.Cleanup(origin.Close)
	app, err := NewApp(Config{
		Origin:       origin.URL,
		APIOrigin:    "http://cms-api.test",
		MCPPublicURL: "https://cms.example.com/mcp",
		Cache:        NewMemoryStore(1 << 20),
		Timeout:      time.Second,
	})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}

	for _, path := range []string{"/.well-known/ard.json", "/.well-known/agent.json"} {
		status, header, _ := request(t, app, http.MethodGet, path, nil)
		if status != http.StatusNotFound {
			t.Fatalf("GET %s status = %d, want 404", path, status)
		}
		if got := header.Get("Cache-Control"); got != "no-store" {
			t.Fatalf("GET %s Cache-Control = %q, want no-store", path, got)
		}
	}
}

func TestAgentCatalogSettings(t *testing.T) {
	const endpoint = "https://cms.example.com/mcp"
	for _, tc := range []struct {
		name      string
		publicAPI bool
		mcp       bool
		ard       int
		agent     int
		skills    int
	}{
		{name: "both enabled", publicAPI: true, mcp: true, ard: 2, agent: 2, skills: http.StatusOK},
		{name: "public API only", publicAPI: true, ard: 1, agent: 1, skills: http.StatusNotFound},
		{name: "MCP only", mcp: true, ard: 1, agent: 1, skills: http.StatusOK},
		{name: "both disabled", skills: http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var renders atomic.Int64
			origin := httptest.NewServer(htmlOrigin(&renders, ""))
			t.Cleanup(origin.Close)
			cfg := Config{Origin: origin.URL, APIOrigin: "http://cms-api.test", SiteURL: "https://site.example.com", Cache: NewMemoryStore(1 << 20), Timeout: time.Second, PublicAPIOff: !tc.publicAPI}
			if tc.mcp {
				cfg.MCPPublicURL = endpoint
			}
			app, err := NewApp(cfg)
			if err != nil {
				t.Fatalf("NewApp: %v", err)
			}
			status, _, body := request(t, app, http.MethodGet, "/.well-known/ard.json", nil)
			if tc.ard == 0 {
				if status != http.StatusNotFound || renders.Load() != 0 {
					t.Fatalf("ARD = %d renderer calls %d, want direct 404", status, renders.Load())
				}
			} else {
				var ard struct {
					Entries []json.RawMessage `json:"entries"`
				}
				if status != http.StatusOK || json.Unmarshal(body, &ard) != nil || len(ard.Entries) != tc.ard {
					t.Fatalf("ARD = %d %s, want %d entries", status, body, tc.ard)
				}
			}
			status, _, body = request(t, app, http.MethodGet, "/.well-known/agent.json", nil)
			if tc.agent == 0 {
				if status != http.StatusNotFound || renders.Load() != 0 {
					t.Fatalf("agent.json = %d renderer calls %d, want direct 404", status, renders.Load())
				}
			} else {
				var agent struct {
					Services map[string]json.RawMessage `json:"services"`
				}
				if status != http.StatusOK || json.Unmarshal(body, &agent) != nil || len(agent.Services) != tc.agent {
					t.Fatalf("agent.json = %d %s, want %d services", status, body, tc.agent)
				}
				if !tc.publicAPI && agent.Services["publicAPI"] != nil {
					t.Fatalf("agent.json advertised disabled public API: %s", body)
				}
				if !tc.mcp && agent.Services["mcp"] != nil {
					t.Fatalf("agent.json advertised disabled MCP: %s", body)
				}
			}
			status, _, _ = request(t, app, http.MethodGet, "/.well-known/agent-skills/index.json", nil)
			if status != tc.skills {
				t.Fatalf("skill index = %d, want %d", status, tc.skills)
			}
		})
	}
}
