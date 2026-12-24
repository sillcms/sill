package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/redirects"
	"gocms/api/internal/testdb"
)

func TestRedirectToolsAPI(t *testing.T) {
	app, pool := testApp(t)
	testdb.Reset(t, pool)
	authStore := auth.NewStore(pool)
	editor, err := authStore.CreateUser(context.Background(), uuid.NewString()+"@example.test", "Rule Editor", auth.RoleEditor)
	if err != nil {
		t.Fatalf("create editor: %v", err)
	}
	token, _, err := authStore.CreateToken(context.Background(), editor.ID, "test", nil)
	if err != nil {
		t.Fatalf("create token: %v", err)
	}

	status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/redirects", token,
		map[string]any{"source_path": "/news/:slug/", "target": "/blog/:slug/", "status": 301})
	if status != fiber.StatusCreated {
		t.Fatalf("create status = %d body %s", status, raw)
	}
	var created struct {
		Data  redirects.Redirect   `json:"data"`
		Check redirects.TestResult `json:"check"`
	}
	if err := json.Unmarshal(raw, &created); err != nil {
		t.Fatalf("decode create: %v", err)
	}
	if created.Data.MatchKind != redirects.MatchPattern || created.Data.CreatedByName == nil || *created.Data.CreatedByName != "Rule Editor" ||
		created.Check.Target != "/blog/slug/" {
		t.Fatalf("create response = %s", raw)
	}

	status, raw = apiRequest(t, app, http.MethodPost, "/api/v1/admin/redirects/bulk", token, map[string]any{
		"redirects": []map[string]any{
			{"source_path": "/old-a/", "target": "/a/", "status": 301},
			{"source_path": "/news/:slug/", "target": "/x/", "status": 301},
		},
	})
	results := decodeData[[]redirects.RowResult](t, raw)
	if status != fiber.StatusOK || len(results) != 2 || results[0].Result != redirects.RowCreated || results[1].Result != redirects.RowExists {
		t.Fatalf("bulk = %d %s", status, raw)
	}

	status, raw = csvRequest(t, app, "/api/v1/admin/redirects/import?dry_run=true", token, "source_path,target,status\n/old-b/,/b/,302\nold-c,/c/,301\n")
	results = decodeData[[]redirects.RowResult](t, raw)
	if status != fiber.StatusOK || len(results) != 2 || results[0].Result != redirects.RowReady || results[1].Result != redirects.RowInvalid {
		t.Fatalf("import dry run = %d %s", status, raw)
	}
	status, raw = csvRequest(t, app, "/api/v1/admin/redirects/import", token, "/old-b/,/b/,302\n")
	results = decodeData[[]redirects.RowResult](t, raw)
	if status != fiber.StatusOK || len(results) != 1 || results[0].Result != redirects.RowCreated {
		t.Fatalf("import = %d %s", status, raw)
	}

	status, raw = apiRequest(t, app, http.MethodGet, "/api/v1/admin/redirects?q=old-&type=302", token, nil)
	var page struct {
		Data   []redirects.Redirect `json:"data"`
		Totals redirects.Totals     `json:"totals"`
	}
	if err := json.Unmarshal(raw, &page); err != nil || status != fiber.StatusOK {
		t.Fatalf("list = %d %s", status, raw)
	}
	if len(page.Data) != 1 || page.Data[0].SourcePath != "/old-b/" || page.Totals != (redirects.Totals{Total: 1, All: 3, Exact: 2, Pattern: 1}) {
		t.Fatalf("filtered list = %s", raw)
	}
	if status, _ := apiRequest(t, app, http.MethodGet, "/api/v1/admin/redirects?type=permanent", token, nil); status != fiber.StatusBadRequest {
		t.Fatalf("non-numeric type status = %d, want 400", status)
	}
	if status, _ := apiRequest(t, app, http.MethodGet, "/api/v1/admin/redirects?match=regex", token, nil); status != fiber.StatusUnprocessableEntity {
		t.Fatalf("unknown match status = %d, want 422", status)
	}

	status, raw = apiRequest(t, app, http.MethodPost, "/api/v1/admin/redirects/test", token,
		map[string]any{"path": "/news/hello/"})
	res := decodeData[redirects.TestResult](t, raw)
	if status != fiber.StatusOK || res.Rule == nil || res.Rule.SourcePath != "/news/:slug/" || res.Destination != "/blog/hello/" {
		t.Fatalf("test = %d %s", status, raw)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/redirects/export", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := app.Test(req, fiber.TestConfig{Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("export: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != fiber.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/csv") ||
		string(body) != "source_path,target,status\n/news/:slug/,/blog/:slug/,301\n/old-a/,/a/,301\n/old-b/,/b/,302\n" {
		t.Fatalf("export = %d %q %q", resp.StatusCode, resp.Header.Get("Content-Type"), body)
	}
}

