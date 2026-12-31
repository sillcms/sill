package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/deploy"
	"gocms/api/internal/settings"
	"gocms/api/internal/testdb"
)

func TestPublishEntryRecordsActorAndSummary(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	jobs, err := river.NewClient[pgx.Tx](riverpgxv5.New(pool), &river.Config{})
	if err != nil {
		t.Fatalf("river client: %v", err)
	}
	notifier := deploy.NewNotifier(jobs, deploy.Settings{Debounce: 5 * time.Second})
	authStore := auth.NewStore(pool)
	app := New(Deps{Pool: pool, Store: content.NewStore(pool, notifier), Auth: authStore, Deploys: notifier})
	editor, err := authStore.CreateUser(ctx, uuid.NewString()+"@example.test", "Ed Editor", auth.RoleEditor)
	if err != nil {
		t.Fatalf("create editor: %v", err)
	}
	editorTok, _, err := authStore.CreateToken(ctx, editor.ID, "test", nil)
	if err != nil {
		t.Fatalf("create editor token: %v", err)
	}
	admin, err := authStore.CreateUser(ctx, uuid.NewString()+"@example.test", "Alice Admin", auth.RoleAdministrator)
	if err != nil {
		t.Fatalf("create administrator: %v", err)
	}
	adminTok, _, err := authStore.CreateToken(ctx, admin.ID, "test", nil)
	if err != nil {
		t.Fatalf("create administrator token: %v", err)
	}

	status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries", editorTok, map[string]any{
		"type": "post", "slug": "hello", "lang": "en", "title": "Hello", "body": []any{},
	})
	if status != fiber.StatusCreated {
		t.Fatalf("POST /entries = %d %s, want 201", status, raw)
	}
	entry := decodeData[content.Entry](t, raw)
	status, raw = apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries/"+entry.ID.String()+"/status", editorTok, map[string]any{"status": "published"})
	if status != fiber.StatusOK {
		t.Fatalf("POST /entries/%s/status = %d %s, want 200", entry.ID, status, raw)
	}

	worker := deploy.NewWorker(pool, deploy.Settings{Debounce: time.Millisecond}, deploy.PublisherFunc(func(context.Context, deploy.PublishEvent) error { return nil }))
	if err := worker.Work(ctx, &river.Job[deploy.StaticDeployArgs]{Args: deploy.StaticDeployArgs{Reason: "content_changed"}}); err != nil {
		t.Fatalf("deploy worker: %v", err)
	}
	status, raw = apiRequest(t, app, http.MethodGet, "/api/v1/admin/deploys", adminTok, nil)
	if status != fiber.StatusOK {
		t.Fatalf("GET /deploys = %d %s, want 200", status, raw)
	}
	runs := decodeData[[]deploy.Run](t, raw)
	if len(runs) != 1 || runs[0].Actor == nil || runs[0].Actor.Name != "Ed Editor" || runs[0].Summary != "Published 'Hello'" {
		t.Fatalf("deploy runs = %+v, want Ed Editor's Published 'Hello' run", runs)
	}
	if strings.Contains(string(raw), entry.ID.String()) {
		t.Fatalf("GET /deploys names the run's entries: %s", raw)
	}

	contributor, err := authStore.CreateUser(ctx, uuid.NewString()+"@example.test", "Cora Contributor", auth.RoleContributor)
	if err != nil {
		t.Fatalf("create contributor: %v", err)
	}
	contributorTok, _, err := authStore.CreateToken(ctx, contributor.ID, "test", nil)
	if err != nil {
		t.Fatalf("create contributor token: %v", err)
	}
	scopedTok, _, err := authStore.IssueToken(ctx, admin.ID, auth.Credential{}, auth.NewToken{Name: "scoped", Scopes: []string{string(auth.CapDeploysRun)}})
	if err != nil {
		t.Fatalf("issue scoped token: %v", err)
	}
	before, after := "2000-01-01T00:00:00Z", "2100-01-01T00:00:00Z"
	for _, tc := range []struct {
		name, tok, query string
		status, runs     int
	}{
		{"the entry's run", editorTok, "entry=" + entry.ID.String() + "&since=" + before, fiber.StatusOK, 1},
		{"runs started later only", editorTok, "entry=" + entry.ID.String() + "&since=" + after, fiber.StatusOK, 0},
		{"unknown entry", editorTok, "entry=" + uuid.NewString() + "&since=" + before, fiber.StatusNotFound, 0},
		{"no since", editorTok, "entry=" + entry.ID.String(), fiber.StatusBadRequest, 0},
		{"no entry", editorTok, "since=" + before, fiber.StatusBadRequest, 0},
		{"not an id", editorTok, "entry=hello&since=" + before, fiber.StatusBadRequest, 0},
		{"without entries:read", scopedTok, "entry=" + entry.ID.String() + "&since=" + before, fiber.StatusForbidden, 0},
		{"without a deploy capability", contributorTok, "entry=" + entry.ID.String() + "&since=" + before, fiber.StatusForbidden, 0},
	} {
		status, raw := apiRequest(t, app, http.MethodGet, "/api/v1/admin/deploys?"+tc.query, tc.tok, nil)
		if status != tc.status {
			t.Fatalf("%s: GET /deploys = %d %s, want %d", tc.name, status, raw, tc.status)
		}
		if status == fiber.StatusOK {
			if got := decodeData[[]deploy.Run](t, raw); len(got) != tc.runs {
				t.Fatalf("%s: runs = %+v, want %d", tc.name, got, tc.runs)
			}
		}
	}

	role, err := authStore.CreateRole(ctx, &admin, auth.RoleInput{Label: "Publisher " + uuid.NewString()[:8], Capabilities: []auth.Capability{auth.CapDeploysRun}}, "")
	if err != nil {
		t.Fatalf("create role: %v", err)
	}
	publisher, err := authStore.CreateUser(ctx, uuid.NewString()+"@example.test", "Pia Publisher", role.Key)
	if err != nil {
		t.Fatalf("create publisher: %v", err)
	}
	publisherTok, _, err := authStore.CreateToken(ctx, publisher.ID, "test", nil)
	if err != nil {
		t.Fatalf("create publisher token: %v", err)
	}
	if status, raw := apiRequest(t, app, http.MethodGet, "/api/v1/admin/deploys", publisherTok, nil); status != fiber.StatusOK {
		t.Fatalf("GET /deploys as publisher = %d %s, want 200", status, raw)
	}
	if status, raw := apiRequest(t, app, http.MethodGet, "/api/v1/admin/deploys?entry="+entry.ID.String()+"&since="+before, publisherTok, nil); status != fiber.StatusForbidden {
		t.Fatalf("GET /deploys for someone else's entry = %d %s, want 403", status, raw)
	}
}

