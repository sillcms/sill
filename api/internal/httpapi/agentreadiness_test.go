package httpapi_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gocms/api/internal/auth"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/testdb"
)

func readinessSite(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			_, _ = w.Write([]byte("User-agent: *\nAllow: /\n"))
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestAgentReadinessRunReturnsScoreAndChecks(t *testing.T) {
	siteURL := readinessSite(t)
	app, _ := newApp(t, func(d *httpapi.Deps) {
		d.SiteURL = siteURL
		d.ReadinessLocal = true
	})
	status, raw := request(t, app, http.MethodPost, "/api/v1/admin/agent-readiness/run", adminToken, "")
	if status != http.StatusOK {
		t.Fatalf("status = %d %s", status, raw)
	}
	var body struct {
		Data struct {
			Score  int `json:"score"`
			Checks []struct {
				ID, Status, Meaning, Fix string
			} `json:"checks"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	var llms bool
	for _, c := range body.Data.Checks {
		if c.Status == "" || c.Meaning == "" || c.Fix == "" {
			t.Errorf("check %+v is incomplete", c)
		}
		if strings.EqualFold(c.ID, "llms-txt") {
			llms = c.Status == "fail" && strings.Contains(c.Fix, "Agents")
		}
	}
	if !llms || len(body.Data.Checks) == 0 {
		t.Fatalf("llms-txt must fail with a fix pointing at Agents: %s", raw)
	}

	status, raw = request(t, app, http.MethodGet, "/api/v1/admin/agent-readiness", adminToken, "")
	if status != http.StatusOK || !strings.Contains(string(raw), `"score"`) {
		t.Fatalf("GET last = %d %s", status, raw)
	}
}

func TestAgentReadinessCooldown(t *testing.T) {
	siteURL := readinessSite(t)
	app, pool := newApp(t, func(d *httpapi.Deps) {
		d.SiteURL = siteURL
		d.ReadinessLocal = true
	})
	// A second administrator: the cooldown is for the site, not per token.
	other, _, err := auth.NewStore(pool).CreateToken(t.Context(), testdb.User(t, pool, "administrator"), "second", nil)
	if err != nil {
		t.Fatal(err)
	}
	if status, raw := request(t, app, http.MethodPost, "/api/v1/admin/agent-readiness/run", adminToken, ""); status != http.StatusOK {
		t.Fatalf("first run = %d %s", status, raw)
	}
	req, _ := http.NewRequest(http.MethodPost, "/api/v1/admin/agent-readiness/run", nil)
	req.Header.Set("Authorization", "Bearer "+other)
	res, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusTooManyRequests || res.Header.Get("Retry-After") == "" {
		t.Fatalf("second run = %d, Retry-After %q", res.StatusCode, res.Header.Get("Retry-After"))
	}
}

func TestAgentReadinessRefusedAddressDoesNotSpendTheCooldown(t *testing.T) {
	good := readinessSite(t)
	for name, siteURL := range map[string]string{"empty": "", "ftp": "ftp://example.com", "query": good + "/?token=sekret-query", "escaped slash": good + "/teams/a%2Fb"} {
		app, _ := newApp(t, func(d *httpapi.Deps) {
			d.SiteURL = siteURL
			d.ReadinessLocal = true
		})
		for i := range 2 {
			status, raw := request(t, app, http.MethodPost, "/api/v1/admin/agent-readiness/run", adminToken, "")
			if status != http.StatusConflict {
				t.Fatalf("%s call %d = %d %s, want 409 both times", name, i, status, raw)
			}
			if strings.Contains(string(raw), "sekret-query") {
				t.Fatalf("%s: the refusal repeats the query: %s", name, raw)
			}
		}
	}
}

func TestAgentReadinessRefusesPrivateSiteURL(t *testing.T) {
	siteURL := readinessSite(t) // a loopback address
	app, _ := newApp(t, func(d *httpapi.Deps) { d.SiteURL = siteURL })
	status, raw := request(t, app, http.MethodPost, "/api/v1/admin/agent-readiness/run", adminToken, "")
	if status != http.StatusUnprocessableEntity || !strings.Contains(string(raw), `"status":422`) {
		t.Fatalf("status = %d %s", status, raw)
	}
	if strings.Contains(string(raw), siteURL) {
		t.Fatalf("the refusal repeats the address: %s", raw)
	}
	if status, raw := request(t, app, http.MethodPost, "/api/v1/admin/agent-readiness/run", adminToken, ""); status != http.StatusTooManyRequests {
		t.Fatalf("second refused run = %d %s, want 429", status, raw)
	}
}

func TestAgentReadinessNeedsSettingsCapability(t *testing.T) {
	app, pool := newApp(t)
	store := auth.NewStore(pool)
	for _, role := range []string{"editor", "author", "contributor"} {
		token, _, err := store.CreateToken(t.Context(), testdb.User(t, pool, role), "readiness", nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, call := range [][2]string{{http.MethodPost, "/api/v1/admin/agent-readiness/run"}, {http.MethodGet, "/api/v1/admin/agent-readiness"}} {
			if status, raw := request(t, app, call[0], call[1], token, ""); status != http.StatusForbidden {
				t.Errorf("%s %s as %s = %d %s", call[0], call[1], role, status, raw)
			}
		}
	}
}

func TestAgentReadinessNeedsSettingsScopeOnTheToken(t *testing.T) {
	app, pool := newApp(t)
	store := auth.NewStore(pool)
	// An administrator whose token is scoped to something else.
	token, _, err := store.IssueToken(t.Context(), testdb.User(t, pool, "administrator"), auth.Credential{},
		auth.NewToken{Name: "scoped", Scopes: []string{string(auth.CapEntriesRead)}})
	if err != nil {
		t.Fatal(err)
	}
	for _, call := range [][2]string{{http.MethodPost, "/api/v1/admin/agent-readiness/run"}, {http.MethodGet, "/api/v1/admin/agent-readiness"}} {
		if status, raw := request(t, app, call[0], call[1], token, ""); status != http.StatusForbidden {
			t.Errorf("%s %s = %d %s", call[0], call[1], status, raw)
		}
	}
}
