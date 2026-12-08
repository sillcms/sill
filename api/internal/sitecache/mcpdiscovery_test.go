package sitecache

import (
	"encoding/json"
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

	paths := []string{"/.well-known/mcp", "/.well-known/mcp/server-card.json"}
	for _, path := range paths {
		status, _, body := request(t, app, http.MethodGet, path, nil)
		if status != http.StatusNotFound {
			t.Fatalf("GET %s status = %d body %s, want 404", path, status, body)
		}
		if _, ok, err := cache.Get(t.Context(), path); err != nil || ok {
			t.Fatalf("cache entry for %s = %v, %v; want none", path, ok, err)
		}
	}
	if got := renders.Load(); got != int64(len(paths)) {
		t.Fatalf("renderer calls = %d, want one normal 404 render per path", got)
	}
}
