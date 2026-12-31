package httpapi_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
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

func TestPublishStatusPublishingSeparatesChangesThatArriveDuringTheBuild(t *testing.T) {
	app, pool := staticStatusApp(t)
	var actor uuid.UUID
	if err := pool.QueryRow(t.Context(), `SELECT id FROM users LIMIT 1`).Scan(&actor); err != nil {
		t.Fatalf("read actor: %v", err)
	}
	payload := `{
		"tags":[{"tag":"site","changed_at":"2026-01-01T00:00:00Z","since":"2026-01-01T00:00:00Z"}],
		"changes":[
			{"id":1,"kind":"publish","actor_id":"` + actor.String() + `","summary":"Published 'One'","at":"2026-01-01T00:00:00Z"},
			{"id":2,"kind":"publish","actor_id":"` + actor.String() + `","summary":"Updated 'Two'","at":"2026-01-01T00:01:00Z"},
			{"id":3,"kind":"tags_only","summary":"","at":"2026-01-01T00:02:00Z"}
		],"address_purge":false}`
	var runID int64
	if err := pool.QueryRow(t.Context(), `INSERT INTO deploys (status, kind, summary, payload, static_build)
		VALUES ('running', 'publish', 'Updated ''Two'' and 1 more change', $1, true) RETURNING id`, payload).Scan(&runID); err != nil {
		t.Fatalf("insert running publish: %v", err)
	}
	insertStatusChange(t, pool, deploy.Change{Kind: deploy.KindPublish, ActorID: &actor, Summary: "Published 'Three'"})

	status, body := request(t, app, http.MethodGet, "/api/v1/admin/publish-status", adminToken, "")
	if status != http.StatusOK {
		t.Fatalf("status = %d body %s, want 200", status, body)
	}
	got := decodePublishStatus(t, body)
	if got.State != "publishing" || got.Count != 2 || got.More != 1 {
		t.Fatalf("status = %+v, want publishing 2 with 1 more", got)
	}
	if got.RunID == nil || *got.RunID != runID {
		t.Fatalf("run_id = %v, want %d", got.RunID, runID)
	}
	if got.GoesLiveAt != nil {
		t.Fatalf("goes_live_at = %v, want null while publishing", got.GoesLiveAt)
	}
	if len(got.Changes) != 3 || got.Changes[0].Summary != "Published 'Three'" || got.Changes[1].Summary != "Updated 'Two'" || got.Changes[2].Summary != "Published 'One'" {
		t.Fatalf("changes = %+v, want the later change and the build's two changes newest first", got.Changes)
	}
}

func TestPublishStatusFailedWhileItsChangesArePendingAgain(t *testing.T) {
	app, pool := staticStatusApp(t)
	var actor uuid.UUID
	if err := pool.QueryRow(t.Context(), `SELECT id FROM users LIMIT 1`).Scan(&actor); err != nil {
		t.Fatalf("read actor: %v", err)
	}
	insertStatusChange(t, pool, deploy.Change{Kind: deploy.KindPublish, ActorID: &actor, Summary: "Published 'One'"})
	insertStatusChange(t, pool, deploy.Change{Kind: deploy.KindPublish, ActorID: &actor, Summary: "Updated 'Two'"})
	queueStaticPublish(t, pool, time.Now().Add(20*time.Second))
	var runID int64
	if err := pool.QueryRow(t.Context(), `INSERT INTO deploys (status, kind, summary, finished_at, failure_reason, static_build)
		VALUES ('failed', 'publish', 'Updated ''Two'' and 1 more change', now(), 'The build failed', true) RETURNING id`).Scan(&runID); err != nil {
		t.Fatalf("insert failed publish: %v", err)
	}

	status, body := request(t, app, http.MethodGet, "/api/v1/admin/publish-status", adminToken, "")
	if status != http.StatusOK {
		t.Fatalf("status = %d body %s, want 200", status, body)
	}
	got := decodePublishStatus(t, body)
	if got.State != "failed" || got.Count != 2 || got.More != 0 {
		t.Fatalf("status = %+v, want failed for 2 pending changes", got)
	}
	if got.RunID == nil || *got.RunID != runID {
		t.Fatalf("run_id = %v, want failed run %d", got.RunID, runID)
	}
	if got.GoesLiveAt != nil {
		t.Fatalf("goes_live_at = %v, want null while failed", got.GoesLiveAt)
	}
}

func insertFinishedPublish(t *testing.T, pool *pgxpool.Pool, actor uuid.UUID, summary, payload string, skipped bool) int64 {
	t.Helper()
	if payload == "" {
		payload = `{}`
	}
	var id int64
	if err := pool.QueryRow(t.Context(), `INSERT INTO deploys (status, kind, actor_id, summary, payload, finished_at, static_build)
		VALUES ('succeeded', 'publish', $1, $2, $3, now(), true) RETURNING id`, actor, summary, payload).Scan(&id); err != nil {
		t.Fatalf("insert finished publish: %v", err)
	}
	return id
}

