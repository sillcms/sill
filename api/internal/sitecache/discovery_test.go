package sitecache

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gofiber/fiber/v3"
)

func TestAPICatalogLinkset(t *testing.T) {
	var renders atomic.Int64
	app, _ := newTestDoor(t, htmlOrigin(&renders, ""), nil, nil)

	status, header, body := request(t, app, http.MethodGet, "/.well-known/api-catalog", nil)
	if status != http.StatusOK {
		t.Fatalf("GET api-catalog status = %d, body %s", status, body)
	}
	if got, want := header.Get("Content-Type"), `application/linkset+json; profile="https://www.rfc-editor.org/info/rfc9727"`; got != want {
		t.Fatalf("Content-Type = %q, want %q", got, want)
	}
	if got, want := header.Get("Cache-Control"), "public, max-age=300"; got != want {
		t.Fatalf("Cache-Control = %q, want %q", got, want)
	}
	if got, want := header.Get("Link"), `</.well-known/api-catalog>; rel="api-catalog"`; got != want {
		t.Fatalf("Link = %q, want %q", got, want)
	}

	var document map[string]any
	if err := json.Unmarshal(body, &document); err != nil {
		t.Fatalf("api-catalog is not JSON: %v", err)
	}
	if len(document) != 1 || document["linkset"] == nil {
		t.Fatalf("api-catalog top-level keys = %v, want only linkset", document)
	}
	linkset, ok := document["linkset"].([]any)
	if !ok || len(linkset) != 1 {
		t.Fatalf("linkset = %v, want one API descriptor", document["linkset"])
	}
	entry, ok := linkset[0].(map[string]any)
	if !ok {
		t.Fatalf("linkset entry = %v", linkset[0])
	}
	if got, want := entry["anchor"], "/api/public/v1"; got != want {
		t.Fatalf("anchor = %v, want %v", got, want)
	}
	describe, ok := entry["service-desc"].([]any)
	if !ok || len(describe) != 1 {
		t.Fatalf("service-desc = %v, want one OpenAPI link", entry["service-desc"])
	}
	target, ok := describe[0].(map[string]any)
	if !ok {
		t.Fatalf("service-desc target = %v", describe[0])
	}
	if got, want := target["href"], "/api/public/v1/openapi.json"; got != want {
		t.Fatalf("service-desc href = %v, want %v", got, want)
	}
	if got := target["type"]; got != "application/vnd.oai.openapi+json" {
		t.Fatalf("service-desc type = %v", got)
	}
	if strings.Contains(string(body), "/api/v1/admin") || strings.Contains(string(body), "admin") {
		t.Fatalf("api-catalog advertises the private admin API: %s", body)
	}

	status, header, body = request(t, app, http.MethodHead, "/.well-known/api-catalog", nil)
	if status != http.StatusOK || len(body) != 0 {
		t.Fatalf("HEAD api-catalog = %d body %q, want 200 empty", status, body)
	}
	if got, want := header.Get("Link"), `</.well-known/api-catalog>; rel="api-catalog"`; got != want {
		t.Fatalf("HEAD Link = %q, want %q", got, want)
	}
}

