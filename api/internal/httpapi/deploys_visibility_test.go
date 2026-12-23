package httpapi

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/riverqueue/river"

	"gocms/api/internal/auth"
	"gocms/api/internal/deploy"
)

func TestDeployHistoryNamesOnlyWhatTheCallerMaySee(t *testing.T) {
	app, pool, authStore := newDeployRetryApp(t)
	_, admin := deployRetryToken(t, authStore, auth.RoleAdministrator, nil)
	_, editor := deployRetryToken(t, authStore, auth.RoleEditor, nil)
	_, runOnly := deployRetryToken(t, authStore, auth.RoleEditor, []string{string(auth.CapDeploysRun)})
	_, manageOnly := deployRetryToken(t, authStore, auth.RoleAdministrator, []string{string(auth.CapDeploysManage)})
	_, noDeploys := deployRetryToken(t, authStore, auth.RoleEditor, []string{string(auth.CapEntriesEditAny)})
	_, author := deployRetryToken(t, authStore, auth.RoleAuthor, nil)

	if _, err := pool.Exec(t.Context(), `INSERT INTO deploys (status, kind, summary, failed_page, hook_name, finished_at) VALUES
		('succeeded', 'publish', 'Published ''Secret plan''', '', '', now()),
		('succeeded', 'hook', 'Ran the internal-build deploy hook', '', 'internal-build', now()),
		('succeeded', 'hook', 'Published ''Secret plan''', '', 'internal-build', now()),
		('failed', 'publish', 'Updated ''Secret plan''', '/secret-plan/index.html', '', now())`); err != nil {
		t.Fatalf("insert runs: %v", err)
	}
	var failedID int64
	if err := pool.QueryRow(t.Context(), `SELECT max(id) FROM deploys`).Scan(&failedID); err != nil {
		t.Fatal(err)
	}
	paths := []string{"/api/v1/admin/deploys", "/api/v1/admin/deploys/live", "/api/v1/admin/deploys/" + strconv.FormatInt(failedID, 10)}
	for _, tc := range []struct {
		name          string
		token         string
		status        int
		entries, hook bool
	}{
		{"administrator", admin, fiber.StatusOK, true, true},
		{"editor", editor, fiber.StatusOK, true, false},
		{"editor token with deploys:run only", runOnly, fiber.StatusOK, false, false},
		{"administrator token with deploys:manage only", manageOnly, fiber.StatusOK, false, true},
		{"editor token without deploys:run", noDeploys, fiber.StatusForbidden, false, false},
		{"author", author, fiber.StatusForbidden, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, path := range paths {
				status, raw := apiRequest(t, app, http.MethodGet, path, tc.token, nil)
				if status != tc.status {
					t.Fatalf("GET %s = %d %s, want %d", path, status, raw, tc.status)
				}
				if got := strings.Contains(strings.ToLower(string(raw)), "secret"); got != tc.entries {
					t.Errorf("GET %s names the entry = %v, want %v: %s", path, got, tc.entries, raw)
				}
				if path == paths[0] {
					if got := strings.Contains(string(raw), "internal-build"); got != tc.hook {
						t.Errorf("GET %s names the hook = %v, want %v: %s", path, got, tc.hook, raw)
					}
				}
			}
		})
	}

	_, raw := apiRequest(t, app, http.MethodGet, paths[0], manageOnly, nil)
	runs := decodeData[[]deploy.Run](t, raw)
	if len(runs) != 4 {
		t.Fatalf("manage-only history = %+v, want the four inserted runs", runs)
	}
	for _, r := range runs {
		if r.Summary != "" || r.FailedPage != "" {
			t.Errorf("manage-only run = %+v, want summary and failed page empty", r)
		}
		if r.Kind == deploy.KindHook && r.HookName != "internal-build" {
			t.Errorf("manage-only hook run = %+v, want its hook name", r)
		}
	}
}

