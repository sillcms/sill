package httpapi_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"gocms/api/internal/cachelifetime"
	"gocms/api/internal/httpapi"
	"gocms/api/openapi"
)

// MCP speaks JSON-RPC and is described by the MCP protocol, not OpenAPI.
// The redirect export and the preview lookup serve only the renderer on the
// private API listener; public.json describes the routes available through
// the front door. The visitor comment form endpoints serve only the renderer
// behind the front door's site key and are no API of their own.
var undocumentedRoutes = []string{
	"/mcp",
	"/api/public/v1/redirects",
	"/api/public/v1/preview",
	"/api/internal/comments/form/:entry",
	"/api/internal/comments/submit/:entry",
}

var fiberParam = regexp.MustCompile(`:([A-Za-z_]+)`)

func TestOpenAPIDescribesEveryRoute(t *testing.T) {
	app := httpapi.New(httpapi.Deps{TwoFactorEnabled: true})
	documents := map[string]map[string]map[string]any{
		"public.json": openAPIPaths(t, openapi.Public),
		"admin.json":  openAPIPaths(t, openapi.Admin),
	}
	registered := map[string]bool{}
	for _, r := range app.GetRoutes(true) {
		if slices.Contains(undocumentedRoutes, r.Path) {
			continue
		}
		file, path := "admin.json", r.Path
		if rest, ok := strings.CutPrefix(r.Path, "/api/public/v1"); ok {
			file, path = "public.json", rest
		}
		path = fiberParam.ReplaceAllString(path, "{$1}")
		method := strings.ToLower(r.Method)
		// A HEAD route serves its GET operation without a body.
		if r.Method == http.MethodHead {
			method = "get"
		}
		registered[file+" "+method+" "+path] = true
		if _, ok := documents[file][path][method]; !ok {
			t.Errorf("%s %s is registered but %s has no %s %s operation", r.Method, r.Path, file, method, path)
		}
	}
	for file, paths := range documents {
		for path, item := range paths {
			for method := range item {
				if !registered[file+" "+method+" "+path] {
					t.Errorf("%s describes %s %s, which is not a registered route", file, method, path)
				}
			}
		}
	}
}

func openAPIPaths(t *testing.T, raw []byte) map[string]map[string]any {
	t.Helper()
	var doc struct {
		OpenAPI string                    `json:"openapi"`
		Paths   map[string]map[string]any `json:"paths"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("decode OpenAPI: %v", err)
	}
	if doc.OpenAPI != "3.1.0" || len(doc.Paths) == 0 {
		t.Fatalf("openapi = %q with %d paths", doc.OpenAPI, len(doc.Paths))
	}
	return doc.Paths
}

func TestAdminOpenAPIIsServed(t *testing.T) {
	app := httpapi.New(httpapi.Deps{})
	resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/v1/openapi.json", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var doc map[string]any
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&doc) != nil || doc["openapi"] != "3.1.0" {
		t.Fatalf("GET /api/v1/openapi.json status = %d, openapi = %v", resp.StatusCode, doc["openapi"])
	}
}

// PAGE_CACHE_TTL has no upper limit, and the settings API returns it as the
// default lifetime of every page kind.
func TestOpenAPIAllowsEveryDefaultCacheLifetime(t *testing.T) {
	var doc struct {
		Components struct {
			Schemas struct {
				CacheLifetimes struct {
					Properties map[cachelifetime.Kind]struct {
						Maximum *int `json:"maximum"`
					} `json:"properties"`
				} `json:"CacheLifetimes"`
			} `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(openapi.Admin, &doc); err != nil {
		t.Fatal(err)
	}
	for kind, seconds := range cachelifetime.Defaults(48 * time.Hour) {
		property, ok := doc.Components.Schemas.CacheLifetimes.Properties[kind]
		if !ok {
			t.Errorf("CacheLifetimes has no %s", kind)
		} else if property.Maximum != nil && seconds > *property.Maximum {
			t.Errorf("with PAGE_CACHE_TTL=48h the default of %s is %d, over the maximum %d", kind, seconds, *property.Maximum)
		}
	}
}
