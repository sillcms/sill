package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"gocms/api/internal/auth"
	"gocms/api/internal/deploy"
	"gocms/api/internal/settings"
	"gocms/api/internal/testdb"
)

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
	adminTok, editorTok := token(auth.RoleAdministrator), token(auth.RoleEditor)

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
		if status, raw := apiRequest(t, app, http.MethodGet, path, editorTok, nil); status != fiber.StatusForbidden {
			t.Fatalf("editor GET %s = %d %s, want 403", path, status, raw)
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
	if err := pool.QueryRow(t.Context(), `INSERT INTO deploys (status, kind, finished_at)
		VALUES ($1, $2, CASE WHEN $1 = 'running' THEN NULL ELSE now() END) RETURNING id`, status, kind).Scan(&id); err != nil {
		t.Fatalf("insert %s %s run: %v", status, kind, err)
	}
	return id
}

func countRows(t *testing.T, pool *pgxpool.Pool, query string) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(t.Context(), query).Scan(&n); err != nil {
		t.Fatalf("count rows: %v", err)
	}
	return n
}

func TestDeployRetryQueuesTheSamePublishKind(t *testing.T) {
	for _, kind := range []string{deploy.KindPublish, deploy.KindRepublish} {
		t.Run(kind, func(t *testing.T) {
			app, pool, authStore := newDeployRetryApp(t)
			_, adminTok := deployRetryToken(t, authStore, auth.RoleAdministrator, nil)
			runID := insertDeployRun(t, pool, "failed", kind)

			status, raw := apiRequest(t, app, http.MethodPost, fmt.Sprintf("/api/v1/admin/deploys/%d/retry", runID), adminTok, nil)
			if status != fiber.StatusAccepted {
				t.Fatalf("retry = %d %s, want 202", status, raw)
			}
			if jobs := countRows(t, pool, `SELECT count(*) FROM river_job WHERE kind = 'static_deploy'`); jobs != 1 {
				t.Fatalf("static deploy jobs = %d, want 1", jobs)
			}
			var rawArgs []byte
			if err := pool.QueryRow(t.Context(), `SELECT args FROM river_job WHERE kind = 'static_deploy'`).Scan(&rawArgs); err != nil {
				t.Fatalf("read queued args: %v", err)
			}
			var args deploy.StaticDeployArgs
			if err := json.Unmarshal(rawArgs, &args); err != nil {
				t.Fatalf("decode queued args: %v", err)
			}
			if args.RunKind != kind || args.RetryOf != runID {
				t.Fatalf("queued run kind/retry = %q/%d, want %q/%d", args.RunKind, args.RetryOf, kind, runID)
			}

			worker := deploy.NewWorker(pool, deploy.Settings{Debounce: 5 * time.Second}, deploy.PublisherFunc(func(context.Context, deploy.PublishEvent) error {
				return nil
			}))
			if err := worker.Work(t.Context(), &river.Job[deploy.StaticDeployArgs]{Args: args}); err != nil {
				t.Fatalf("run queued deploy: %v", err)
			}
			runs, err := deploy.ListRuns(t.Context(), pool, 2, 0)
			if err != nil {
				t.Fatalf("list runs: %v", err)
			}
			if len(runs) != 2 || runs[0].Kind != kind || runs[0].Status != "succeeded" || runs[1].ID != runID {
				t.Fatalf("runs = %+v, want a succeeded %s retry after original run %d", runs, kind, runID)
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

func TestDeployRetryDeduplicatesRepeatsButNotAnOrdinaryPublish(t *testing.T) {
	app, pool, authStore := newDeployRetryApp(t)
	_, adminTok := deployRetryToken(t, authStore, auth.RoleAdministrator, nil)
	runID := insertDeployRun(t, pool, "failed", deploy.KindPublish)
	path := fmt.Sprintf("/api/v1/admin/deploys/%d/retry", runID)

	if status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/deploys", adminTok, nil); status != fiber.StatusAccepted {
		t.Fatalf("ordinary deploy = %d %s, want 202", status, raw)
	}
	for i := range 2 {
		status, raw := apiRequest(t, app, http.MethodPost, path, adminTok, nil)
		if status != fiber.StatusAccepted {
			t.Fatalf("retry %d = %d %s, want 202", i+1, status, raw)
		}
	}
	if jobs := countRows(t, pool, `SELECT count(*) FROM river_job WHERE kind = 'static_deploy'`); jobs != 2 {
		t.Fatalf("static deploy jobs after an ordinary publish and repeated retries = %d, want 2", jobs)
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
	if jobs := countRows(t, pool, `SELECT count(*) FROM river_job WHERE kind = 'static_deploy'`); jobs != 1 {
		t.Fatalf("static deploy jobs after keyed retries = %d, want 1", jobs)
	}
}
