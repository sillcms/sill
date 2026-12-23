package httpapi_test

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"gocms/api/internal/httpapi"
)

func reachability(t *testing.T, siteURL string) map[string]string {
	t.Helper()
	return reachabilityBody(t, siteURL).Data.Paths
}

type reachBody struct {
	Data struct {
		BaseURL string            `json:"base_url"`
		Paths   map[string]string `json:"paths"`
	} `json:"data"`
}

func reachabilityBody(t *testing.T, siteURL string) reachBody {
	t.Helper()
	app, _ := newApp(t, func(d *httpapi.Deps) { d.SiteURL = siteURL })
	status, raw := request(t, app, http.MethodGet, "/api/v1/admin/agents/reachability", adminToken, "")
	if status != http.StatusOK {
		t.Fatalf("status = %d %s", status, raw)
	}
	var body reachBody
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	return body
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
			http.Redirect(w, r, "/robots.txt", http.StatusFound)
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

func TestAgentReachabilityReusesARecentCheck(t *testing.T) {
	var hits atomic.Int64
	site := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	defer site.Close()
	app, _ := newApp(t, func(d *httpapi.Deps) { d.SiteURL = site.URL })
	var first []byte
	for i := range 3 {
		status, raw := request(t, app, http.MethodGet, "/api/v1/admin/agents/reachability", adminToken, "")
		if status != http.StatusOK {
			t.Fatalf("call %d = %d %s", i, status, raw)
		}
		if i == 0 {
			first = raw
		} else if string(raw) != string(first) {
			t.Fatalf("call %d = %s, want the first answer %s", i, raw, first)
		}
	}
	if got := hits.Load(); got != 5 {
		t.Fatalf("site requests = %d, want the 5 of one check", got)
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

func TestAgentReachabilityReturnsTheBaseURLWithoutCredentials(t *testing.T) {
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }))
	defer site.Close()
	got := reachabilityBody(t, "http://user:secret@"+strings.TrimPrefix(site.URL, "http://")+"/")
	if want := site.URL; got.Data.BaseURL != want {
		t.Errorf("base_url = %q, want %q", got.Data.BaseURL, want)
	}
	if got.Data.Paths["/robots.txt"] != "on" {
		t.Errorf("robots = %q, want on", got.Data.Paths["/robots.txt"])
	}
}
