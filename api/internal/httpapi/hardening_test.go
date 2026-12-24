package httpapi_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/adaptor"
	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"gocms/api/internal/auth"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/testdb"
)

// Publishing decides on the entries and versions the person saw, as scheduling does.
func TestPublishRefusesAReleaseThatChangedSinceItWasRead(t *testing.T) {
	f := newScheduleFixture(t)
	seen := getRelease(t, f.app, f.editor.token, f.release.ID)
	third := createReleaseEntry(t, f.pool, f.user, "post", "late-"+uuid.NewString()[:8], "Added later")
	addToRelease(t, f.app, f.editor.token, f.release.ID, third.ID, http.StatusOK)

	publish := func(at any) (int, []byte) {
		return opsJSON(t, f.app, http.MethodPost, "/api/v1/admin/releases/"+f.release.ID.String()+"/publish", f.editor.token,
			map[string]any{"expected_updated_at": at})
	}
	if status, raw := publish(seen.UpdatedAt); status != http.StatusConflict {
		t.Fatalf("publish a release that changed = %d %s, want 409", status, raw)
	}
	if status := f.entryStatus(t, third.ID); status != "draft" {
		t.Fatalf("entry added later = %q, want draft", status)
	}
	if status, raw := publish(getRelease(t, f.app, f.editor.token, f.release.ID).UpdatedAt); status != http.StatusOK {
		t.Fatalf("publish the release as read = %d %s, want 200", status, raw)
	}
}

func TestScopedTokensCannotChangeSignInSettings(t *testing.T) {
	app, pool := newApp(t, func(d *httpapi.Deps) { d.TwoFactorEnabled = true })
	admin := opsUser(t, pool, "administrator")
	scoped := scopedToken(t, pool, admin.id, auth.CapSettingsManage)
	for _, policy := range []string{"session-policy", "two-factor-policy", "password-policy", "oidc-policy"} {
		path := "/api/v1/admin/security/" + policy
		status, raw := opsJSON(t, app, http.MethodGet, path, scoped, nil)
		if status != http.StatusOK {
			t.Fatalf("read %s with a scoped token = %d %s, want 200", policy, status, raw)
		}
		var current struct{ Data json.RawMessage }
		if err := json.Unmarshal(raw, &current); err != nil {
			t.Fatal(err)
		}
		if status, raw := opsJSON(t, app, http.MethodPut, path, scoped, current.Data); status != http.StatusForbidden {
			t.Errorf("change %s with a scoped token = %d %s, want 403", policy, status, raw)
		}
		if status, raw := opsJSON(t, app, http.MethodPut, path, admin.token, current.Data); status != http.StatusOK {
			t.Errorf("change %s with a full token = %d %s, want 200", policy, status, raw)
		}
	}
}

func TestDuplicatesCountAgainstTheSaveLimit(t *testing.T) {
	app, pool := newApp(t, func(d *httpapi.Deps) { d.EntrySaveRate = 2 })
	author := opsUser(t, pool, "author")
	source := opsEntry(t, app, author, "limited-"+uuid.NewString()[:8], nil)
	duplicate := func() int {
		status, _ := opsJSON(t, app, http.MethodPost, "/api/v1/admin/entries/"+source.String()+"/duplicate", author.token, nil)
		return status
	}
	if status := duplicate(); status != http.StatusCreated {
		t.Fatalf("second save = %d, want 201", status)
	}
	if status := duplicate(); status != http.StatusTooManyRequests {
		t.Fatalf("third save = %d, want 429", status)
	}
}

type bearer string

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+string(b))
	return http.DefaultTransport.RoundTrip(r)
}

// The admin API and MCP share one save limit per user.
func TestMCPWritesCountAgainstTheSaveLimit(t *testing.T) {
	app, pool := newApp(t, func(d *httpapi.Deps) { d.EntrySaveRate = 2 })
	author := opsUser(t, pool, "author")
	opsEntry(t, app, author, "limited-"+uuid.NewString()[:8], nil)

	server := httptest.NewServer(adaptor.FiberApp(app))
	t.Cleanup(server.Close)
	session, err := mcp.NewClient(&mcp.Implementation{Name: "limit-test", Version: "v0"}, nil).Connect(t.Context(),
		&mcp.StreamableClientTransport{Endpoint: server.URL + "/mcp", HTTPClient: &http.Client{Transport: bearer(author.token)},
			DisableStandaloneSSE: true, MaxRetries: -1}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	call := func(tool string, args map[string]any) (failed bool, text string) {
		t.Helper()
		result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: tool, Arguments: args})
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(result.Content)
		if err != nil {
			t.Fatal(err)
		}
		return result.IsError, string(raw)
	}
	create := func() (bool, string) {
		return call("create_entry", map[string]any{"type": "post", "slug": "mcp-" + uuid.NewString()[:8], "lang": "en", "title": "By agent"})
	}
	if failed, text := create(); failed {
		t.Fatalf("second save: %s", text)
	}
	if failed, text := create(); !failed || !strings.Contains(text, "too many") {
		t.Fatalf("third save, by MCP: failed = %v, %s; want the limit named", failed, text)
	}
	if failed, text := call("list_entries", map[string]any{}); failed {
		t.Fatalf("read at the save limit: %s", text)
	}
	if status, _ := opsJSON(t, app, http.MethodPost, "/api/v1/admin/entries", author.token,
		map[string]any{"type": "post", "slug": "rest-" + uuid.NewString()[:8], "lang": "en", "title": "By hand"}); status != http.StatusTooManyRequests {
		t.Fatalf("fourth save, by the admin API = %d, want 429", status)
	}
}

// An unknown type is refused, so no cache keeps a copy for each: the front door
// stores only a 200.
func TestUnknownPublicTypeIsNotCacheable(t *testing.T) {
	app, pool := newApp(t)
	testdb.Reset(t, pool)
	for typ, want := range map[string]int{"post": http.StatusOK, "unknown": http.StatusUnprocessableEntity} {
		res, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/public/v1/entries?lang=en&type="+typ, nil))
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if res.StatusCode != want {
			t.Errorf("type %s = %d, want %d", typ, res.StatusCode, want)
		}
		if cc := res.Header.Get(fiber.HeaderCacheControl); want == http.StatusOK && strings.Contains(cc, "no-store") {
			t.Errorf("type %s: Cache-Control %q, want a list that caches keep", typ, cc)
		}
	}
}