func TestManualDeployRecordsActorAndSummary(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	jobs, err := river.NewClient[pgx.Tx](riverpgxv5.New(pool), &river.Config{})
	if err != nil {
		t.Fatalf("river client: %v", err)
	}
	notifier := deploy.NewNotifier(jobs, deploy.Settings{Debounce: 5 * time.Second})
	authStore := auth.NewStore(pool)
	app := New(Deps{Pool: pool, Auth: authStore, Deploys: notifier})
	admin, err := authStore.CreateUser(ctx, uuid.NewString()+"@example.test", "Alice Admin", auth.RoleAdministrator)
	if err != nil {
		t.Fatalf("create administrator: %v", err)
	}
	adminTok, _, err := authStore.CreateToken(ctx, admin.ID, "test", nil)
	if err != nil {
		t.Fatalf("create administrator token: %v", err)
	}

	status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/deploys", adminTok, nil)
	if status != fiber.StatusAccepted {
		t.Fatalf("POST /deploys = %d %s, want 202", status, raw)
	}
	var pendingActor *uuid.UUID
	var pendingKind, pendingSummary string
	if err := pool.QueryRow(ctx, `SELECT kind, actor_id, summary FROM pending_publish_changes`).Scan(&pendingKind, &pendingActor, &pendingSummary); err != nil {
		t.Fatalf("read pending republish: %v", err)
	}
	if pendingKind != deploy.KindRepublish || pendingActor == nil || *pendingActor != admin.ID || pendingSummary != "Republished the site" {
		t.Fatalf("pending republish = (%q, %v, %q), want Alice Admin's republish", pendingKind, pendingActor, pendingSummary)
	}

	worker := deploy.NewWorker(pool, deploy.Settings{Debounce: time.Millisecond}, deploy.PublisherFunc(func(context.Context, deploy.PublishEvent) error { return nil }))
	if err := worker.Work(ctx, &river.Job[deploy.StaticDeployArgs]{Args: deploy.StaticDeployArgs{Reason: "manual"}}); err != nil {
		t.Fatalf("deploy worker: %v", err)
	}
	runs, err := deploy.ListRuns(ctx, pool, 10, 0)
	if err != nil {
		t.Fatalf("list runs: %v", err)
	}
	if len(runs) != 1 || runs[0].Kind != deploy.KindRepublish || runs[0].Summary != "Republished the site" ||
		runs[0].Actor == nil || runs[0].Actor.Name != "Alice Admin" {
		t.Fatalf("runs = %+v, want Alice Admin's republish", runs)
	}

	// Deleting the user leaves the row readable and its actor null.
	other, err := authStore.CreateUser(ctx, uuid.NewString()+"@example.test", "Other Admin", auth.RoleAdministrator)
	if err != nil {
		t.Fatalf("create other administrator: %v", err)
	}
	otherTok, _, err := authStore.CreateToken(ctx, other.ID, "test", nil)
	if err != nil {
		t.Fatalf("create other administrator token: %v", err)
	}
	status, raw = apiRequest(t, app, http.MethodDelete, "/api/v1/admin/users/"+admin.ID.String(), otherTok, nil)
	if status != fiber.StatusNoContent && status != fiber.StatusOK {
		t.Fatalf("DELETE /users/%s = %d %s, want success", admin.ID, status, raw)
	}
	status, raw = apiRequest(t, app, http.MethodGet, "/api/v1/admin/deploys", otherTok, nil)
	if status != fiber.StatusOK {
		t.Fatalf("GET /deploys after user delete = %d %s, want 200", status, raw)
	}
	runs = decodeData[[]deploy.Run](t, raw)
	if len(runs) != 1 || runs[0].Actor != nil {
		t.Fatalf("runs after user delete = %+v, want actor null", runs)
	}
}