func TestPublishStatusHeldCountsTheSkippedUploadsSinceTheLastUpload(t *testing.T) {
	app, pool := staticStatusApp(t)
	var actor uuid.UUID
	if err := pool.QueryRow(t.Context(), `SELECT id FROM users LIMIT 1`).Scan(&actor); err != nil {
		t.Fatalf("read actor: %v", err)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO host_connections (id, kind, token_sealed, auto_publish, enabled)
		VALUES ($1, 'cloudflare', '\\x0102', false, true)`, uuid.New()); err != nil {
		t.Fatalf("connect publishing host: %v", err)
	}
	insertFinishedPublish(t, pool, actor, "Published 'Before'", `{}`, false)
	insertFinishedPublish(t, pool, actor, "Updated 'One' and 1 more change", `{"upload_skipped":true,"changes_count":2}`, true)
	newest := insertFinishedPublish(t, pool, actor, "Published 'Four' and 2 more changes", `{"upload_skipped":true,"changes_count":3}`, true)

	status, body := request(t, app, http.MethodGet, "/api/v1/admin/publish-status", adminToken, "")
	if status != http.StatusOK {
		t.Fatalf("status = %d body %s, want 200", status, body)
	}
	got := decodePublishStatus(t, body)
	if got.State != "held" || got.Count != 5 || got.More != 0 {
		t.Fatalf("status = %+v, want held for 5 changes", got)
	}
	if got.RunID == nil || *got.RunID != newest {
		t.Fatalf("run_id = %v, want newest skipped run %d", got.RunID, newest)
	}
	if len(got.Changes) != 2 || got.Changes[0].Summary != "Published 'Four' and 2 more changes" || got.Changes[1].Summary != "Updated 'One' and 1 more change" {
		t.Fatalf("changes = %+v, want the two skipped runs newest first", got.Changes)
	}
	if got.Changes[0].Actor == nil || got.Changes[0].Actor.ID != actor {
		t.Fatalf("first actor = %+v, want %s", got.Changes[0].Actor, actor)
	}
}

func TestPublishStatusLinksAPublishedEntryByID(t *testing.T) {
	app, _ := staticStatusApp(t)
	status, body := request(t, app, http.MethodPost, "/api/v1/admin/entries", adminToken, `{"type":"post","slug":"linked","lang":"en","title":"Linked"}`)
	if status != http.StatusCreated {
		t.Fatalf("create entry = %d %s, want 201", status, body)
	}
	var created struct {
		Data struct {
			ID uuid.UUID `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &created); err != nil {
		t.Fatalf("decode created entry: %v", err)
	}
	status, body = request(t, app, http.MethodPost, "/api/v1/admin/entries/"+created.Data.ID.String()+"/status", adminToken, `{"status":"published"}`)
	if status != http.StatusOK {
		t.Fatalf("publish entry = %d %s, want 200", status, body)
	}

	status, body = request(t, app, http.MethodGet, "/api/v1/admin/publish-status", adminToken, "")
	if status != http.StatusOK {
		t.Fatalf("status = %d body %s, want 200", status, body)
	}
	got := decodePublishStatus(t, body)
	if len(got.Changes) == 0 || got.Changes[0].EntryID == nil || *got.Changes[0].EntryID != created.Data.ID {
		t.Fatalf("changes = %+v, want the published entry's id first", got.Changes)
	}
}

func insertStatusEntry(t *testing.T, pool *pgxpool.Pool, slug string, author uuid.UUID) uuid.UUID {
	t.Helper()
	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO entries (id, type, slug, lang, translation_group, author_id, title)
		VALUES ($1, 'post', $2, 'en', $3, $4, $5)`, id, slug, uuid.New(), author, "Title "+slug); err != nil {
		t.Fatalf("insert entry: %v", err)
	}
	return id
}

func TestPublishStatusShowsAnAuthorOnlyTheirOwnChanges(t *testing.T) {
	app, pool := staticStatusApp(t)
	store := auth.NewStore(pool)
	authorUser, err := store.CreateUser(t.Context(), uuid.NewString()+"@example.test", "Writer", auth.RoleAuthor)
	if err != nil {
		t.Fatalf("create author: %v", err)
	}
	adminUser, err := store.CreateUser(t.Context(), uuid.NewString()+"@example.test", "Admin", auth.RoleAdministrator)
	if err != nil {
		t.Fatalf("create administrator: %v", err)
	}
	ownEntry := insertStatusEntry(t, pool, "own", authorUser.ID)
	otherEntry := insertStatusEntry(t, pool, "secret", adminUser.ID)
	insertStatusChange(t, pool, deploy.Change{Kind: deploy.KindPublish, ActorID: &adminUser.ID, Summary: "Published 'Secret'", EntryID: &otherEntry})
	insertStatusChange(t, pool, deploy.Change{Kind: deploy.KindPublish, ActorID: &authorUser.ID, Summary: "Published 'Mine'", EntryID: &ownEntry})
	authorToken, _, err := store.CreateToken(t.Context(), authorUser.ID, "test", nil)
	if err != nil {
		t.Fatalf("create author token: %v", err)
	}

	status, body := request(t, app, http.MethodGet, "/api/v1/admin/publish-status", authorToken, "")
	if status != http.StatusOK {
		t.Fatalf("status = %d body %s, want 200", status, body)
	}
	got := decodePublishStatus(t, body)
	if got.Count != 2 || got.Hidden != 1 {
		t.Fatalf("status = %+v, want 2 changes with 1 hidden", got)
	}
	if len(got.Changes) != 1 || got.Changes[0].Summary != "Published 'Mine'" {
		t.Fatalf("changes = %+v, want only the author's change", got.Changes)
	}
	if got.Changes[0].EntryID == nil || *got.Changes[0].EntryID != ownEntry {
		t.Fatalf("own entry id = %v, want %s", got.Changes[0].EntryID, ownEntry)
	}
	if strings.Contains(string(body), "Secret") || strings.Contains(string(body), otherEntry.String()) || strings.Contains(string(body), "Admin") {
		t.Fatalf("answer leaks the other change: %s", body)
	}
}