func TestPublicOpenAPIAtDiscoveryURL(t *testing.T) {
	var renders atomic.Int64
	app, _ := newTestDoor(t, htmlOrigin(&renders, ""), nil, nil)

	status, header, body := request(t, app, http.MethodGet, "/openapi.json", nil)
	if status != http.StatusOK {
		t.Fatalf("GET /openapi.json status = %d, body %s", status, body)
	}
	if got, want := header.Get("Content-Type"), "application/json; charset=utf-8"; got != want {
		t.Fatalf("Content-Type = %q, want %q", got, want)
	}
	if got, want := header.Get("Cache-Control"), "public, max-age=300"; got != want {
		t.Fatalf("Cache-Control = %q, want %q", got, want)
	}

	var document map[string]any
	if err := json.Unmarshal(body, &document); err != nil {
		t.Fatalf("openapi document is not JSON: %v", err)
	}
	if got := document["openapi"]; got != "3.1.0" {
		t.Fatalf("openapi version = %v", got)
	}
	info, ok := document["info"].(map[string]any)
	if !ok || info["title"] == "" || info["version"] == "" {
		t.Fatalf("openapi info = %v", document["info"])
	}
	if servers, ok := document["servers"].([]any); !ok || len(servers) == 0 {
		t.Fatalf("openapi servers = %v", document["servers"])
	}
	paths, ok := document["paths"].(map[string]any)
	if !ok || len(paths) == 0 {
		t.Fatalf("openapi paths = %v", document["paths"])
	}
	for path, item := range paths {
		operations, ok := item.(map[string]any)
		if !ok {
			t.Fatalf("path %s item = %v", path, item)
		}
		operation, ok := operations["get"].(map[string]any)
		if !ok {
			t.Fatalf("path %s has no GET operation: %v", path, operations)
		}
		if operation["operationId"] == "" || operation["summary"] == "" {
			t.Fatalf("path %s operation lacks operationId or summary: %v", path, operation)
		}
		responses, ok := operation["responses"].(map[string]any)
		if !ok || len(responses) == 0 {
			t.Fatalf("path %s operation responses = %v", path, operation["responses"])
		}
		typed := false
		for _, value := range responses {
			response, ok := value.(map[string]any)
			if !ok {
				continue
			}
			content, ok := response["content"].(map[string]any)
			if !ok {
				continue
			}
			for _, mediaType := range content {
				if media, ok := mediaType.(map[string]any); ok && media["schema"] != nil {
					typed = true
				}
			}
		}
		if !typed {
			t.Fatalf("path %s has no response schema: %v", path, responses)
		}
	}
}

func TestHomepageLinkHeaderAdvertisesAPICatalog(t *testing.T) {
	var renders atomic.Int64
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		renders.Add(1)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Link", `</assets/site.css>; rel="preload"; as="style"`)
		_, _ = io.WriteString(w, "<html>home</html>")
	})
	app, _ := newTestDoor(t, origin, nil, nil)
	want := `</.well-known/api-catalog>; rel="api-catalog"`

	for i := range 2 {
		status, header, body := request(t, app, http.MethodGet, "/", nil)
		if status != http.StatusOK || string(body) != "<html>home</html>" {
			t.Fatalf("homepage response %d = %d %q", i+1, status, body)
		}
		links := strings.Join(header.Values("Link"), ",")
		if !strings.Contains(links, want) {
			t.Fatalf("homepage Link headers = %v, want api-catalog link", header.Values("Link"))
		}
		if !strings.Contains(links, `</assets/site.css>; rel="preload"; as="style"`) {
			t.Fatalf("homepage Link headers = %v, want the origin link preserved", header.Values("Link"))
		}
	}
	if got := renders.Load(); got != 1 {
		t.Fatalf("renders = %d, want the second response served from the existing page cache", got)
	}

	_, header, _ := request(t, app, http.MethodGet, "/other/", nil)
	if strings.Contains(strings.Join(header.Values("Link"), ","), `rel="api-catalog"`) {
		t.Fatalf("non-homepage Link headers = %v, want no api-catalog link", header.Values("Link"))
	}
}

func TestAPIDiscoveryPublicAPIOff(t *testing.T) {
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, "origin missing")
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, "<html>home</html>")
	})
	app, _ := newPublicAPITestDoor(t, origin, func(cfg *Config) { cfg.PublicAPIOff = true })

	assertAPIDiscoveryOff(t, app, "origin missing", "<html>home</html>")
}

func TestAPIDiscoveryStaticModeOff(t *testing.T) {
	outputDir, _ := staticSite(t, staticFixtureFiles())
	app, _ := newStaticTestApp(t, outputDir, nil, nil, nil)

	assertAPIDiscoveryOff(t, app, "<h1>custom missing</h1>", "<h1>home</h1>")
}