func TestDeployHistoryAPI(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	authStore := auth.NewStore(pool)
	app := New(Deps{Pool: pool, Auth: authStore})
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
	adminTok, authorTok := token(auth.RoleAdministrator), token(auth.RoleAuthor)

	// A row written the way the worker wrote them before kinds existed.
	var legacyID int64
	if err := pool.QueryRow(ctx, `INSERT INTO deploys (status, detail, started_at, finished_at)
		VALUES ('succeeded', '', now() - interval '3 hours', now() - interval '3 hours') RETURNING id`).Scan(&legacyID); err != nil {
		t.Fatalf("insert legacy row: %v", err)
	}
	var liveID, failedID int64
	if err := pool.QueryRow(ctx, `INSERT INTO deploys (status, kind, started_at, finished_at, pages_total, pages_done)
		VALUES ('succeeded', 'publish', now() - interval '2 hours', now() - interval '2 hours' + interval '1500 milliseconds', 12, 12)
		RETURNING id`).Scan(&liveID); err != nil {
		t.Fatalf("insert publish: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO deploys (status, kind, finished_at) VALUES ('succeeded', 'cache_clear', now())`); err != nil {
		t.Fatalf("insert cache clear: %v", err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO deploys (status, kind, detail, finished_at, pages_done, failed_page, failure_reason)
		VALUES ('failed', 'republish', 'static build failed: /srv/web/src/x.astro CMS_API_URL=http://10.0.0.5:8795', now(), 3, '/broken/', $1)
		RETURNING id`, deploy.ReasonBuildFailed).Scan(&failedID); err != nil {
		t.Fatalf("insert failed run: %v", err)
	}

	status, raw := apiRequest(t, app, http.MethodGet, "/api/v1/admin/deploys", adminTok, nil)
	if status != fiber.StatusOK {
		t.Fatalf("GET /deploys = %d %s", status, raw)
	}
	if bytes.Contains(raw, []byte(`"detail"`)) || bytes.Contains(raw, []byte("/srv/")) || bytes.Contains(raw, []byte("10.0.0.5")) {
		t.Fatalf("GET /deploys leaks the detail column: %s", raw)
	}
	runs := decodeData[[]deploy.Run](t, raw)
	if len(runs) != 4 || runs[0].ID != failedID || runs[3].ID != legacyID {
		t.Fatalf("runs = %+v, want 4 newest first", runs)
	}
	if runs[3].Kind != deploy.KindUnknown {
		t.Fatalf("legacy row kind = %q, want unknown", runs[3].Kind)
	}
	failed := runs[0]
	if failed.Status != "failed" || failed.FailedPage != "/broken/" || failed.FailureReason != deploy.ReasonBuildFailed ||
		failed.PagesDone == nil || *failed.PagesDone != 3 || failed.PagesTotal != nil {
		t.Fatalf("failed run = %+v", failed)
	}
	if live := runs[2]; live.DurationMS == nil || *live.DurationMS != 1500 || live.PagesTotal == nil || *live.PagesTotal != 12 {
		t.Fatalf("publish run = %+v, want duration 1500 ms and 12 pages", live)
	}

	for _, tc := range []struct {
		query string
		ids   []int64
	}{
		{"?limit=2&offset=2", []int64{liveID, legacyID}},
		{"?limit=500", []int64{failedID, failedID - 1, liveID, legacyID}},
	} {
		status, raw := apiRequest(t, app, http.MethodGet, "/api/v1/admin/deploys"+tc.query, adminTok, nil)
		if status != fiber.StatusOK {
			t.Fatalf("GET /deploys%s = %d %s", tc.query, status, raw)
		}
		got := decodeData[[]deploy.Run](t, raw)
		ids := make([]int64, len(got))
		for i, r := range got {
			ids[i] = r.ID
		}
		if fmt.Sprint(ids) != fmt.Sprint(tc.ids) {
			t.Fatalf("GET /deploys%s ids = %v, want %v", tc.query, ids, tc.ids)
		}
	}
	if status, raw := apiRequest(t, app, http.MethodGet, "/api/v1/admin/deploys?offset=-1", adminTok, nil); status != fiber.StatusBadRequest {
		t.Fatalf("offset=-1 = %d %s, want 400", status, raw)
	}

	status, raw = apiRequest(t, app, http.MethodGet, fmt.Sprintf("/api/v1/admin/deploys/%d", failedID), adminTok, nil)
	if status != fiber.StatusOK || bytes.Contains(raw, []byte(`"detail"`)) {
		t.Fatalf("GET /deploys/%d = %d %s", failedID, status, raw)
	}
	if one := decodeData[deploy.Run](t, raw); one.ID != failedID || one.Kind != deploy.KindRepublish {
		t.Fatalf("one run = %+v", one)
	}
	for _, path := range []string{"/api/v1/admin/deploys/999999", "/api/v1/admin/deploys/abc"} {
		if status, raw := apiRequest(t, app, http.MethodGet, path, adminTok, nil); status != fiber.StatusNotFound {
			t.Fatalf("GET %s = %d %s, want 404", path, status, raw)
		}
	}

	status, raw = apiRequest(t, app, http.MethodGet, "/api/v1/admin/deploys/live", adminTok, nil)
	if status != fiber.StatusOK || bytes.Contains(raw, []byte(`"detail"`)) {
		t.Fatalf("GET /deploys/live = %d %s", status, raw)
	}
	state := decodeData[deploy.LiveState](t, raw)
	if state.Live == nil || state.Live.ID != liveID || state.LatestFailed == nil || state.LatestFailed.ID != failedID {
		t.Fatalf("live state = %+v, want live %d and latest_failed %d", state, liveID, failedID)
	}

	// A publish after the failure clears latest_failed.
	if _, err := pool.Exec(ctx, `INSERT INTO deploys (status, kind, finished_at) VALUES ('succeeded', 'publish', now())`); err != nil {
		t.Fatalf("insert publish: %v", err)
	}
	_, raw = apiRequest(t, app, http.MethodGet, "/api/v1/admin/deploys/live", adminTok, nil)
	if state := decodeData[deploy.LiveState](t, raw); state.Live == nil || state.Live.ID <= failedID || state.LatestFailed != nil {
		t.Fatalf("live state after a new publish = %+v, want no latest_failed", state)
	}

	for _, path := range []string{"/api/v1/admin/deploys", "/api/v1/admin/deploys/live", fmt.Sprintf("/api/v1/admin/deploys/%d", liveID)} {
		if status, raw := apiRequest(t, app, http.MethodGet, path, authorTok, nil); status != fiber.StatusForbidden {
			t.Fatalf("author GET %s = %d %s, want 403", path, status, raw)
		}
	}
}

func newDeployRetryApp(t *testing.T) (*fiber.App, *pgxpool.Pool, *auth.Store) {
	t.Helper()
	pool := testdb.Open(t)
	jobs, err := river.NewClient[pgx.Tx](riverpgxv5.New(pool), &river.Config{})
	if err != nil {
		t.Fatalf("river client: %v", err)
	}
	notifier := deploy.NewNotifier(jobs, deploy.Settings{Debounce: 5 * time.Second})
	authStore := auth.NewStore(pool)
	return New(Deps{
		Pool:     pool,
		Auth:     authStore,
		Settings: settings.NewStore(pool, notifier),
		Deploys:  notifier,
	}), pool, authStore
}

func deployRetryToken(t *testing.T, store *auth.Store, role auth.Role, scopes []string) (uuid.UUID, string) {
	t.Helper()
	u, err := store.CreateUser(t.Context(), uuid.NewString()+"@example.test", string(role), role)
	if err != nil {
		t.Fatalf("create %s: %v", role, err)
	}
	tok, _, err := store.IssueToken(t.Context(), u.ID, auth.Credential{}, auth.NewToken{Name: "test", Scopes: scopes})
	if err != nil {
		t.Fatalf("issue token: %v", err)
	}
	return u.ID, tok
}

func insertDeployRun(t *testing.T, pool *pgxpool.Pool, status, kind string) int64 {
	t.Helper()
	var id int64
	if err := pool.QueryRow(t.Context(), `INSERT INTO deploys (status, kind, summary, finished_at)
		VALUES ($1, $2, 'Edited the page "About"', CASE WHEN $1 = 'running' THEN NULL ELSE now() END) RETURNING id`, status, kind).Scan(&id); err != nil {
		t.Fatalf("insert %s %s run: %v", status, kind, err)
	}
	return id
}

// workQueuedDeploys runs every queued static deploy job once, oldest first,
// with the arguments it was queued with.
func workQueuedDeploys(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	rows, err := pool.Query(t.Context(), `SELECT args FROM river_job WHERE kind = 'static_deploy' ORDER BY id`)
	if err != nil {
		t.Fatalf("read queued deploys: %v", err)
	}
	queued, err := pgx.CollectRows(rows, pgx.RowTo[deploy.StaticDeployArgs])
	if err != nil {
		t.Fatalf("read queued deploys: %v", err)
	}
	worker := deploy.NewWorker(pool, deploy.Settings{Debounce: 5 * time.Second}, deploy.PublisherFunc(func(context.Context, deploy.PublishEvent) error {
		return nil
	}))
	for _, args := range queued {
		if err := worker.Work(t.Context(), &river.Job[deploy.StaticDeployArgs]{Args: args}); err != nil {
			t.Fatalf("run queued deploy %+v: %v", args, err)
		}
	}
}

func countRows(t *testing.T, pool *pgxpool.Pool, query string) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(t.Context(), query).Scan(&n); err != nil {
		t.Fatalf("count rows: %v", err)
	}
	return n
}

func TestDeployRetryRunsAgainCreditedToTheCaller(t *testing.T) {
	for _, kind := range []string{deploy.KindPublish, deploy.KindRepublish} {
		t.Run(kind, func(t *testing.T) {
			app, pool, authStore := newDeployRetryApp(t)
			adminID, adminTok := deployRetryToken(t, authStore, auth.RoleAdministrator, nil)
			runID := insertDeployRun(t, pool, "failed", kind)

			status, raw := apiRequest(t, app, http.MethodPost, fmt.Sprintf("/api/v1/admin/deploys/%d/retry", runID), adminTok, nil)
			if status != fiber.StatusAccepted {
				t.Fatalf("retry = %d %s, want 202", status, raw)
			}
			if jobs := countRows(t, pool, `SELECT count(*) FROM river_job WHERE kind = 'static_deploy'`); jobs != 1 {
				t.Fatalf("static deploy jobs = %d, want 1", jobs)
			}
			workQueuedDeploys(t, pool)
			runs, err := deploy.ListRuns(t.Context(), pool, 2, 0)
			if err != nil {
				t.Fatalf("list runs: %v", err)
			}
			if len(runs) != 2 || runs[1].ID != runID {
				t.Fatalf("runs = %+v, want a new run after original run %d", runs, runID)
			}
			got := runs[0]
			want := fmt.Sprintf(`Retried run %d (Edited the page "About")`, runID)
			if got.Kind != kind || got.Status != "succeeded" || got.Summary != want || got.Actor == nil || got.Actor.ID != adminID {
				t.Fatalf("retry run = %+v, want a succeeded %s run %q credited to %s", got, kind, want, adminID)
			}
		})
	}
}

func TestDeployRetryRefusesRunningUnknownAndMissingRuns(t *testing.T) {
	app, pool, authStore := newDeployRetryApp(t)
	_, adminTok := deployRetryToken(t, authStore, auth.RoleAdministrator, nil)
	_, editorTok := deployRetryToken(t, authStore, auth.RoleEditor, nil)
	publishID := insertDeployRun(t, pool, "failed", deploy.KindPublish)
	rowsBefore := countRows(t, pool, `SELECT count(*) FROM deploys`)

	for _, tc := range []struct {
		name   string
		status string
		kind   string
	}{
		{"running", "running", deploy.KindPublish},
		{"unknown", "failed", deploy.KindUnknown},
		{"hook", "failed", "hook"},
		{"cache purge", "failed", "cache_purge"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runID := insertDeployRun(t, pool, tc.status, tc.kind)
			path := fmt.Sprintf("/api/v1/admin/deploys/%d/retry", runID)
			status, raw := apiRequest(t, app, http.MethodPost, path, adminTok, nil)
			if status != fiber.StatusConflict {
				t.Fatalf("retry = %d %s, want 409", status, raw)
			}
		})
	}
	if jobs := countRows(t, pool, `SELECT count(*) FROM river_job WHERE kind = 'static_deploy'`); jobs != 0 {
		t.Fatalf("static deploy jobs after refused retries = %d, want 0", jobs)
	}
	if rows := countRows(t, pool, `SELECT count(*) FROM deploys`); rows != rowsBefore+4 {
		t.Fatalf("deploy rows after refused retries = %d, want the 4 inserted rows only", rows)
	}
	for _, path := range []string{"/api/v1/admin/deploys/999999/retry", "/api/v1/admin/deploys/abc/retry"} {
		status, raw := apiRequest(t, app, http.MethodPost, path, adminTok, nil)
		if status != fiber.StatusNotFound {
			t.Fatalf("POST %s = %d %s, want 404", path, status, raw)
		}
	}
	status, raw := apiRequest(t, app, http.MethodPost, fmt.Sprintf("/api/v1/admin/deploys/%d/retry", publishID), editorTok, nil)
	if status != fiber.StatusForbidden {
		t.Fatalf("editor retry = %d %s, want 403", status, raw)
	}
}

func TestDeployRetryCacheClearNeedsSettingsAndKeepsTheCooldown(t *testing.T) {
	app, pool, authStore := newDeployRetryApp(t)
	adminID, adminTok := deployRetryToken(t, authStore, auth.RoleAdministrator, nil)
	_, deploysOnlyTok := deployRetryToken(t, authStore, auth.RoleAdministrator, []string{string(auth.CapDeploysManage)})
	runID := insertDeployRun(t, pool, "succeeded", deploy.KindCacheClear)
	path := fmt.Sprintf("/api/v1/admin/deploys/%d/retry", runID)

	status, raw := apiRequest(t, app, http.MethodPost, path, deploysOnlyTok, nil)
	if status != fiber.StatusForbidden {
		t.Fatalf("deploys:manage-only cache clear retry = %d %s, want 403", status, raw)
	}
	if rows := countRows(t, pool, `SELECT count(*) FROM deploys`); rows != 1 {
		t.Fatalf("deploy rows after refused cache clear retry = %d, want 1", rows)
	}
	if rows := countRows(t, pool, `SELECT count(*) FROM cache_clear_state WHERE cleared_at IS NOT NULL`); rows != 0 {
		t.Fatalf("cache clear state rows after refused retry = %d, want 0", rows)
	}
	if rows := countRows(t, pool, `SELECT count(*) FROM pending_publish_tags`); rows != 0 {
		t.Fatalf("pending tags after refused retry = %d, want 0", rows)
	}

	status, raw = apiRequest(t, app, http.MethodPost, path, adminTok, nil)
	if status != fiber.StatusAccepted {
		t.Fatalf("administrator cache clear retry = %d %s, want 202", status, raw)
	}
	if rows := countRows(t, pool, `SELECT count(*) FROM deploys WHERE kind = 'cache_clear'`); rows != 2 {
		t.Fatalf("cache_clear rows after retry = %d, want 2", rows)
	}
	var summary string
	var actor uuid.UUID
	if err := pool.QueryRow(t.Context(), `SELECT summary, actor_id FROM deploys WHERE kind = 'cache_clear' AND id <> $1`, runID).Scan(&summary, &actor); err != nil {
		t.Fatalf("read retried run: %v", err)
	}
	if want := fmt.Sprintf(`Retried run %d (Edited the page "About")`, runID); summary != want || actor != adminID {
		t.Fatalf("retried cache clear = %q by %s, want %q by %s", summary, actor, want, adminID)
	}
	var clearedBy uuid.UUID
	if err := pool.QueryRow(t.Context(), `SELECT cleared_by FROM cache_clear_state WHERE id = true`).Scan(&clearedBy); err != nil {
		t.Fatalf("read cleared_by: %v", err)
	}
	if clearedBy != adminID {
		t.Fatalf("cleared_by = %s, want administrator %s", clearedBy, adminID)
	}

	status, raw, header := apiRequestHeader(t, app, http.MethodPost, path, adminTok, nil, nil)
	if status != fiber.StatusTooManyRequests || header.Get(fiber.HeaderRetryAfter) == "" {
		t.Fatalf("second cache clear retry = %d %s Retry-After=%q, want 429 with Retry-After", status, raw, header.Get(fiber.HeaderRetryAfter))
	}
	if rows := countRows(t, pool, `SELECT count(*) FROM deploys WHERE kind = 'cache_clear'`); rows != 2 {
		t.Fatalf("cache_clear rows after rate-limited retry = %d, want 2", rows)
	}
}

func TestDeployRetryAcceptsIdempotencyKey(t *testing.T) {
	app, pool, authStore := newDeployRetryApp(t)
	_, adminTok := deployRetryToken(t, authStore, auth.RoleAdministrator, nil)
	runID := insertDeployRun(t, pool, "failed", deploy.KindPublish)
	path := fmt.Sprintf("/api/v1/admin/deploys/%d/retry", runID)
	header := http.Header{"Idempotency-Key": []string{"retry-publish-once"}}

	for i := range 2 {
		status, raw, _ := apiRequestHeader(t, app, http.MethodPost, path, adminTok, nil, header)
		if status != fiber.StatusAccepted {
			t.Fatalf("retry %d = %d %s, want 202", i+1, status, raw)
		}
	}
	// Retries never share a job, so a second accepted request would queue a second one.
	if jobs := countRows(t, pool, `SELECT count(*) FROM river_job WHERE kind = 'static_deploy' AND args ? 'retry'`); jobs != 1 {
		t.Fatalf("retry jobs after keyed retries = %d, want 1", jobs)
	}
}

func TestDeployRetryKeyedCacheClearIsNotReplayedToAScopedToken(t *testing.T) {
	app, pool, authStore := newDeployRetryApp(t)
	adminID, fullTok := deployRetryToken(t, authStore, auth.RoleAdministrator, nil)
	scopedTok, _, err := authStore.IssueToken(t.Context(), adminID, auth.Credential{}, auth.NewToken{Name: "deploys only", Scopes: []string{string(auth.CapDeploysManage)}})
	if err != nil {
		t.Fatalf("issue scoped token: %v", err)
	}
	runID := insertDeployRun(t, pool, "succeeded", deploy.KindCacheClear)
	path := fmt.Sprintf("/api/v1/admin/deploys/%d/retry", runID)
	header := http.Header{"Idempotency-Key": []string{"retry-cache-clear"}}

	if status, raw, _ := apiRequestHeader(t, app, http.MethodPost, path, fullTok, nil, header); status != fiber.StatusAccepted {
		t.Fatalf("full token cache clear retry = %d %s, want 202", status, raw)
	}
	if status, raw, _ := apiRequestHeader(t, app, http.MethodPost, path, scopedTok, nil, header); status != fiber.StatusForbidden {
		t.Fatalf("deploys:manage-only token with the same key = %d %s, want 403", status, raw)
	}
}

func TestDeployRetryKeepsItsOwnRunBesideOtherChanges(t *testing.T) {
	app, pool, authStore := newDeployRetryApp(t)
	firstID, firstTok := deployRetryToken(t, authStore, auth.RoleAdministrator, nil)
	secondID, secondTok := deployRetryToken(t, authStore, auth.RoleAdministrator, nil)
	editorID, _ := deployRetryToken(t, authStore, auth.RoleEditor, nil)
	republishID := insertDeployRun(t, pool, "failed", deploy.KindRepublish)
	publishID := insertDeployRun(t, pool, "succeeded", deploy.KindPublish)
	jobs, err := river.NewClient[pgx.Tx](riverpgxv5.New(pool), &river.Config{})
	if err != nil {
		t.Fatalf("river client: %v", err)
	}
	notifier := deploy.NewNotifier(jobs, deploy.Settings{Debounce: 5 * time.Second})

	if status, raw := apiRequest(t, app, http.MethodPost, fmt.Sprintf("/api/v1/admin/deploys/%d/retry", republishID), firstTok, nil); status != fiber.StatusAccepted {
		t.Fatalf("first retry = %d %s, want 202", status, raw)
	}
	// An editor publishes before the worker runs.
	if err := pgx.BeginFunc(t.Context(), pool, func(tx pgx.Tx) error {
		return notifier.PublicContentChangedTx(t.Context(), tx, []string{"page:home"},
			deploy.Change{Kind: deploy.KindPublish, ActorID: &editorID, Summary: `Edited the page "Home"`})
	}); err != nil {
		t.Fatalf("editor publish: %v", err)
	}
	if status, raw := apiRequest(t, app, http.MethodPost, fmt.Sprintf("/api/v1/admin/deploys/%d/retry", publishID), secondTok, nil); status != fiber.StatusAccepted {
		t.Fatalf("second retry = %d %s, want 202", status, raw)
	}
	workQueuedDeploys(t, pool)

	rows, err := pool.Query(t.Context(), `SELECT kind, actor_id, summary FROM deploys WHERE id > $1 ORDER BY id`, publishID)
	if err != nil {
		t.Fatalf("read runs: %v", err)
	}
	type run struct {
		Kind    string
		ActorID uuid.UUID
		Summary string
	}
	got, err := pgx.CollectRows(rows, pgx.RowToStructByPos[run])
	if err != nil {
		t.Fatalf("read runs: %v", err)
	}
	want := []run{
		{deploy.KindRepublish, firstID, fmt.Sprintf(`Retried run %d (Edited the page "About")`, republishID)},
		{deploy.KindPublish, editorID, `Edited the page "Home"`},
		{deploy.KindPublish, secondID, fmt.Sprintf(`Retried run %d (Edited the page "About")`, publishID)},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("runs after two retries and an edit =\n%+v\nwant\n%+v", got, want)
	}
}

func TestDeployRetryOfARunWithoutSummary(t *testing.T) {
	app, pool, authStore := newDeployRetryApp(t)
	_, adminTok := deployRetryToken(t, authStore, auth.RoleAdministrator, nil)
	var runID int64
	if err := pool.QueryRow(t.Context(), `INSERT INTO deploys (status, kind, summary, finished_at)
		VALUES ('failed', 'republish', '', now()) RETURNING id`).Scan(&runID); err != nil {
		t.Fatalf("insert run: %v", err)
	}
	if status, raw := apiRequest(t, app, http.MethodPost, fmt.Sprintf("/api/v1/admin/deploys/%d/retry", runID), adminTok, nil); status != fiber.StatusAccepted {
		t.Fatalf("retry = %d %s, want 202", status, raw)
	}
	workQueuedDeploys(t, pool)
	var summary string
	if err := pool.QueryRow(t.Context(), `SELECT summary FROM deploys WHERE id > $1`, runID).Scan(&summary); err != nil {
		t.Fatalf("read retried run: %v", err)
	}
	if want := fmt.Sprintf("Retried run %d ()", runID); summary != want {
		t.Fatalf("summary = %q, want %q", summary, want)
	}
}

// A cache clear's purge run repeats no earlier run's change, so a failed one is
// a publish run the retry route accepts, not a cache_purge run it refuses.
func TestDeployRetryAcceptsAFailedCacheClearPurge(t *testing.T) {
	app, pool, authStore := newDeployRetryApp(t)
	_, adminTok := deployRetryToken(t, authStore, auth.RoleAdministrator, nil)
	if status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/cache/clear", adminTok, nil); status != fiber.StatusAccepted {
		t.Fatalf("clear = %d %s, want 202", status, raw)
	}
	worker := deploy.NewWorker(pool, deploy.Settings{Debounce: 5 * time.Second}, deploy.PublisherFunc(func(context.Context, deploy.PublishEvent) error {
		return errors.New("purge failed")
	}))
	if err := worker.Work(t.Context(), &river.Job[deploy.StaticDeployArgs]{Args: deploy.StaticDeployArgs{Reason: "content_changed"}}); err == nil {
		t.Fatal("Work succeeded, want the purge failure")
	}
	var runID int64
	var kind string
	if err := pool.QueryRow(t.Context(), `SELECT id, kind FROM deploys WHERE status = 'failed'`).Scan(&runID, &kind); err != nil || kind != deploy.KindPublish {
		t.Fatalf("failed run = %d %q, %v; want a publish run", runID, kind, err)
	}
	if status, raw := apiRequest(t, app, http.MethodPost, fmt.Sprintf("/api/v1/admin/deploys/%d/retry", runID), adminTok, nil); status != fiber.StatusAccepted {
		t.Fatalf("retry = %d %s, want 202", status, raw)
	}
}

// A cache clear records its tags without naming a change, and a media delete's
// re-purge records a marker. Drained together they must still be a publish the
// retry route accepts, not a cache purge it refuses.
func TestFailedRunOfAClearBatchedWithARepurgeRetriesAndPurgesTheAddressesAgain(t *testing.T) {
	app, pool, authStore := newDeployRetryApp(t)
	_, adminTok := deployRetryToken(t, authStore, auth.RoleAdministrator, nil)
	jobs, err := river.NewClient[pgx.Tx](riverpgxv5.New(pool), &river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	notifier := deploy.NewNotifier(jobs, deploy.Settings{Debounce: 5 * time.Second})
	about := deploy.PathTag("/about")
	for _, write := range []struct {
		tag    string
		change deploy.Change
	}{
		{about, deploy.Change{Kind: deploy.KindTagsOnly}},
		{"media:gone", deploy.Change{Kind: deploy.KindRepurge}},
	} {
		if err := pgx.BeginFunc(t.Context(), pool, func(tx pgx.Tx) error {
			return notifier.PublicContentChangedTx(t.Context(), tx, []string{write.tag}, write.change)
		}); err != nil {
			t.Fatal(err)
		}
	}

	fail := true
	var purged [][]string
	worker := deploy.NewWorker(pool, deploy.Settings{Debounce: time.Millisecond}, deploy.PublisherFunc(func(_ context.Context, e deploy.PublishEvent) error {
		if fail {
			return errors.New("publish failed")
		}
		purged = append(purged, e.Tags)
		return nil
	}))
	if err := worker.Work(t.Context(), &river.Job[deploy.StaticDeployArgs]{Args: deploy.StaticDeployArgs{Reason: "content_changed"}}); err == nil {
		t.Fatal("Work succeeded, want the publish failure")
	}
	runs, err := deploy.ListRuns(t.Context(), pool, 10, 0)
	if err != nil || len(runs) != 1 || runs[0].Status != "failed" {
		t.Fatalf("history = %+v, %v; want the one failed run listed", runs, err)
	}
	if runs[0].Kind != deploy.KindPublish {
		t.Fatalf("run kind = %q, want %q so the retry route takes it", runs[0].Kind, deploy.KindPublish)
	}

	fail = false
	retry := fmt.Sprintf("/api/v1/admin/deploys/%d/retry", runs[0].ID)
	if status, raw := apiRequest(t, app, http.MethodPost, retry, adminTok, nil); status != fiber.StatusAccepted {
		t.Fatalf("retry = %d %s, want 202", status, raw)
	}
	// The first publish's own job is still queued, so only the job the POST
	// created, marked as a retry, may be worked here.
	rows, err := pool.Query(t.Context(), `SELECT args FROM river_job WHERE kind = 'static_deploy' AND args ? 'retry' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	queued, err := pgx.CollectRows(rows, pgx.RowTo[deploy.StaticDeployArgs])
	if err != nil {
		t.Fatal(err)
	}
	if len(queued) != 1 || queued[0].Retry == nil || queued[0].Retry.Kind != deploy.KindPublish {
		t.Fatalf("retry jobs = %+v, want the one the POST queued for a %q run", queued, deploy.KindPublish)
	}
	if err := worker.Work(t.Context(), &river.Job[deploy.StaticDeployArgs]{Args: queued[0]}); err != nil {
		t.Fatalf("run the retry job: %v", err)
	}
	// The retry job is a run of its own and takes no pending work.
	runs, err = deploy.ListRuns(t.Context(), pool, 10, 0)
	if err != nil || len(runs) != 2 || runs[0].Status != "succeeded" || runs[0].Kind != deploy.KindPublish {
		t.Fatalf("history = %+v, %v; want the retry's succeeded publish run after the failed one", runs, err)
	}
	if len(purged) != 1 || len(purged[0]) != 0 {
		t.Fatalf("purged = %v, want the retry job to purge no pending tags", purged)
	}

	// The restored tags are purged by the job that queued them, which River
	// runs next.
	rows, err = pool.Query(t.Context(), `SELECT args FROM river_job WHERE kind = 'static_deploy' AND NOT args ? 'retry' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	pending, err := pgx.CollectRows(rows, pgx.RowTo[deploy.StaticDeployArgs])
	if err != nil || len(pending) == 0 {
		t.Fatalf("pending jobs = %+v, %v; want the original publish job", pending, err)
	}
	for _, args := range pending {
		if err := worker.Work(t.Context(), &river.Job[deploy.StaticDeployArgs]{Args: args}); err != nil {
			t.Fatalf("run pending deploy %+v: %v", args, err)
		}
	}
	found := false
	for _, tags := range purged {
		found = found || slices.Contains(tags, about)
	}
	if !found {
		t.Fatalf("purged = %v, want the cleared address %s purged again", purged, about)
	}
}

func TestDeployRetryRefusesASecondRetryWhileOneIsQueued(t *testing.T) {
	app, pool, authStore := newDeployRetryApp(t)
	_, adminTok := deployRetryToken(t, authStore, auth.RoleAdministrator, nil)
	runID, otherID := insertDeployRun(t, pool, "succeeded", deploy.KindPublish), insertDeployRun(t, pool, "failed", deploy.KindPublish)
	retry := func(id int64) (int, []byte) {
		t.Helper()
		return apiRequest(t, app, http.MethodPost, fmt.Sprintf("/api/v1/admin/deploys/%d/retry", id), adminTok, nil)
	}
	if status, raw := retry(runID); status != fiber.StatusAccepted {
		t.Fatalf("first retry = %d %s, want 202", status, raw)
	}
	status, raw := retry(runID)
	if status != fiber.StatusConflict || !strings.Contains(string(raw), "already queued") {
		t.Fatalf("second retry while the first is queued = %d %s, want 409", status, raw)
	}
	if status, raw := retry(otherID); status != fiber.StatusAccepted {
		t.Fatalf("retry of another run = %d %s, want 202", status, raw)
	}

	// The queued retry failed once and River will attempt it again; its own
	// history row is no way around the limit.
	var retryRunID int64
	if err := pool.QueryRow(t.Context(), `INSERT INTO deploys (status, kind, summary, finished_at, job_id)
		SELECT 'failed', 'publish', 'Retried', now(), id FROM river_job WHERE (args->'retry'->>'of')::bigint = $1 RETURNING id`, runID).Scan(&retryRunID); err != nil {
		t.Fatalf("record the failed retry: %v", err)
	}
	if status, raw := retry(retryRunID); status != fiber.StatusConflict {
		t.Fatalf("retry of an unfinished retry = %d %s, want 409", status, raw)
	}

	if _, err := pool.Exec(t.Context(), `UPDATE river_job SET state = 'completed', finalized_at = now()`); err != nil {
		t.Fatal(err)
	}
	if status, raw := retry(runID); status != fiber.StatusAccepted {
		t.Fatalf("retry after the first finished = %d %s, want 202", status, raw)
	}
}

// The transaction that queues the run also stores the response, so the request
// needs no write after it: a server that stops there, or a database that fails,
// changes nothing. The triggers let only that transaction complete the key.
func TestKeyedDeployIsAcceptedOnceWhenTheServerStopsAfterQueueing(t *testing.T) {
	for _, name := range []string{"publish", "retry"} {
		t.Run(name, func(t *testing.T) {
			app, pool, authStore := newDeployRetryApp(t)
			_, tok := deployRetryToken(t, authStore, auth.RoleAdministrator, nil)
			path := "/api/v1/admin/deploys"
			if name == "retry" {
				path = fmt.Sprintf("/api/v1/admin/deploys/%d/retry", insertDeployRun(t, pool, "failed", deploy.KindPublish))
			}
			t.Cleanup(func() {
				if _, err := pool.Exec(context.Background(), `DROP TRIGGER IF EXISTS test_job_queued ON river_job;
					DROP TRIGGER IF EXISTS test_key_saved ON idempotency_keys;
					DROP FUNCTION IF EXISTS test_job_queued(); DROP FUNCTION IF EXISTS test_key_saved()`); err != nil {
					t.Errorf("drop test triggers: %v", err)
				}
			})
			if _, err := pool.Exec(t.Context(), `
				CREATE FUNCTION test_job_queued() RETURNS trigger LANGUAGE plpgsql AS
					$$BEGIN PERFORM set_config('test.job_queued', '1', true); RETURN NEW; END$$;
				CREATE FUNCTION test_key_saved() RETURNS trigger LANGUAGE plpgsql AS
					$$BEGIN IF COALESCE(current_setting('test.job_queued', true), '') <> '1' THEN RAISE EXCEPTION 'stopped'; END IF; RETURN NEW; END$$;
				CREATE TRIGGER test_job_queued BEFORE INSERT ON river_job FOR EACH ROW EXECUTE FUNCTION test_job_queued();
				CREATE TRIGGER test_key_saved BEFORE UPDATE ON idempotency_keys FOR EACH ROW EXECUTE FUNCTION test_key_saved()`); err != nil {
				t.Fatalf("create test triggers: %v", err)
			}
			header := http.Header{"Idempotency-Key": []string{"once"}}
			if status, raw, _ := apiRequestHeader(t, app, http.MethodPost, path, tok, nil, header); status != fiber.StatusAccepted {
				t.Fatalf("request whose run is queued = %d %s, want 202", status, raw)
			}
			if _, err := pool.Exec(t.Context(), `UPDATE river_job SET state = 'completed', finalized_at = now(), unique_key = NULL`); err != nil {
				t.Fatal(err)
			}
			status, raw, _ := apiRequestHeader(t, app, http.MethodPost, path, tok, nil, header)
			if jobs := countRows(t, pool, `SELECT count(*) FROM river_job WHERE kind = 'static_deploy'`); jobs != 1 {
				t.Fatalf("deploy jobs after the repeated request = %d, want 1", jobs)
			}
			if status != fiber.StatusAccepted {
				t.Fatalf("repeated request = %d %s, want the stored 202", status, raw)
			}
		})
	}
}

func TestLiveDeployDoesNotReturnPagesRetryState(t *testing.T) {
	pool := testdb.Open(t)
	authStore := auth.NewStore(pool)
	outputDir := t.TempDir()
	state := `{"project":"site-one","site_url":"https://site-one.pages.dev","url":"https://site-one.pages.dev","failure":"The Cloudflare Pages upload failed; the server log has the details.","build":"20261229T120000.000000000Z-publish01","run_id":123}`
	if err := os.WriteFile(filepath.Join(outputDir, "pages-upload.json"), []byte(state), 0o600); err != nil {
		t.Fatalf("write pages state: %v", err)
	}
	app := New(Deps{
		Pool: pool, Auth: authStore,
		CloudflarePagesOutputDir: outputDir, CloudflarePagesProject: "site-one",
	})
	admin, err := authStore.CreateUser(t.Context(), uuid.NewString()+"@example.test", "Alice Admin", auth.RoleAdministrator)
	if err != nil {
		t.Fatalf("create administrator: %v", err)
	}
	adminTok, _, err := authStore.CreateToken(t.Context(), admin.ID, "test", nil)
	if err != nil {
		t.Fatalf("create administrator token: %v", err)
	}

	status, raw := apiRequest(t, app, http.MethodGet, "/api/v1/admin/deploys/live", adminTok, nil)
	if status != fiber.StatusOK {
		t.Fatalf("GET /deploys/live = %d %s, want 200", status, raw)
	}
	for _, key := range []string{`"build"`, `"run_id"`, `"site_url"`} {
		if strings.Contains(string(raw), key) {
			t.Fatalf("response returns internal Pages retry field %s: %s", key, raw)
		}
	}
}

func TestLiveDeployIncludesCloudflarePagesState(t *testing.T) {
	pool := testdb.Open(t)
	authStore := auth.NewStore(pool)
	outputDir := t.TempDir()
	webDir := t.TempDir()
	buildDir := filepath.Join(outputDir, "builds", "20261229T120000.000000000Z-publish01")
	if err := os.MkdirAll(buildDir, 0o755); err != nil {
		t.Fatalf("make build: %v", err)
	}
	if err := os.WriteFile(filepath.Join(buildDir, "index.html"), []byte("<h1>ok</h1>"), 0o644); err != nil {
		t.Fatalf("write build: %v", err)
	}
	if err := os.Symlink(buildDir, filepath.Join(outputDir, "current")); err != nil {
		t.Fatalf("link current: %v", err)
	}
	wrangler := filepath.Join(webDir, "wrangler")
	script := `#!/bin/sh
printf '%s\n' '{"type":"pages-deploy","version":1,"pages_project":"site-one","deployment_id":"d1","url":"https://d.site-one.pages.dev"}' >> "$WRANGLER_OUTPUT_FILE_PATH"
`
	if err := os.WriteFile(wrangler, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake wrangler: %v", err)
	}
	publisher := &deploy.PagesPublisher{
		OutputDir: outputDir, WebDir: webDir, Command: wrangler,
		AccountID: "account", Token: "token", Project: "site-one", Branch: "main", Timeout: 5 * time.Second,
	}
	if err := publisher.Publish(t.Context(), deploy.PublishEvent{Reason: "manual"}); err != nil {
		t.Fatalf("publish pages state: %v", err)
	}
	app := New(Deps{
		Pool: pool, Auth: authStore,
		CloudflarePagesOutputDir: outputDir, CloudflarePagesProject: "site-one",
	})
	admin, err := authStore.CreateUser(t.Context(), uuid.NewString()+"@example.test", "Alice Admin", auth.RoleAdministrator)
	if err != nil {
		t.Fatalf("create administrator: %v", err)
	}
	adminTok, _, err := authStore.CreateToken(t.Context(), admin.ID, "test", nil)
	if err != nil {
		t.Fatalf("create administrator token: %v", err)
	}

	status, raw := apiRequest(t, app, http.MethodGet, "/api/v1/admin/deploys/live", adminTok, nil)
	if status != fiber.StatusOK {
		t.Fatalf("GET /deploys/live = %d %s, want 200", status, raw)
	}
	var response struct {
		Data struct {
			CloudflarePages *deploy.PagesState `json:"cloudflare_pages"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &response); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	pages := response.Data.CloudflarePages
	if pages == nil {
		t.Fatalf("cloudflare_pages = null in %s, want the upload state", raw)
	}
	if pages.URL != "https://site-one.pages.dev" || pages.UploadedAt == nil || pages.Failure != "" {
		t.Fatalf("cloudflare_pages = %+v, want the project address, upload time and no failure", pages)
	}
	if strings.Contains(string(raw), "token") || strings.Contains(string(raw), "account") {
		t.Fatalf("response carries credentials: %s", raw)
	}
}

func TestLiveDeploySaysTheCloudflareCopyStaysOnlineOnceTheSiteIsNotStatic(t *testing.T) {
	pool := testdb.Open(t)
	authStore := auth.NewStore(pool)
	admin, err := authStore.CreateUser(t.Context(), uuid.NewString()+"@example.test", "Alice Admin", auth.RoleAdministrator)
	if err != nil {
		t.Fatalf("create administrator: %v", err)
	}
	adminTok, _, err := authStore.CreateToken(t.Context(), admin.ID, "test", nil)
	if err != nil {
		t.Fatalf("create administrator token: %v", err)
	}
	const uploaded = `{"project":"site-one","url":"https://site-one.pages.dev","uploaded_at":"2026-12-29T12:00:00Z","failure":""}`
	const neverUploaded = `{"project":"site-one","url":"","failure":""}`
	const leftOnline = "The site is no longer published as static files. The copy at Cloudflare Pages stays online as last uploaded; remove or replace it at Cloudflare."
	for name, tt := range map[string]struct {
		mode, state, want string
	}{
		"live after an upload":    {mode: "live", state: uploaded, want: leftOnline},
		"static after an upload":  {mode: "static", state: uploaded, want: ""},
		"live without any upload": {mode: "live", state: neverUploaded, want: ""},
	} {
		t.Run(name, func(t *testing.T) {
			outputDir := t.TempDir()
			if err := os.WriteFile(filepath.Join(outputDir, "pages-upload.json"), []byte(tt.state), 0o600); err != nil {
				t.Fatalf("write pages state: %v", err)
			}
			store := settings.NewStore(pool, deploy.NotifierFunc(deploy.RecordTagsTx))
			store.DefaultRenderMode, store.StaticBuilds = tt.mode, true
			app := New(Deps{
				Pool: pool, Auth: authStore, Settings: store,
				CloudflarePagesOutputDir: outputDir, CloudflarePagesProject: "site-one",
			})
			status, raw := apiRequest(t, app, http.MethodGet, "/api/v1/admin/deploys/live", adminTok, nil)
			if status != fiber.StatusOK {
				t.Fatalf("GET /deploys/live = %d %s, want 200", status, raw)
			}
			var response struct {
				Data struct {
					CloudflarePages deploy.PagesState `json:"cloudflare_pages"`
				} `json:"data"`
			}
			if err := json.Unmarshal(raw, &response); err != nil {
				t.Fatalf("decode response: %v", err)
			}
			if got := response.Data.CloudflarePages.Failure; got != tt.want {
				t.Fatalf("cloudflare_pages.failure = %q, want %q", got, tt.want)
			}
		})
	}
}
