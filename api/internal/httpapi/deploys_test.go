package httpapi

import (
	"bytes"
	"fmt"
	"net/http"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/deploy"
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
