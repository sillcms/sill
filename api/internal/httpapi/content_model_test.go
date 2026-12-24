package httpapi_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/model"
	"gocms/api/internal/testdb"
)

const contentModelPath = "/api/v1/admin/content-model"

type contentModelBody struct {
	Data struct {
		ModelHash string `json:"model_hash"`
		Types     []struct {
			Key         string            `json:"key"`
			URLPattern  string            `json:"url_pattern"`
			ListColumns []string          `json:"list_columns"`
			Fields      []json.RawMessage `json:"fields"`
		} `json:"types"`
	} `json:"data"`
}

func TestContentModelManifest(t *testing.T) {
	app, pool := newApp(t)
	store := auth.NewStore(pool)
	editorID := testdb.User(t, pool, "editor")
	editor := issue(t, store, editorID, auth.NewToken{Name: "editor"})

	status, raw := request(t, app, http.MethodGet, contentModelPath, editor, "")
	if status != http.StatusOK {
		t.Fatalf("GET as an editor = %d %s, want 200", status, raw)
	}
	var body contentModelBody
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Data.ModelHash) != 64 {
		t.Errorf("model_hash = %q, want 64 hex characters", body.Data.ModelHash)
	}
	urls := map[string]string{}
	for _, typ := range body.Data.Types {
		urls[typ.Key] = typ.URLPattern
		if typ.Fields == nil || len(typ.ListColumns) == 0 {
			t.Errorf("type %s: fields = %v, list_columns = %v, want an array and at least one column", typ.Key, typ.Fields, typ.ListColumns)
		}
	}
	if urls["post"] != "/blog/{slug}" || urls["page"] != "/{slug}" {
		t.Errorf("url patterns = %v, want those of post and page", urls)
	}

	if status, _ := request(t, app, http.MethodGet, contentModelPath, "", ""); status != http.StatusUnauthorized {
		t.Errorf("GET without credentials = %d, want 401", status)
	}
	scoped := issue(t, store, editorID, auth.NewToken{Name: "scoped", Scopes: []string{string(auth.CapTokensManageOwn)}})
	if status, raw := request(t, app, http.MethodGet, contentModelPath, scoped, ""); status != http.StatusForbidden || !strings.Contains(string(raw), "entries:read") {
		t.Errorf("GET with a token without entries:read = %d %s, want 403 naming the capability", status, raw)
	}
}

func TestContentModelRevalidates(t *testing.T) {
	app, _ := newApp(t)
	get := func(etag string) *http.Response {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, contentModelPath, nil)
		req.Header.Set("Authorization", "Bearer "+adminToken)
		if etag != "" {
			req.Header.Set("If-None-Match", etag)
		}
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = resp.Body.Close() })
		return resp
	}

	first := get("")
	var body contentModelBody
	if err := json.NewDecoder(first.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	etag := first.Header.Get("ETag")
	if etag != `"`+body.Data.ModelHash+`"` {
		t.Fatalf("ETag = %s, want the quoted model_hash %s", etag, body.Data.ModelHash)
	}
	if cc := first.Header.Get("Cache-Control"); cc != "private, no-cache" {
		t.Errorf("Cache-Control = %q, want private, no-cache", cc)
	}
	if resp := get(etag); resp.StatusCode != http.StatusNotModified {
		t.Errorf("GET with the current ETag = %d, want 304", resp.StatusCode)
	}
	if resp := get(`"other"`); resp.StatusCode != http.StatusOK {
		t.Errorf("GET with another ETag = %d, want 200", resp.StatusCode)
	}
}

func TestContentModelHasNoWriteRoute(t *testing.T) {
	app, _ := newApp(t)
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		status, raw := request(t, app, method, contentModelPath, adminToken, "{}")
		if status != http.StatusMethodNotAllowed && status != http.StatusNotFound {
			t.Errorf("%s as an administrator = %d %s, want 405 or 404", method, status, raw)
		}
	}
	for _, r := range app.GetRoutes(true) {
		if strings.Contains(r.Path, "content-model") && !slices.Contains([]string{fiber.MethodGet, fiber.MethodHead}, r.Method) {
			t.Errorf("%s %s can write to the content model", r.Method, r.Path)
		}
	}
}

func TestContentModelServesTheModelItWasGiven(t *testing.T) {
	custom, err := model.New(model.Type{
		Key: "event", Label: "Events", Singular: "event", Plural: "events", Icon: "calendar",
		ListColumns: []string{"title", "venue"},
		Fields:      []model.Field{model.Text("venue").Required().MaxLength(120)},
	})
	if err != nil {
		t.Fatal(err)
	}
	app, _ := newApp(t, func(d *httpapi.Deps) { d.ContentModel = custom })
	status, raw := request(t, app, http.MethodGet, contentModelPath, adminToken, "")
	want := `"fields":[{"key":"venue","kind":"text","label":"Venue","required":true,"translatable":true,"searchable":false,"unique":false,"admin_only":false,"sortable":false,"max_length":120}]`
	if status != http.StatusOK || !strings.Contains(string(raw), want) {
		t.Fatalf("GET = %d %s, want 200 with %s", status, raw, want)
	}
}