func TestAddressClearIsItsOwnCachePurgeRow(t *testing.T) {
	app, pool, authStore := newDeployRetryApp(t)
	editorID, editor := deployRetryToken(t, authStore, auth.RoleEditor, nil)
	_, admin := deployRetryToken(t, authStore, auth.RoleAdministrator, nil)

	purge := func(token string, paths ...string) {
		t.Helper()
		if status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/cache/purge", token, map[string]any{"paths": paths}); status != fiber.StatusAccepted {
			t.Fatalf("purge = %d %s, want 202", status, raw)
		}
	}
	// Both clears wait in the batch that also publishes an entry.
	purge(editor, "/about")
	purge(admin, "/a", "/b")
	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := deploy.RecordPublicChangeTx(t.Context(), tx, []string{"entry:x"}, deploy.Change{Kind: deploy.KindPublish, Summary: "Published 'Hello'"}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	var published []string
	worker := deploy.NewWorker(pool, deploy.Settings{Debounce: time.Millisecond}, deploy.PublisherFunc(func(_ context.Context, e deploy.PublishEvent) error {
		published = e.Tags
		return nil
	}))
	if err := worker.Work(t.Context(), &river.Job[deploy.StaticDeployArgs]{Args: deploy.StaticDeployArgs{Reason: "content_changed"}}); err != nil {
		t.Fatalf("deploy worker: %v", err)
	}
	if got := strings.Join(published, " "); got != "entry:x path:/a path:/about path:/b" {
		t.Fatalf("published tags = %q, want the entry and every cleared address", got)
	}

	_, raw := apiRequest(t, app, http.MethodGet, "/api/v1/admin/deploys", editor, nil)
	runs := decodeData[[]deploy.Run](t, raw)
	if len(runs) != 3 {
		t.Fatalf("history = %+v, want two address clears and the publish", runs)
	}
	if r := runs[2]; r.Kind != deploy.KindCachePurge || r.Status != "succeeded" || r.Summary != "Purged the address /about" || r.Actor == nil || r.Actor.ID != editorID {
		t.Errorf("first clear = %+v, want a cache_purge of /about credited to the editor", r)
	}
	if r := runs[1]; r.Kind != deploy.KindCachePurge || r.Summary != "Purged 2 addresses: /a, /b" {
		t.Errorf("second clear = %+v, want a cache_purge listing both addresses", r)
	}
	if r := runs[0]; r.Kind != deploy.KindPublish || r.Summary != "Published 'Hello'" {
		t.Errorf("publish = %+v, want only the entry's own change", r)
	}
}

func TestFailedAddressClearListsTheFailure(t *testing.T) {
	app, pool, authStore := newDeployRetryApp(t)
	_, editor := deployRetryToken(t, authStore, auth.RoleEditor, nil)
	if status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/cache/purge", editor, map[string]any{"paths": []string{"/about"}}); status != fiber.StatusAccepted {
		t.Fatalf("purge = %d %s, want 202", status, raw)
	}
	worker := deploy.NewWorker(pool, deploy.Settings{Debounce: time.Millisecond}, deploy.PublisherFunc(func(context.Context, deploy.PublishEvent) error {
		return context.DeadlineExceeded
	}))
	if err := worker.Work(t.Context(), &river.Job[deploy.StaticDeployArgs]{Args: deploy.StaticDeployArgs{Reason: "content_changed", AddressPurge: true}}); err == nil {
		t.Fatal("Work succeeded, want the purge failure")
	}
	_, raw := apiRequest(t, app, http.MethodGet, "/api/v1/admin/deploys", editor, nil)
	runs := decodeData[[]deploy.Run](t, raw)
	if len(runs) != 2 || runs[0].Status != "failed" || runs[0].Kind != deploy.KindCachePurge || runs[0].Summary != "Purged single addresses" {
		t.Fatalf("history = %+v, want the failed purge above the clear", runs)
	}
}
