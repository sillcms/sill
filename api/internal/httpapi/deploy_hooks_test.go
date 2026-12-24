package httpapi

import (
	"bytes"
	"net/http"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"gocms/api/internal/auth"
	"gocms/api/internal/deploy"
	"gocms/api/internal/testdb"
)

func deployHookTestApp(t *testing.T, configs []deploy.HookConfig) (*fiber.App, *pgxpool.Pool, string, string) {
	t.Helper()
	pool := testdb.Open(t)
	jobs, err := river.NewClient[pgx.Tx](riverpgxv5.New(pool), &river.Config{})
	if err != nil {
		t.Fatalf("river client: %v", err)
	}
	authStore := auth.NewStore(pool)
	tokenFor := func(role auth.Role) string {
		t.Helper()
		u, err := authStore.CreateUser(t.Context(), uuid.NewString()+"@example.test", string(role), role)
		if err != nil {
			t.Fatalf("create %s: %v", role, err)
		}
		tok, _, err := authStore.CreateToken(t.Context(), u.ID, "test", nil)
		if err != nil {
			t.Fatalf("create %s token: %v", role, err)
		}
		return tok
	}
	app := New(Deps{Pool: pool, Auth: authStore, DeployHooks: deploy.NewHookStore(pool, jobs, configs)})
	return app, pool, tokenFor(auth.RoleAdministrator), tokenFor(auth.RoleEditor)
}

func TestDeployHookAPI(t *testing.T) {
	configs := []deploy.HookConfig{
		{Name: "netlify", URL: "https://api.netlify.com/build_hooks/abc1234"},
		{Name: "backup", URL: "http://localhost:49999/hook?token=secret-token"},
	}
	app, pool, adminTok, editorTok := deployHookTestApp(t, configs)

	status, raw := apiRequest(t, app, http.MethodGet, "/api/v1/admin/deploy-hooks", adminTok, nil)
	if status != fiber.StatusOK {
		t.Fatalf("GET /deploy-hooks = %d %s", status, raw)
	}
	if bytes.Contains(raw, []byte("abc1234")) || bytes.Contains(raw, []byte("secret-token")) || bytes.Contains(raw, []byte("token=")) {
		t.Fatalf("GET /deploy-hooks leaks a hook URL: %s", raw)
	}
	hooks := decodeData[[]deploy.Hook](t, raw)
	if len(hooks) != 2 || hooks[0].Name != "netlify" || hooks[1].Name != "backup" {
		t.Fatalf("hooks = %+v", hooks)
	}
	if hooks[0].URL != "https://api.netlify.com/build_hooks/••••1234" {
		t.Fatalf("netlify masked URL = %q", hooks[0].URL)
	}
	if !hooks[0].Enabled || hooks[0].Runs != deploy.HookRunsPublish || hooks[0].LastRun != nil {
		t.Fatalf("netlify defaults = %+v", hooks[0])
	}

	for _, tc := range []struct {
		method, path string
	}{
		{http.MethodGet, "/api/v1/admin/deploy-hooks"},
		{http.MethodPatch, "/api/v1/admin/deploy-hooks/netlify"},
		{http.MethodPost, "/api/v1/admin/deploy-hooks/netlify/run"},
	} {
		body := any(nil)
		if tc.method == http.MethodPatch {
			body = map[string]any{"enabled": true}
		}
		if status, raw := apiRequest(t, app, tc.method, tc.path, editorTok, body); status != fiber.StatusForbidden {
			t.Fatalf("editor %s %s = %d %s, want 403", tc.method, tc.path, status, raw)
		}
	}
	for _, tc := range []struct {
		method, path string
	}{
		{http.MethodPost, "/api/v1/admin/deploy-hooks"},
		{http.MethodDelete, "/api/v1/admin/deploy-hooks/netlify"},
	} {
		if status, _ := apiRequest(t, app, tc.method, tc.path, adminTok, nil); status != fiber.StatusNotFound && status != fiber.StatusMethodNotAllowed {
			t.Fatalf("%s %s = %d, want 404 or 405", tc.method, tc.path, status)
		}
	}

	off := false
	status, raw = apiRequest(t, app, http.MethodPatch, "/api/v1/admin/deploy-hooks/netlify", adminTok, map[string]any{"enabled": off})
	if status != fiber.StatusOK {
		t.Fatalf("PATCH enabled = %d %s", status, raw)
	}
	hook := decodeData[deploy.Hook](t, raw)
	if hook.Enabled || hook.Name != "netlify" || strings.Contains(hook.URL, "abc1234") {
		t.Fatalf("patched hook = %+v", hook)
	}
	status, raw = apiRequest(t, app, http.MethodPatch, "/api/v1/admin/deploy-hooks/backup", adminTok, map[string]any{"runs": deploy.HookRunsManual})
	if status != fiber.StatusOK {
		t.Fatalf("PATCH runs = %d %s", status, raw)
	}
	if hook := decodeData[deploy.Hook](t, raw); hook.Runs != deploy.HookRunsManual || !hook.Enabled {
		t.Fatalf("patched backup = %+v", hook)
	}
	if status, raw := apiRequest(t, app, http.MethodPatch, "/api/v1/admin/deploy-hooks/backup", adminTok, map[string]any{"runs": "always"}); status != fiber.StatusUnprocessableEntity {
		t.Fatalf("PATCH invalid runs = %d %s, want 422", status, raw)
	}
	for _, tc := range []struct {
		method, path string
		body         any
	}{
		{http.MethodPatch, "/api/v1/admin/deploy-hooks/missing", map[string]any{"enabled": true}},
		{http.MethodPost, "/api/v1/admin/deploy-hooks/missing/run", nil},
	} {
		if status, raw := apiRequest(t, app, tc.method, tc.path, adminTok, tc.body); status != fiber.StatusNotFound {
			t.Fatalf("%s %s = %d %s, want 404", tc.method, tc.path, status, raw)
		}
	}

	status, raw = apiRequest(t, app, http.MethodPost, "/api/v1/admin/deploy-hooks/backup/run", adminTok, nil)
	if status != fiber.StatusAccepted {
		t.Fatalf("POST backup/run = %d %s, want 202", status, raw)
	}
	var rows, jobs int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM deploys WHERE kind = 'hook' AND hook_name = 'backup'`).Scan(&rows); err != nil {
		t.Fatalf("count hook rows: %v", err)
	}
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM river_job WHERE kind = 'deploy_hook'`).Scan(&jobs); err != nil {
		t.Fatalf("count hook jobs: %v", err)
	}
	if rows != 1 || jobs != 1 {
		t.Fatalf("manual run rows/jobs = %d/%d, want 1/1", rows, jobs)
	}
	if status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/deploy-hooks/netlify/run", adminTok, nil); status != fiber.StatusConflict {
		t.Fatalf("POST disabled netlify/run = %d %s, want 409", status, raw)
	}
}

