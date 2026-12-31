package httpapi_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/deploy"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/settings"
)

type publishStatusBody struct {
	State      string                 `json:"state"`
	Count      int                    `json:"count"`
	More       int                    `json:"more"`
	GoesLiveAt *time.Time             `json:"goes_live_at"`
	Now        time.Time              `json:"now"`
	RunID      *int64                 `json:"run_id"`
	Changes    []publishStatusChange  `json:"changes"`
	Hidden     int                    `json:"hidden"`
	Extra      map[string]interface{} `json:"-"`
}

type publishStatusChange struct {
	Kind      string           `json:"kind"`
	Summary   string           `json:"summary"`
	Actor     *deploy.RunActor `json:"actor"`
	CreatedAt time.Time        `json:"created_at"`
	EntryID   *uuid.UUID       `json:"entry_id"`
}

func decodePublishStatus(t *testing.T, body []byte) publishStatusBody {
	t.Helper()
	var out struct {
		Data publishStatusBody `json:"data"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("decode publish status %s: %v", body, err)
	}
	return out.Data
}

func staticStatusApp(t *testing.T, opts ...func(*httpapi.Deps)) (*fiber.App, *pgxpool.Pool) {
	t.Helper()
	return newApp(t, append([]func(*httpapi.Deps){func(d *httpapi.Deps) {
		d.Settings.DefaultRenderMode = settings.RenderStatic
		d.Settings.StaticBuilds = true
	}}, opts...)...)
}

func insertStatusChange(t *testing.T, pool *pgxpool.Pool, change deploy.Change) {
	t.Helper()
	err := pgx.BeginFunc(t.Context(), pool, func(tx pgx.Tx) error {
		return deploy.RecordPublicChangeTx(t.Context(), tx, []string{"site"}, change)
	})
	if err != nil {
		t.Fatalf("record publish change: %v", err)
	}
}

func queueStaticPublish(t *testing.T, pool *pgxpool.Pool, at time.Time) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), `INSERT INTO river_job (kind, state, args, queue, scheduled_at, max_attempts, priority)
		VALUES ('static_deploy', 'scheduled', '{"reason":"content_changed"}', 'deploy', $1, 5, 1)`, at); err != nil {
		t.Fatalf("queue static publish: %v", err)
	}
}

func TestPublishStatusWaitingCountsOnlyContentChangesNewestFirst(t *testing.T) {
	app, pool := staticStatusApp(t)
	var actor uuid.UUID
	if err := pool.QueryRow(t.Context(), `SELECT id FROM users LIMIT 1`).Scan(&actor); err != nil {
		t.Fatalf("read actor: %v", err)
	}
	insertStatusChange(t, pool, deploy.Change{Kind: deploy.KindPublish, ActorID: &actor, Summary: "Published 'One'"})
	insertStatusChange(t, pool, deploy.Change{Kind: deploy.KindTagsOnly})
	insertStatusChange(t, pool, deploy.Change{Kind: deploy.KindPublish, ActorID: &actor, Summary: "Updated 'Two'"})
	goesLiveAt := time.Now().Add(30 * time.Second).UTC().Truncate(time.Second)
	queueStaticPublish(t, pool, goesLiveAt)

	status, body := request(t, app, http.MethodGet, "/api/v1/admin/publish-status", adminToken, "")
	if status != http.StatusOK {
		t.Fatalf("status = %d body %s, want 200", status, body)
	}
	got := decodePublishStatus(t, body)
	if got.State != "waiting" || got.Count != 2 || got.More != 0 || got.Hidden != 0 {
		t.Fatalf("status = %+v, want waiting for 2 changes with nothing more or hidden", got)
	}
	if got.GoesLiveAt == nil || !got.GoesLiveAt.Equal(goesLiveAt) {
		t.Fatalf("goes_live_at = %v, want %v", got.GoesLiveAt, goesLiveAt)
	}
	if got.Now.IsZero() || time.Since(got.Now).Abs() > 5*time.Second {
		t.Fatalf("now = %v, want the server's current time", got.Now)
	}
	if len(got.Changes) != 2 || got.Changes[0].Summary != "Updated 'Two'" || got.Changes[1].Summary != "Published 'One'" {
		t.Fatalf("changes = %+v, want the two content changes newest first", got.Changes)
	}
	if got.Changes[0].Actor == nil || got.Changes[0].Actor.ID != actor {
		t.Fatalf("first actor = %+v, want %s", got.Changes[0].Actor, actor)
	}
}