func csvRequest(t *testing.T, app *fiber.App, path, token, body string) (int, []byte) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "text/csv")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := app.Test(req, fiber.TestConfig{Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("POST %s: %v", path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	return resp.StatusCode, raw
}

func TestRedirectTestNamesOnlyEntriesTheCallerMayRead(t *testing.T) {
	app, pool := testApp(t)
	testdb.Reset(t, pool)
	authStore := auth.NewStore(pool)
	_, editor := deployRetryToken(t, authStore, auth.RoleEditor, nil)
	_, narrow := deployRetryToken(t, authStore, auth.RoleEditor, []string{string(auth.CapRedirectsManage)})
	exec := func(sql string) {
		t.Helper()
		if _, err := pool.Exec(t.Context(), sql); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO entries (id, translation_group, type, lang, slug, title, status, published_at)
		SELECT id, id, 'page', 'en', slug, slug, status, CASE WHEN status = 'published' THEN now() END
		FROM (VALUES (gen_random_uuid(), 'secret-plan', 'draft'), (gen_random_uuid(), 'other-plan', 'draft'),
			(gen_random_uuid(), 'open-page', 'published')) AS v (id, slug, status)`)
	exec(`INSERT INTO redirects (id, source_path, target, status, only_when_missing)
		VALUES (gen_random_uuid(), '/secret-plan/', '/elsewhere/', 301, true), (gen_random_uuid(), '/to-open/', '/open-page/', 301, false)`)

	for _, tc := range []struct {
		name, token string
		draft       bool
	}{
		{"editor", editor, true},
		{"token with redirects:manage only", narrow, false},
	} {
		post := func(path string, body map[string]any) []byte {
			t.Helper()
			status, raw := apiRequest(t, app, http.MethodPost, path, tc.token, body)
			if status != fiber.StatusOK && status != fiber.StatusCreated {
				t.Fatalf("%s: POST %s = %d %s", tc.name, path, status, raw)
			}
			return raw
		}
		test := func(path string) redirects.TestResult {
			t.Helper()
			return decodeData[redirects.TestResult](t, post("/api/v1/admin/redirects/test", map[string]any{"path": path}))
		}
		var saved struct {
			Check redirects.TestResult `json:"check"`
		}
		raw := post("/api/v1/admin/redirects", map[string]any{"source_path": "/plan-" + uuid.NewString() + "/", "target": "/other-plan/", "status": 301})
		if err := json.Unmarshal(raw, &saved); err != nil {
			t.Fatal(err)
		}
		if got := test("/secret-plan/").SourceEntry != nil; got != tc.draft {
			t.Errorf("%s: names the draft at the path = %v, want %v", tc.name, got, tc.draft)
		}
		if got := saved.Check.TargetEntry != nil; got != tc.draft {
			t.Errorf("%s: a saved redirect names its draft target = %v, want %v", tc.name, got, tc.draft)
		}
		if test("/to-open/").TargetEntry == nil {
			t.Errorf("%s: does not name the published target", tc.name)
		}
	}
}