func TestDeployHooksNameOnlyWhatTheCallerMaySee(t *testing.T) {
	app, pool, admin, _ := deployHookTestApp(t, []deploy.HookConfig{{Name: "netlify", URL: "https://api.netlify.com/build_hooks/abc1234"}})
	authStore := auth.NewStore(pool)
	person, _ := deployRetryToken(t, authStore, auth.RoleEditor, nil)
	_, narrow := deployRetryToken(t, authStore, auth.RoleAdministrator, []string{string(auth.CapDeploysManage)})
	if _, err := pool.Exec(t.Context(), `INSERT INTO deploys (status, kind, summary, hook_name, actor_id, finished_at)
		VALUES ('succeeded', 'hook', 'Published ''Secret plan''', 'netlify', $1, now())`, person); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, token string
		sees        bool
	}{{"administrator", admin, true}, {"token with deploys:manage only", narrow, false}} {
		status, raw := apiRequest(t, app, http.MethodGet, "/api/v1/admin/deploy-hooks", tc.token, nil)
		if status != fiber.StatusOK {
			t.Fatalf("%s: GET = %d %s", tc.name, status, raw)
		}
		hooks := decodeData[[]deploy.Hook](t, raw)
		status, raw = apiRequest(t, app, http.MethodPatch, "/api/v1/admin/deploy-hooks/netlify", tc.token, map[string]any{"enabled": true})
		if status != fiber.StatusOK {
			t.Fatalf("%s: PATCH = %d %s", tc.name, status, raw)
		}
		for route, hook := range map[string]deploy.Hook{"GET": hooks[0], "PATCH": decodeData[deploy.Hook](t, raw)} {
			if hook.LastRun == nil || hook.LastRun.HookName != "netlify" {
				t.Fatalf("%s: %s last run = %+v, want the hook's run", tc.name, route, hook.LastRun)
			}
			if entry, actor := hook.LastRun.Summary != "", hook.LastRun.Actor != nil; entry != tc.sees || actor != tc.sees {
				t.Errorf("%s: %s names the entry = %v and the person = %v, want %v", tc.name, route, entry, actor, tc.sees)
			}
		}
	}
}
