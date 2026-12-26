package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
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

func TestCacheClearAPI(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()

	jobs, err := river.NewClient[pgx.Tx](riverpgxv5.New(pool), &river.Config{})
	if err != nil {
		t.Fatalf("river client: %v", err)
	}
	notifier := deploy.NewNotifier(jobs, deploy.Settings{Debounce: 5 * time.Second})
	settingsStore := settings.NewStore(pool, notifier)
	authStore := auth.NewStore(pool)
	app := New(Deps{
		Pool:     pool,
		Auth:     authStore,
		Settings: settingsStore,
		Deploys:  notifier,
	})

	createUserToken := func(name string, role auth.Role) (uuid.UUID, string) {
		t.Helper()
		u, err := authStore.CreateUser(ctx, uuid.NewString()+"@example.test", name, role)
		if err != nil {
			t.Fatalf("create %s: %v", role, err)
		}
		tok, _, err := authStore.CreateToken(ctx, u.ID, "test", nil)
		if err != nil {
			t.Fatalf("create token: %v", err)
		}
		return u.ID, tok
	}

	adminID, adminTok := createUserToken("Alice Admin", auth.RoleAdministrator)
	_, editorTok := createUserToken("Ed Editor", auth.RoleEditor)
	_, secondAdminTok := createUserToken("Bob Admin", auth.RoleAdministrator)

	// Unauthenticated and non-administrator callers are refused.
	for _, tc := range []struct {
		method string
		path   string
		token  string
		want   int
	}{
		{http.MethodGet, "/api/v1/admin/cache", "", fiber.StatusUnauthorized},
		{http.MethodPost, "/api/v1/admin/cache/clear", "", fiber.StatusUnauthorized},
		{http.MethodGet, "/api/v1/admin/cache", editorTok, fiber.StatusForbidden},
		{http.MethodPost, "/api/v1/admin/cache/clear", editorTok, fiber.StatusForbidden},
	} {
		if status, raw := apiRequest(t, app, tc.method, tc.path, tc.token, nil); status != tc.want {
			t.Fatalf("%s %s (token=%v) = %d %s, want %d", tc.method, tc.path, tc.token != "", status, raw, tc.want)
		}
	}

	// An administrator token without settings:manage or with read-only access is refused.
	noSettingsTok, _, err := authStore.IssueToken(ctx, adminID, auth.Credential{}, auth.NewToken{
		Name:   "entries-only",
		Scopes: []string{string(auth.CapEntriesRead)},
	})
	if err != nil {
		t.Fatalf("issue scoped token: %v", err)
	}
	if status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/cache/clear", noSettingsTok, nil); status != fiber.StatusForbidden {
		t.Fatalf("scoped token without settings:manage = %d %s, want 403", status, raw)
	}
	readOnlyTok, _, err := authStore.IssueToken(ctx, adminID, auth.Credential{}, auth.NewToken{
		Name:   "read-only",
		Access: auth.AccessRead,
	})
	if err != nil {
		t.Fatalf("issue read-only token: %v", err)
	}
	if status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/cache/clear", readOnlyTok, nil); status != fiber.StatusForbidden {
		t.Fatalf("read-only admin token clear = %d %s, want 403", status, raw)
	}

	// Before any clear, status reports nulls.
	status, raw := apiRequest(t, app, http.MethodGet, "/api/v1/admin/cache", adminTok, nil)
	if status != fiber.StatusOK {
		t.Fatalf("initial GET /cache = %d %s, want 200", status, raw)
	}
	initial := decodeData[settings.CacheStatus](t, raw)
	if initial.LastClearedAt != nil || initial.LastClearedBy != nil {
		t.Fatalf("initial status = %+v, want nil fields", initial)
	}

	// Clear queues a debounced deploy with the "site" tag and records who pressed it.
	status, raw = apiRequest(t, app, http.MethodPost, "/api/v1/admin/cache/clear", adminTok, nil)
	if status != fiber.StatusAccepted {
		t.Fatalf("POST /cache/clear = %d %s, want 202", status, raw)
	}
	cleared := decodeData[settings.CacheStatus](t, raw)
	if cleared.LastClearedAt == nil || cleared.LastClearedBy == nil || cleared.LastClearedBy.ID != adminID || cleared.LastClearedBy.Name != "Alice Admin" {
		t.Fatalf("cleared status = %+v, want timestamp and Alice Admin", cleared)
	}

	// The name and the address of a person show as in the deploy history and the users list.
	for _, reader := range []struct {
		scopes []string
		want   *settings.CacheClearActor
	}{
		{[]string{"settings:manage"}, nil},
		{[]string{"settings:manage", "entries:read"}, &settings.CacheClearActor{ID: adminID, Name: "Alice Admin"}},
		{[]string{"settings:manage", "users:manage"}, cleared.LastClearedBy},
	} {
		tok, _, err := authStore.IssueToken(ctx, adminID, auth.Credential{}, auth.NewToken{Name: "reader", Scopes: reader.scopes})
		if err != nil {
			t.Fatalf("issue token: %v", err)
		}
		status, raw := apiRequest(t, app, http.MethodGet, "/api/v1/admin/cache", tok, nil)
		if got := decodeData[settings.CacheStatus](t, raw).LastClearedBy; status != fiber.StatusOK || !reflect.DeepEqual(got, reader.want) {
			t.Fatalf("GET /cache with %v = %d by %+v, want %+v", reader.scopes, status, got, reader.want)
		}
		if reader.want == nil && !strings.Contains(string(raw), `"last_cleared_by":null`) {
			t.Fatalf("GET /cache with %v = %s, want last_cleared_by to be null and not missing", reader.scopes, raw)
		}
	}

	// Verify the debounced River job and durable "site" tag were written in PostgreSQL.
	var jobCount int
	var scheduledAt time.Time
	if err := pool.QueryRow(ctx, `SELECT count(*), max(scheduled_at) FROM river_job WHERE kind = 'static_deploy'`).Scan(&jobCount, &scheduledAt); err != nil {
		t.Fatalf("query river_job: %v", err)
	}
	if jobCount != 1 {
		t.Fatalf("queued static_deploy jobs = %d, want 1", jobCount)
	}
	if time.Until(scheduledAt) <= 0 {
		t.Fatalf("scheduled_at = %v, want debounced future time", scheduledAt)
	}

	// Running the deploy worker drains the "site" tag, notifies publishers and logs in deploys.
	var published []deploy.PublishEvent
	worker := deploy.NewWorker(pool, deploy.Settings{Debounce: 5 * time.Second}, deploy.PublisherFunc(func(_ context.Context, ev deploy.PublishEvent) error {
		published = append(published, ev)
		return nil
	}))
	if err := worker.Work(ctx, &river.Job[deploy.StaticDeployArgs]{Args: deploy.StaticDeployArgs{Reason: "content_changed"}}); err != nil {
		t.Fatalf("deploy worker: %v", err)
	}
	if len(published) != 1 || !slices.Equal(published[0].Tags, []string{"site"}) {
		t.Fatalf("published events = %+v, want one event with [site]", published)
	}
	runs, err := deploy.ListRuns(ctx, pool, 10, 0)
	if err != nil {
		t.Fatalf("deploy.ListRuns: %v", err)
	}
	if len(runs) != 2 || runs[0].Kind != deploy.KindPublish || runs[0].Status != "succeeded" ||
		runs[1].Kind != deploy.KindCacheClear || runs[1].Status != "succeeded" {
		t.Fatalf("deploy runs = %+v, want a succeeded publish after a succeeded cache_clear", runs)
	}
	if runs[1].Actor == nil || runs[1].Actor.Name != "Alice Admin" || runs[1].Summary != "Cleared the page cache" {
		t.Fatalf("cache clear run = %+v, want Alice Admin's cache clear summary", runs[1])
	}

	// A second clear within the minute is rate-limited with 429 and Retry-After.
	status, raw, headers := apiRequestHeader(t, app, http.MethodPost, "/api/v1/admin/cache/clear", secondAdminTok, nil, nil)
	if status != fiber.StatusTooManyRequests {
		t.Fatalf("second POST /cache/clear = %d %s, want 429", status, raw)
	}
	if headers.Get(fiber.HeaderRetryAfter) == "" || headers.Get("RateLimit-Remaining") != "0" {
		t.Fatalf("429 headers = %v, want Retry-After and RateLimit-Remaining=0", headers)
	}
	var problem struct {
		Code   string `json:"code"`
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal(raw, &problem); err != nil {
		t.Fatalf("decode 429 problem: %v (%s)", err, raw)
	}
	if problem.Code != "rate_limited" || !strings.Contains(problem.Detail, "cache was cleared recently") {
		t.Fatalf("429 problem = %+v, want rate_limited detail", problem)
	}

	// GET /cache still shows Alice Admin as the actor who cleared it.
	status, raw = apiRequest(t, app, http.MethodGet, "/api/v1/admin/cache", secondAdminTok, nil)
	if status != fiber.StatusOK {
		t.Fatalf("GET /cache after clear = %d %s, want 200", status, raw)
	}
	fetched := decodeData[settings.CacheStatus](t, raw)
	if fetched.LastClearedBy == nil || fetched.LastClearedBy.ID != adminID || fetched.LastClearedBy.Name != "Alice Admin" {
		t.Fatalf("GET /cache = %+v, want Alice Admin", fetched)
	}
}
