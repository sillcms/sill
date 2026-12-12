package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/deploy"
	"gocms/api/internal/menus"
	"gocms/api/internal/settings"
	"gocms/api/internal/testdb"
)

func TestDeployHistoryAPI(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()

	jobs, err := river.NewClient[pgx.Tx](riverpgxv5.New(pool), &river.Config{})
	if err != nil {
		t.Fatalf("river client: %v", err)
	}
	notifier := deploy.NewNotifier(jobs, deploy.Settings{Debounce: time.Second})
	authStore := auth.NewStore(pool)
	entries := content.NewStore(pool, notifier)
	app := New(Deps{Pool: pool, Auth: authStore, Settings: settings.NewStore(pool, notifier), Deploys: notifier,
		Menus: menus.NewStore(pool, notifier)})

	user := func(name string, role auth.Role) (auth.User, string) {
		t.Helper()
		u, err := authStore.CreateUser(ctx, uuid.NewString()+"@example.test", name, role)
		if err != nil {
			t.Fatalf("create %s: %v", role, err)
		}
		tok, _, err := authStore.CreateToken(ctx, u.ID, "test", nil)
		if err != nil {
			t.Fatalf("create token: %v", err)
		}
		return u, tok
	}
	admin, adminTok := user("Alice Admin", auth.RoleAdministrator)
	editor, editorTok := user("Ed Editor", auth.RoleEditor)

	// The build script writes two pages, or fails on the second when the flag
	// file exists, printing Astro-style progress and an error that quotes a
	// file-system path and the API URL from its environment.
	webDir, outputDir := t.TempDir(), t.TempDir()
	failFlag := filepath.Join(webDir, "fail")
	script := filepath.Join(webDir, "build.sh")
	body := fmt.Sprintf(`#!/bin/sh
echo "12:00:00 ▶ src/pages/[...slug].astro"
echo "12:00:00   ├─ /hello/index.html (+3ms)"
if [ -e %q ]; then
  echo "12:00:00   └─ /broken/index.html"
  echo "12:00:01 [ERROR] [build] Cannot read properties of undefined (reading 'title') in $PWD/src/pages/[...slug].astro calling $CMS_API_URL"
  echo "  Stack trace:"
  echo "    at render ($PWD/node_modules/astro/dist/render.js:1:1)"
  exit 1
fi
mkdir -p "$ASTRO_OUT_DIR/hello"
echo ok > "$ASTRO_OUT_DIR/index.html"
echo ok > "$ASTRO_OUT_DIR/hello/index.html"
`, failFlag)
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatalf("write build script: %v", err)
	}
	const apiURL = "http://cms-api.internal.test:8795"
	worker := deploy.NewWorker(pool, deploy.Settings{Debounce: time.Second}, &deploy.StaticPublisher{
		Pool: pool, OutputDir: outputDir, WebDir: webDir, BuildCmd: "sh " + script, Timeout: 10 * time.Second, APIURL: apiURL,
	})
	work := func(reason string) error {
		t.Helper()
		return worker.Work(ctx, &river.Job[deploy.StaticDeployArgs]{Args: deploy.StaticDeployArgs{Reason: reason}})
	}
	list := func(t *testing.T, tok, query string) []deploy.Deploy {
		t.Helper()
		status, raw := apiRequest(t, app, http.MethodGet, "/api/v1/admin/deploys"+query, tok, nil)
		if status != http.StatusOK {
			t.Fatalf("GET /deploys%s = %d %s", query, status, raw)
		}
		var out struct{ Data []deploy.Deploy }
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("decode deploys: %v", err)
		}
		return out.Data
	}
	name := func(d deploy.Deploy) string {
		if d.ActorName == nil {
			return ""
		}
		return *d.ActorName
	}

	// Check 1: an editor's publish.
	entry, err := entries.Create(ctx, content.Input{Type: "post", Slug: "hello", Lang: "en", Title: "Hello"}, &editor)
	if err != nil {
		t.Fatalf("create entry: %v", err)
	}
	if _, err := entries.SetStatusAs(ctx, entry.ID, "published", nil, &editor); err != nil {
		t.Fatalf("publish entry: %v", err)
	}
	if err := work("content_changed"); err != nil {
		t.Fatalf("publish run: %v", err)
	}
	got := list(t, adminTok, "")[0]
	if got.Kind != deploy.KindPublish || name(got) != "Ed Editor" || !strings.Contains(got.Summary, "Hello") ||
		got.Status != "succeeded" || got.DurationMS == nil || got.PagesTotal == nil || *got.PagesTotal != 2 {
		t.Fatalf("publish row = %+v, want succeeded publish by Ed Editor naming Hello with 2 pages", got)
	}

	// Check 2: an administrator's republish.
	if status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/deploys", adminTok, nil); status != http.StatusAccepted {
		t.Fatalf("POST /deploys = %d %s", status, raw)
	}
	if err := work("manual"); err != nil {
		t.Fatalf("republish run: %v", err)
	}
	republish := list(t, adminTok, "")[0]
	if republish.Kind != deploy.KindRepublish || republish.ActorID == nil || *republish.ActorID != admin.ID {
		t.Fatalf("republish row = %+v, want republish by the administrator", republish)
	}

	// Check 3: a failed build records the page it reached and a safe reason.
	if err := os.WriteFile(failFlag, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := entries.SetStatusAs(ctx, entry.ID, "published", nil, &editor); err != nil {
		t.Fatalf("republish entry: %v", err)
	}
	if err := work("content_changed"); err == nil {
		t.Fatal("failing build returned no error")
	}
	failedID := list(t, adminTok, "")[0].ID
	status, raw := apiRequest(t, app, http.MethodGet, fmt.Sprintf("/api/v1/admin/deploys/%d", failedID), adminTok, nil)
	if status != http.StatusOK {
		t.Fatalf("GET /deploys/:id = %d %s", status, raw)
	}
	var one struct{ Data deploy.Deploy }
	if err := json.Unmarshal(raw, &one); err != nil {
		t.Fatal(err)
	}
	failed := one.Data
	reason := failed.FailureReason
	if failed.Status != "failed" || failed.FailedPage != "/broken/index.html" || !strings.Contains(reason, "Cannot read properties") {
		t.Fatalf("failed row = %+v, want failed at /broken/index.html with the error message", failed)
	}
	for _, leak := range []string{"\n", webDir, apiURL, "cms-api.internal.test", "node_modules", "Stack trace"} {
		if strings.Contains(reason, leak) {
			t.Fatalf("failure_reason %q contains %q", reason, leak)
		}
	}
	// The raw build output stays in the server log, never in the API.
	if strings.Contains(string(raw), `"detail"`) {
		t.Fatalf("GET /deploys/:id returned detail: %s", raw)
	}
	if failed.PagesDone == nil || *failed.PagesDone != 1 {
		t.Fatalf("failed pages_done = %v, want 1", failed.PagesDone)
	}

	// Check 4: the live site is the republish, with the failure after it.
	status, raw = apiRequest(t, app, http.MethodGet, "/api/v1/admin/deploys/live", adminTok, nil)
	if status != http.StatusOK {
		t.Fatalf("GET /deploys/live = %d %s", status, raw)
	}
	var live struct{ Data deploy.LiveSite }
	if err := json.Unmarshal(raw, &live); err != nil {
		t.Fatal(err)
	}
	if live.Data.Live == nil || live.Data.Live.ID != republish.ID || live.Data.LatestFailed == nil || live.Data.LatestFailed.ID != failedID {
		t.Fatalf("live = %s, want live %d and latest_failed %d", raw, republish.ID, failedID)
	}

	// Check 5: running the failed publish again.
	if err := os.Remove(failFlag); err != nil {
		t.Fatal(err)
	}
	if status, raw := apiRequest(t, app, http.MethodPost, fmt.Sprintf("/api/v1/admin/deploys/%d/retry", failedID), adminTok, nil); status != http.StatusAccepted {
		t.Fatalf("POST /deploys/:id/retry = %d %s", status, raw)
	}
	if err := work("manual"); err != nil {
		t.Fatalf("retry run: %v", err)
	}
	retried := list(t, adminTok, "")[0]
	if retried.ID <= failedID || retried.Kind != deploy.KindPublish || retried.Status != "succeeded" ||
		retried.ActorID == nil || *retried.ActorID != admin.ID {
		t.Fatalf("retry row = %+v, want a new succeeded publish by the administrator", retried)
	}
	// The failed run's own change was put back, so the retry folds it in.
	if want := fmt.Sprintf("Retried run %d (%s) and 1 more change", failedID, failed.Summary); retried.Summary != want {
		t.Fatalf("retry summary = %q, want %q", retried.Summary, want)
	}

	// Check 6: paging clamps limit to 100.
	if _, err := pool.Exec(ctx, `INSERT INTO deploys (status, finished_at) SELECT 'succeeded', now() FROM generate_series(1, 105)`); err != nil {
		t.Fatal(err)
	}
	if n := len(list(t, adminTok, "?limit=500")); n != 100 {
		t.Fatalf("limit=500 returned %d rows, want 100", n)
	}
	if rest := list(t, adminTok, "?limit=100&offset=100"); len(rest) != 4+105-100 || rest[len(rest)-1].Kind != deploy.KindPublish {
		t.Fatalf("offset=100 returned %d rows, want %d", len(rest), 4+105-100)
	}

	// Checks 7 and 8: editors are refused everywhere; an unknown id is 404.
	for _, r := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/admin/deploys"},
		{http.MethodPost, "/api/v1/admin/deploys"},
		{http.MethodGet, "/api/v1/admin/deploys/live"},
		{http.MethodGet, fmt.Sprintf("/api/v1/admin/deploys/%d", failedID)},
		{http.MethodPost, fmt.Sprintf("/api/v1/admin/deploys/%d/retry", failedID)},
	} {
		if status, raw := apiRequest(t, app, r.method, r.path, editorTok, nil); status != http.StatusForbidden {
			t.Fatalf("editor %s %s = %d %s, want 403", r.method, r.path, status, raw)
		}
	}
	if status, raw := apiRequest(t, app, http.MethodGet, "/api/v1/admin/deploys/999999999", adminTok, nil); status != http.StatusNotFound {
		t.Fatalf("unknown deploy = %d %s, want 404", status, raw)
	}

	// A write outside the entries, here a menu, names its editor and what changed.
	location := "deploys" + strings.ReplaceAll(uuid.NewString(), "-", "")[:8]
	if status, raw := apiRequest(t, app, http.MethodPut, "/api/v1/admin/menus/"+location+"/en", editorTok,
		map[string]any{"name": "Header", "items": []any{}}); status != http.StatusOK {
		t.Fatalf("PUT menu = %d %s", status, raw)
	}
	if err := work("content_changed"); err != nil {
		t.Fatalf("menu run: %v", err)
	}
	if menuRun := list(t, adminTok, "")[0]; menuRun.Kind != deploy.KindPublish || name(menuRun) != "Ed Editor" || menuRun.Summary != "Saved a menu" {
		t.Fatalf("menu row = %+v, want a publish by Ed Editor saying \"Saved a menu\"", menuRun)
	}

	// A run still running cannot be retried.
	var runningID int64
	if err := pool.QueryRow(ctx, `INSERT INTO deploys (status, kind) VALUES ('running', 'publish') RETURNING id`).Scan(&runningID); err != nil {
		t.Fatal(err)
	}
	if status, raw := apiRequest(t, app, http.MethodPost, fmt.Sprintf("/api/v1/admin/deploys/%d/retry", runningID), adminTok, nil); status != http.StatusConflict {
		t.Fatalf("retry running = %d %s, want 409", status, raw)
	}
	if _, err := pool.Exec(ctx, `UPDATE deploys SET status = 'failed', finished_at = now() WHERE id = $1`, runningID); err != nil {
		t.Fatal(err)
	}

	// Retrying a cache clear clears the cache, so it needs settings:manage too.
	var clearID int64
	if err := pool.QueryRow(ctx, `INSERT INTO deploys (status, kind, summary, finished_at)
		VALUES ('failed', 'cache_clear', 'Cleared the page cache', now()) RETURNING id`).Scan(&clearID); err != nil {
		t.Fatal(err)
	}
	deploysOnlyTok, _, err := authStore.IssueToken(ctx, admin.ID, auth.Credential{}, auth.NewToken{
		Name:   "deploys-only",
		Scopes: []string{string(auth.CapDeploysManage)},
	})
	if err != nil {
		t.Fatalf("issue scoped token: %v", err)
	}
	retryClear := fmt.Sprintf("/api/v1/admin/deploys/%d/retry", clearID)
	if status, raw := apiRequest(t, app, http.MethodPost, retryClear, deploysOnlyTok, nil); status != http.StatusForbidden {
		t.Fatalf("deploys-only token retrying a cache clear = %d %s, want 403", status, raw)
	}
	if status, raw := apiRequest(t, app, http.MethodPost, retryClear, adminTok, nil); status != http.StatusAccepted {
		t.Fatalf("administrator retrying a cache clear = %d %s, want 202", status, raw)
	}
	if err := work("content_changed"); err != nil {
		t.Fatalf("cache clear run: %v", err)
	}
	clearRun := list(t, adminTok, "")[0]
	if want := fmt.Sprintf("Retried run %d (Cleared the page cache)", clearID); clearRun.Kind != deploy.KindCacheClear ||
		clearRun.Summary != want || clearRun.ActorID == nil || *clearRun.ActorID != admin.ID {
		t.Fatalf("cache clear retry row = %+v, want a cache_clear by the administrator saying %q", clearRun, want)
	}
}