func TestPublicAPIAndDiscoveryFollowRenderMode(t *testing.T) {
	var hits atomic.Int64
	var sawCredentials atomic.Bool
	behavior := &SiteBehavior{}
	outputDir, _ := staticSite(t, staticFixtureFiles())
	app, _ := newPublicAPITestDoor(t, publicAPIUpstream(&hits, &sawCredentials), func(cfg *Config) {
		cfg.SiteURL = "https://example.com"
		cfg.StaticDir = outputDir
		cfg.SiteBehavior = func(context.Context) (SiteBehavior, error) { return *behavior, nil }
	})

	if status, _, body := request(t, app, http.MethodGet, "/api/public/v1/languages", nil); status != http.StatusOK || hits.Load() != 1 {
		t.Fatalf("live public API = %d %s, upstream hits %d; want it proxied", status, body, hits.Load())
	}
	for _, path := range []string{apiCatalogPath, openAPIDiscoveryPath, "/.well-known/ard.json"} {
		if status, _, body := request(t, app, http.MethodGet, path, nil); status != http.StatusOK {
			t.Fatalf("live GET %s = %d %s, want 200", path, status, body)
		}
	}
	if _, header, _ := request(t, app, http.MethodGet, "/", nil); !strings.Contains(strings.Join(header.Values("Link"), ","), `rel="api-catalog"`) {
		t.Fatalf("live homepage Link headers = %v, want the api-catalog link", header.Values("Link"))
	}

	behavior.Static = true
	before := hits.Load()
	if status, _, _ := request(t, app, http.MethodGet, "/api/public/v1/languages", nil); status != http.StatusNotFound || hits.Load() != before {
		t.Fatalf("static public API = %d, upstream hits %d; want 404 without proxying", status, hits.Load()-before)
	}
	assertAPIDiscoveryOff(t, app, "<h1>custom missing</h1>", "<h1>home</h1>")

	// Before the first build pages render live, but the API and discovery stay off.
	if err := os.Remove(filepath.Join(outputDir, "current")); err != nil {
		t.Fatal(err)
	}
	before = hits.Load()
	if status, _, _ := request(t, app, http.MethodGet, "/api/public/v1/languages", nil); status != http.StatusNotFound || hits.Load() != before {
		t.Fatalf("unbuilt static public API = %d, upstream hits %d; want 404 without proxying", status, hits.Load()-before)
	}
	for _, path := range []string{apiCatalogPath, openAPIDiscoveryPath, "/.well-known/ard.json"} {
		if status, _, body := request(t, app, http.MethodGet, path, nil); status != http.StatusNotFound {
			t.Fatalf("unbuilt static GET %s = %d %s, want 404", path, status, body)
		}
	}
	if hits.Load() != before {
		t.Fatalf("unbuilt static discovery reached the renderer %d times", hits.Load()-before)
	}
	status, header, _ := request(t, app, http.MethodGet, "/", nil)
	if status != http.StatusOK || hits.Load() != before+1 {
		t.Fatalf("unbuilt static homepage = %d, renderer hits %d; want the live page", status, hits.Load()-before)
	}
	if links := strings.Join(header.Values("Link"), ","); strings.Contains(links, `rel="api-catalog"`) {
		t.Fatalf("unbuilt static homepage Link headers = %v, want no api-catalog link", header.Values("Link"))
	}
}

func assertAPIDiscoveryOff(t *testing.T, app *fiber.App, missingBody, homeBody string) {
	t.Helper()
	for _, path := range []string{apiCatalogPath, openAPIDiscoveryPath} {
		status, _, body := request(t, app, http.MethodGet, path, nil)
		if status != http.StatusNotFound || string(body) != missingBody {
			t.Fatalf("GET %s = %d %q, want 404 %q", path, status, body, missingBody)
		}
	}
	status, _, body := request(t, app, http.MethodGet, "/.well-known/ard.json", nil)
	if status != http.StatusNotFound || string(body) != "404 page not found\n" {
		t.Fatalf("GET /.well-known/ard.json = %d %q, want direct 404", status, body)
	}

	status, header, body := request(t, app, http.MethodGet, "/", nil)
	if status != http.StatusOK || string(body) != homeBody {
		t.Fatalf("GET / = %d %q, want 200 %q", status, body, homeBody)
	}
	if links := strings.Join(header.Values("Link"), ","); strings.Contains(links, `rel="api-catalog"`) {
		t.Fatalf("homepage Link headers = %v, want no api-catalog link", header.Values("Link"))
	}
}
