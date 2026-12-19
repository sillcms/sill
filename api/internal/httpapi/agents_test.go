package httpapi_test

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"gocms/api/internal/httpapi"
)

func reachability(t *testing.T, siteURL string) map[string]string {
	t.Helper()
	app, _ := newApp(t, func(d *httpapi.Deps) { d.SiteURL = siteURL })
	status, raw := request(t, app, http.MethodGet, "/api/v1/admin/agents/reachability", adminToken, "")
	if status != http.StatusOK {
		t.Fatalf("status = %d %s", status, raw)
	}
	var body struct {
		Data map[string]string `json:"data"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	return body.Data
}

func TestAgentReachabilityChecksTheSite(t *testing.T) {
	var methods []string
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt", "/sitemap-index.xml":
			w.WriteHeader(http.StatusOK)
		case "/llms.txt":
			// A server that refuses HEAD still counts once GET answers 200.
			if r.Method == http.MethodHead {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			methods = append(methods, r.Method)
			w.WriteHeader(http.StatusOK)
		case "/AGENTS.md":
			http.Redirect(w, r, "https://elsewhere.example/AGENTS.md", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	defer site.Close()

	got := reachability(t, site.URL+"/")
	want := map[string]string{
		"/robots.txt":              "on",
		"/llms.txt":                "on",
		"/sitemap-index.xml":       "on",
		"/AGENTS.md":               "not_reachable",
		"/.well-known/api-catalog": "not_reachable",
	}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for path, state := range want {
		if got[path] != state {
			t.Errorf("%s = %q, want %q", path, got[path], state)
		}
	}
	if len(methods) != 1 || methods[0] != http.MethodGet {
		t.Errorf("llms.txt fallback methods = %v, want one GET", methods)
	}
}

func TestAgentReachabilityWithTheSiteDown(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := "http://" + l.Addr().String()
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	for path, state := range reachability(t, closed) {
		if state != "not_reachable" && state != "error" {
			t.Errorf("%s = %q on a closed port", path, state)
		}
	}
}

func TestAgentReachabilityWithoutSiteURL(t *testing.T) {
	got := reachability(t, "")
	if len(got) == 0 {
		t.Fatal("no paths reported")
	}
	for path, state := range got {
		if state != "unknown" {
			t.Errorf("%s = %q, want unknown", path, state)
		}
	}
}

func TestAgentReachabilityRefusesAnEditor(t *testing.T) {
	app, pool := newApp(t)
	_, token := shellUser(t, pool, "editor")
	if status, raw := request(t, app, http.MethodGet, "/api/v1/admin/agents/reachability", token, ""); status != http.StatusForbidden {
		t.Fatalf("editor status = %d %s, want 403", status, raw)
	}
}
