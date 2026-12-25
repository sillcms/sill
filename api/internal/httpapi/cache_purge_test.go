package httpapi

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"gocms/api/internal/auth"
	"gocms/api/internal/deploy"
	"gocms/api/internal/settings"
	"gocms/api/internal/testdb"
)

func TestCachePurgeAPI(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()

	jobs, err := river.NewClient[pgx.Tx](riverpgxv5.New(pool), &river.Config{})
	if err != nil {
		t.Fatalf("river client: %v", err)
	}
	notifier := deploy.NewNotifier(jobs, deploy.Settings{Debounce: 5 * time.Second})
	authStore := auth.NewStore(pool)
	app := New(Deps{
		Pool:     pool,
		Auth:     authStore,
		Settings: settings.NewStore(pool, notifier),
		Deploys:  notifier,
	})
	token := func(role auth.Role) string {
		t.Helper()
		u, err := authStore.CreateUser(ctx, uuid.NewString()+"@example.test", string(role), role)
		if err != nil {
			t.Fatalf("create %s: %v", role, err)
		}
		tok, _, err := authStore.CreateToken(ctx, u.ID, "test", nil)
		if err != nil {
			t.Fatalf("create token: %v", err)
		}
		return tok
	}
	editorTok, authorTok := token(auth.RoleEditor), token(auth.RoleAuthor)

	multibyteBoundary := "/" + strings.Repeat("é", 2047)
	status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/cache/purge", editorTok,
		map[string]any{"paths": []string{"/about", "/blog/hello/", "/x/../blog//%63ontact%09/", "/x/%09./../b/", "/%FF/../team%09/", multibyteBoundary}})
	if status != fiber.StatusAccepted {
		t.Fatalf("editor purge = %d %s, want 202", status, raw)
	}
	rows, err := pool.Query(ctx, `SELECT tag FROM pending_publish_tags`)
	if err != nil {
		t.Fatalf("read pending tags: %v", err)
	}
	pending, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatalf("read pending tags: %v", err)
	}
	for _, want := range []string{"path:/about", "path:/blog/hello", "path:/blog/contact", "path:/x/b", "path:/team"} {
		if !slices.Contains(pending, want) {
			t.Errorf("pending tags %v lack %s", pending, want)
		}
	}

	tooMany := make([]string, 51)
	for i := range tooMany {
		tooMany[i] = "/p"
	}
	for _, tc := range []struct {
		paths []string
		named string
	}{
		{[]string{"//evil.example"}, "//evil.example"},
		{[]string{"about"}, "about"},
		{[]string{"/" + strings.Repeat("a", 2048)}, ""},
		{[]string{}, ""},
		{tooMany, ""},
	} {
		status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/cache/purge", editorTok, map[string]any{"paths": tc.paths})
		if status != fiber.StatusUnprocessableEntity {
			t.Errorf("purge of %d paths = %d %s, want 422", len(tc.paths), status, raw)
		}
		if tc.named != "" && !strings.Contains(string(raw), tc.named) {
			t.Errorf("422 for %q does not name the path: %s", tc.named, raw)
		}
	}

	for _, tc := range []struct {
		path  string
		token string
	}{
		{"/api/v1/admin/cache/purge", authorTok},
		{"/api/v1/admin/cache/clear", editorTok},
		{"/api/v1/admin/deploys", authorTok},
	} {
		if status, raw := apiRequest(t, app, http.MethodPost, tc.path, tc.token, map[string]any{"paths": []string{"/about"}}); status != fiber.StatusForbidden {
			t.Errorf("POST %s = %d %s, want 403", tc.path, status, raw)
		}
	}
	if status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/deploys", editorTok, nil); status != fiber.StatusAccepted {
		t.Errorf("editor deploy = %d %s, want 202", status, raw)
	}
	var deployJobs int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM river_job WHERE kind = 'static_deploy'`).Scan(&deployJobs); err != nil {
		t.Fatalf("count deploy jobs: %v", err)
	}
	if deployJobs != 2 {
		t.Fatalf("deploy jobs after an address purge and a manual deploy = %d, want separate purge and deploy jobs", deployJobs)
	}
	if status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/deploys", editorTok, nil); status != fiber.StatusAccepted {
		t.Errorf("second editor deploy = %d %s, want 202", status, raw)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM river_job WHERE kind = 'static_deploy'`).Scan(&deployJobs); err != nil {
		t.Fatalf("recount deploy jobs: %v", err)
	}
	if deployJobs != 2 {
		t.Fatalf("deploy jobs after a repeated manual deploy = %d, want the full deploys to deduplicate", deployJobs)
	}

	// The purges above, the refused ones too, used 6 of the editor's 10 a minute.
	for range 4 {
		if status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/cache/purge", editorTok, map[string]any{"paths": []string{"/"}}); status != fiber.StatusAccepted {
			t.Fatalf("purge within the limit = %d %s, want 202", status, raw)
		}
	}
	status, raw, header := apiRequestHeader(t, app, http.MethodPost, "/api/v1/admin/cache/purge", editorTok, map[string]any{"paths": []string{"/"}}, nil)
	if status != fiber.StatusTooManyRequests || header.Get(fiber.HeaderRetryAfter) == "" {
		t.Fatalf("11th purge = %d %s Retry-After=%q, want 429 with Retry-After", status, raw, header.Get(fiber.HeaderRetryAfter))
	}
}

func TestDeployRunAccessAndEditorLimit(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()

	jobs, err := river.NewClient[pgx.Tx](riverpgxv5.New(pool), &river.Config{})
	if err != nil {
		t.Fatalf("river client: %v", err)
	}
	notifier := deploy.NewNotifier(jobs, deploy.Settings{Debounce: 5 * time.Second})
	authStore := auth.NewStore(pool)
	app := New(Deps{Pool: pool, Auth: authStore, Settings: settings.NewStore(pool, notifier), Deploys: notifier})
	token := func(role auth.Role, scopes []string) string {
		t.Helper()
		u, err := authStore.CreateUser(ctx, uuid.NewString()+"@example.test", string(role), role)
		if err != nil {
			t.Fatalf("create %s: %v", role, err)
		}
		tok, _, err := authStore.IssueToken(ctx, u.ID, auth.Credential{}, auth.NewToken{Name: "test", Scopes: scopes})
		if err != nil {
			t.Fatalf("create token: %v", err)
		}
		return tok
	}

	// A token scoped to deploys:manage before deploys:run existed still deploys.
	manageTok := token(auth.RoleAdministrator, []string{string(auth.CapDeploysManage)})
	for range 11 {
		if status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/deploys", manageTok, nil); status != fiber.StatusAccepted {
			t.Fatalf("deploys:manage token deploy = %d %s, want 202 (administrators are not limited)", status, raw)
		}
	}

	editorTok := token(auth.RoleEditor, nil)
	for range 10 {
		if status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/deploys", editorTok, nil); status != fiber.StatusAccepted {
			t.Fatalf("editor deploy within the limit = %d %s, want 202", status, raw)
		}
	}
	status, raw, header := apiRequestHeader(t, app, http.MethodPost, "/api/v1/admin/deploys", editorTok, nil, nil)
	if status != fiber.StatusTooManyRequests || header.Get(fiber.HeaderRetryAfter) == "" {
		t.Fatalf("11th editor deploy = %d %s Retry-After=%q, want 429 with Retry-After", status, raw, header.Get(fiber.HeaderRetryAfter))
	}
}
