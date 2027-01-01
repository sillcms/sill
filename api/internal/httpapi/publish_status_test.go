package httpapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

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
	nextTry := time.Now().Add(20 * time.Second).UTC().Truncate(time.Second)
	queueStaticPublish(t, pool, nextTry)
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
	if got.GoesLiveAt == nil || !got.GoesLiveAt.Equal(nextTry) {
		t.Fatalf("goes_live_at = %v, want the next try at %v", got.GoesLiveAt, nextTry)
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

func TestPublishStatusReadsOnlyTheSkippedRunAfterTheUpload(t *testing.T) {
	app, pool := staticStatusApp(t, uploadsConfigured)
	var actor uuid.UUID
	if err := pool.QueryRow(t.Context(), `SELECT id FROM users LIMIT 1`).Scan(&actor); err != nil {
		t.Fatalf("read actor: %v", err)
	}
	connectStatusHost(t, pool, false)
	first := insertFinishedPublish(t, pool, actor, "Published 'Before one'", skippedPayload(heldChange(actor, "Published 'Before one'")), true)
	second := insertFinishedPublish(t, pool, actor, "Published 'Before two'", skippedPayload(heldChange(actor, "Published 'Before two'")), true)
	insertStatusChange(t, pool, deploy.Change{Kind: deploy.KindPublish, ActorID: &actor, Summary: "Published 'Uploaded'"})
	worker := deploy.NewWorker(pool, deploy.Settings{Debounce: time.Millisecond}, deploy.PublisherFunc(func(context.Context, deploy.PublishEvent) error { return nil }))
	if err := worker.Work(t.Context(), &river.Job[deploy.StaticDeployArgs]{Args: deploy.StaticDeployArgs{Reason: "content_changed"}}); err != nil {
		t.Fatalf("run the upload: %v", err)
	}
	var stillHeld int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM deploys WHERE id = ANY($1) AND payload ? 'held'`, []int64{first, second}).Scan(&stillHeld); err != nil {
		t.Fatalf("count held payloads: %v", err)
	}
	if stillHeld != 0 {
		t.Fatalf("%d earlier runs still hold their changes after the upload, want none", stillHeld)
	}

	newest := insertFinishedPublish(t, pool, actor, "Published 'After'", skippedPayload(heldChange(actor, "Published 'After'")), true)
	got := statusOf(t, app)
	if got.State != "held" || got.Count != 1 || len(got.Changes) != 1 || got.Changes[0].Summary != "Published 'After'" {
		t.Fatalf("status = %+v, want only the new run's one held change", got)
	}
	if got.RunID == nil || *got.RunID != newest {
		t.Fatalf("run_id = %v, want the new skipped run %d", got.RunID, newest)
	}
}

func TestPublishStatusStaysHeldAfterAnAddressPurgeWithNothingLeft(t *testing.T) {
	app, pool := staticStatusApp(t, uploadsConfigured)
	var actor uuid.UUID
	if err := pool.QueryRow(t.Context(), `SELECT id FROM users LIMIT 1`).Scan(&actor); err != nil {
		t.Fatalf("read actor: %v", err)
	}
	connectStatusHost(t, pool, false)
	insertFinishedPublish(t, pool, actor, "Published 'Waiting'", skippedPayload(heldChange(actor, "Published 'Waiting'")), true)
	worker := deploy.NewWorker(pool, deploy.Settings{Debounce: time.Millisecond}, deploy.PublisherFunc(func(context.Context, deploy.PublishEvent) error { return nil }))
	if err := worker.Work(t.Context(), &river.Job[deploy.StaticDeployArgs]{Args: deploy.StaticDeployArgs{Reason: "content_changed", AddressPurge: true}}); err != nil {
		t.Fatalf("run the address purge: %v", err)
	}
	var kind, summary string
	if err := pool.QueryRow(t.Context(), `SELECT kind, summary FROM deploys ORDER BY id DESC LIMIT 1`).Scan(&kind, &summary); err != nil {
		t.Fatalf("read the run: %v", err)
	}
	if kind != deploy.KindCachePurge || summary != "Purged single addresses" {
		t.Errorf("run = %q %q, want an address purge", kind, summary)
	}
	got := statusOf(t, app)
	if got.State != "held" || got.Count != 1 || len(got.Changes) != 1 || got.Changes[0].Summary != "Published 'Waiting'" {
		t.Fatalf("status = %+v, want the one update that is not uploaded yet", got)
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

func TestPublishStatusFollowsRunAndTokenPermissions(t *testing.T) {
	app, pool := staticStatusApp(t)
	store := auth.NewStore(pool)
	adminUser, err := store.CreateUser(t.Context(), uuid.NewString()+"@example.test", "Admin", auth.RoleAdministrator)
	if err != nil {
		t.Fatalf("create administrator: %v", err)
	}
	editorUser, err := store.CreateUser(t.Context(), uuid.NewString()+"@example.test", "Editor", auth.RoleEditor)
	if err != nil {
		t.Fatalf("create editor: %v", err)
	}
	insertStatusChange(t, pool, deploy.Change{Kind: deploy.KindPublish, ActorID: &adminUser.ID, Summary: "Published 'Admin piece'"})
	insertStatusChange(t, pool, deploy.Change{Kind: deploy.KindPublish, ActorID: &editorUser.ID, Summary: "Published 'Editor piece'"})

	editorToken, _, err := store.CreateToken(t.Context(), editorUser.ID, "test", nil)
	if err != nil {
		t.Fatalf("create editor token: %v", err)
	}
	role, err := store.CreateRole(t.Context(), &auth.User{Role: auth.RoleAdministrator}, auth.RoleInput{Label: "Publisher", Capabilities: []auth.Capability{auth.CapDeploysRun}}, "")
	if err != nil {
		t.Fatalf("create custom role: %v", err)
	}
	customUser, err := store.CreateUser(t.Context(), uuid.NewString()+"@example.test", "Publisher", role.Key)
	if err != nil {
		t.Fatalf("create custom user: %v", err)
	}
	customToken, _, err := store.CreateToken(t.Context(), customUser.ID, "test", nil)
	if err != nil {
		t.Fatalf("create custom token: %v", err)
	}
	scopedToken, _, err := store.IssueToken(t.Context(), adminUser.ID, auth.Credential{}, auth.NewToken{Name: "scoped", Scopes: []string{string(auth.CapEntriesRead)}})
	if err != nil {
		t.Fatalf("create scoped token: %v", err)
	}
	noReadToken, _, err := store.IssueToken(t.Context(), adminUser.ID, auth.Credential{}, auth.NewToken{Name: "no-read", Scopes: []string{string(auth.CapUsersManage)}})
	if err != nil {
		t.Fatalf("create token without entries read: %v", err)
	}

	for _, tc := range []struct {
		name          string
		token         string
		wantStatus    int
		wantSummaries []string
		wantHidden    int
	}{
		{name: "administrator", token: adminToken, wantStatus: http.StatusOK, wantSummaries: []string{"Published 'Editor piece'", "Published 'Admin piece'"}},
		{name: "editor", token: editorToken, wantStatus: http.StatusOK, wantSummaries: []string{"Published 'Editor piece'", "Published 'Admin piece'"}},
		{name: "custom run role blanked", token: customToken, wantStatus: http.StatusOK, wantSummaries: []string{"", ""}},
		{name: "scoped token", token: scopedToken, wantStatus: http.StatusOK, wantSummaries: []string{""}, wantHidden: 1},
		{name: "without entries read", token: noReadToken, wantStatus: http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, body := request(t, app, http.MethodGet, "/api/v1/admin/publish-status", tc.token, "")
			if status != tc.wantStatus {
				t.Fatalf("status = %d body %s, want %d", status, body, tc.wantStatus)
			}
			if tc.wantStatus != http.StatusOK {
				return
			}
			got := decodePublishStatus(t, body)
			summaries := []string{}
			for _, change := range got.Changes {
				summaries = append(summaries, change.Summary)
			}
			if !reflect.DeepEqual(summaries, tc.wantSummaries) || got.Hidden != tc.wantHidden {
				t.Fatalf("summaries = %v hidden %d, want %v hidden %d", summaries, got.Hidden, tc.wantSummaries, tc.wantHidden)
			}
		})
	}
}

func TestPublishStatusIsIdleOnALiveSite(t *testing.T) {
	app, pool := newApp(t)
	insertStatusChange(t, pool, deploy.Change{Kind: deploy.KindPublish, Summary: "Published 'Live'"})

	status, body := request(t, app, http.MethodGet, "/api/v1/admin/publish-status", adminToken, "")
	if status != http.StatusOK {
		t.Fatalf("status = %d body %s, want 200", status, body)
	}
	got := decodePublishStatus(t, body)
	if got.State != "idle" || got.Count != 0 || got.More != 0 || len(got.Changes) != 0 || got.Hidden != 0 || got.RunID != nil {
		t.Fatalf("live site status = %+v, want idle with nothing about changes", got)
	}
}

func TestPublishStatusDoesNotCountAsSessionActivity(t *testing.T) {
	app, pool := staticStatusApp(t)
	userID, _, session := passwordUser(t, app, pool, auth.RoleEditor)
	before := time.Now().Add(-30 * time.Minute).UTC().Truncate(time.Microsecond)
	if _, err := pool.Exec(t.Context(), `UPDATE admin_sessions SET last_seen_at = $1 WHERE user_id = $2`, before, userID); err != nil {
		t.Fatalf("set last_seen_at: %v", err)
	}
	status, body := cookieCall(t, app, http.MethodGet, "/api/v1/admin/publish-status", session, "")
	if status != http.StatusOK {
		t.Fatalf("status = %d body %s, want 200", status, body)
	}
	var after time.Time
	if err := pool.QueryRow(t.Context(), `SELECT last_seen_at FROM admin_sessions WHERE user_id = $1`, userID).Scan(&after); err != nil {
		t.Fatalf("read last_seen_at: %v", err)
	}
	if !after.Equal(before) {
		t.Fatalf("last_seen_at moved from %v to %v on a passive poll", before, after)
	}
}

func TestPublishStatusWaitingNamesTheLastRun(t *testing.T) {
	app, pool := staticStatusApp(t)
	var actor uuid.UUID
	if err := pool.QueryRow(t.Context(), `SELECT id FROM users LIMIT 1`).Scan(&actor); err != nil {
		t.Fatalf("read actor: %v", err)
	}
	last := insertFinishedPublish(t, pool, actor, "Published 'Before'", `{}`, false)
	insertStatusChange(t, pool, deploy.Change{Kind: deploy.KindPublish, ActorID: &actor, Summary: "Published 'Next'"})
	queueStaticPublish(t, pool, time.Now().Add(30*time.Second))

	status, body := request(t, app, http.MethodGet, "/api/v1/admin/publish-status", adminToken, "")
	if status != http.StatusOK {
		t.Fatalf("status = %d body %s, want 200", status, body)
	}
	got := decodePublishStatus(t, body)
	if got.State != "waiting" || got.RunID == nil || *got.RunID != last {
		t.Fatalf("status = %+v, want waiting with last run %d", got, last)
	}
}

func statusOf(t *testing.T, app *fiber.App) publishStatusBody {
	t.Helper()
	status, body := request(t, app, http.MethodGet, "/api/v1/admin/publish-status", adminToken, "")
	if status != http.StatusOK {
		t.Fatalf("status = %d body %s, want 200", status, body)
	}
	return decodePublishStatus(t, body)
}

func connectStatusHost(t *testing.T, pool *pgxpool.Pool, autoPublish bool) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), `INSERT INTO host_connections (id, kind, token_sealed, auto_publish, enabled)
		VALUES ($1, 'cloudflare', '\x0102', $2, true)`, uuid.New(), autoPublish); err != nil {
		t.Fatalf("connect publishing host: %v", err)
	}
}

func TestPublishStatusDoesNotCountPublishNowAsAnUpdate(t *testing.T) {
	app, pool := staticStatusApp(t)
	insertStatusChange(t, pool, deploy.Change{Kind: deploy.KindRepublish, Summary: "Republished the site"})
	if got := statusOf(t, app); got.State != "waiting" || got.Count != 0 || len(got.Changes) != 0 || got.Hidden != 0 {
		t.Fatalf("status = %+v, want waiting without an update", got)
	}
	insertStatusChange(t, pool, deploy.Change{Kind: deploy.KindPublish, Summary: "Published 'One'"})
	if got := statusOf(t, app); got.State != "waiting" || got.Count != 1 || len(got.Changes) != 1 {
		t.Fatalf("status = %+v, want waiting for 1 update", got)
	}
}

// uploadsConfigured is a server whose publishes go to the connected host.
func uploadsConfigured(d *httpapi.Deps) { d.PublishingUploadsConfigured = true }

func TestPublishStatusHoldsChangesAtOnceWhileAutomaticPublishingIsOff(t *testing.T) {
	app, pool := staticStatusApp(t, uploadsConfigured)
	connectStatusHost(t, pool, false)
	insertStatusChange(t, pool, deploy.Change{Kind: deploy.KindPublish, Summary: "Published 'One'"})
	queueStaticPublish(t, pool, time.Now().Add(30*time.Second))
	if got := statusOf(t, app); got.State != "held" || got.Count != 1 || got.GoesLiveAt != nil {
		t.Fatalf("status = %+v, want 1 held change and no time", got)
	}
}

func TestPublishStatusHeldChangesGoLiveWithTheNextUpload(t *testing.T) {
	for _, tc := range []struct {
		name        string
		autoPublish bool
		next        deploy.Change
		want        int
	}{
		{name: "Publish now", next: deploy.Change{Kind: deploy.KindRepublish, Summary: "Republished the site"}, want: 5},
		{name: "a change with automatic publishing on", autoPublish: true, next: deploy.Change{Kind: deploy.KindPublish, Summary: "Published 'Six'"}, want: 6},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, pool := staticStatusApp(t, uploadsConfigured)
			var actor uuid.UUID
			if err := pool.QueryRow(t.Context(), `SELECT id FROM users LIMIT 1`).Scan(&actor); err != nil {
				t.Fatalf("read actor: %v", err)
			}
			connectStatusHost(t, pool, tc.autoPublish)
			insertFinishedPublish(t, pool, actor, "Updated 'One' and 4 more changes", `{"upload_skipped":true,"changes_count":5}`, true)
			if got := statusOf(t, app); got.State != "held" || got.Count != 5 {
				t.Fatalf("status = %+v, want 5 held changes", got)
			}
			insertStatusChange(t, pool, tc.next)
			goesLiveAt := time.Now().Add(30 * time.Second).UTC().Truncate(time.Second)
			queueStaticPublish(t, pool, goesLiveAt)
			got := statusOf(t, app)
			if got.State != "waiting" || got.Count != tc.want || got.GoesLiveAt == nil || !got.GoesLiveAt.Equal(goesLiveAt) {
				t.Fatalf("status = %+v, want %d waiting for %v", got, tc.want, goesLiveAt)
			}
		})
	}
}

// skippedPayload is what a finished run keeps when its upload was skipped.
func skippedPayload(changes ...string) string {
	return fmt.Sprintf(`{"upload_skipped":true,"changes_count":%d,"held":[%s]}`, len(changes), strings.Join(changes, ","))
}

func heldChange(actor uuid.UUID, summary string) string {
	return fmt.Sprintf(`{"id":1,"kind":"publish","actor_id":%q,"summary":%q,"at":"2026-01-01T00:00:00Z"}`, actor, summary)
}

func insertRunningPublish(t *testing.T, pool *pgxpool.Pool, kind, changes string) int64 {
	t.Helper()
	var id int64
	if err := pool.QueryRow(t.Context(), `INSERT INTO deploys (status, kind, payload, static_build)
		VALUES ('running', $1, $2::jsonb, true) RETURNING id`, kind, `{"tags":[],"changes":[`+changes+`],"address_purge":false}`).Scan(&id); err != nil {
		t.Fatalf("insert running publish: %v", err)
	}
	return id
}

func TestPublishStatusKeepsHeldChangesThroughAPublishByHandAndItsFailure(t *testing.T) {
	app, pool := staticStatusApp(t, uploadsConfigured)
	var actor uuid.UUID
	if err := pool.QueryRow(t.Context(), `SELECT id FROM users LIMIT 1`).Scan(&actor); err != nil {
		t.Fatalf("read actor: %v", err)
	}
	connectStatusHost(t, pool, false)
	insertFinishedPublish(t, pool, actor, "Published 'Two' and 1 more change", skippedPayload(heldChange(actor, "Published 'One'"), heldChange(actor, "Published 'Two'")), true)
	run := insertRunningPublish(t, pool, "republish", `{"id":9,"kind":"republish","summary":"Republished the site","at":"2026-01-02T00:00:00Z"}`)
	if got := statusOf(t, app); got.State != "publishing" || got.Count != 2 || len(got.Changes) != 2 {
		t.Fatalf("status = %+v, want publishing the 2 held changes", got)
	}

	if _, err := pool.Exec(t.Context(), `UPDATE deploys SET status = 'failed', payload = NULL, finished_at = now() WHERE id = $1`, run); err != nil {
		t.Fatalf("fail the run: %v", err)
	}
	insertStatusChange(t, pool, deploy.Change{Kind: deploy.KindRepublish, Summary: "Republished the site"})
	if got := statusOf(t, app); got.State != "failed" || got.Count != 2 || len(got.Changes) != 2 {
		t.Fatalf("status = %+v, want 2 changes that are not live", got)
	}

	insertFinishedPublish(t, pool, actor, "Republished the site", `{}`, false)
	if _, err := pool.Exec(t.Context(), `DELETE FROM pending_publish_changes`); err != nil {
		t.Fatalf("drain the retry: %v", err)
	}
	if got := statusOf(t, app); got.State != "idle" || got.Count != 0 {
		t.Fatalf("status = %+v, want idle after the upload", got)
	}
}

func TestPublishStatusKeepsHoldingWhileABuildThatIsNotUploadedRuns(t *testing.T) {
	app, pool := staticStatusApp(t, uploadsConfigured)
	var actor uuid.UUID
	if err := pool.QueryRow(t.Context(), `SELECT id FROM users LIMIT 1`).Scan(&actor); err != nil {
		t.Fatalf("read actor: %v", err)
	}
	connectStatusHost(t, pool, false)
	insertFinishedPublish(t, pool, actor, "Published 'One'", skippedPayload(heldChange(actor, "Published 'One'")), true)
	run := insertRunningPublish(t, pool, "publish", heldChange(actor, "Published 'Two'"))
	insertStatusChange(t, pool, deploy.Change{Kind: deploy.KindPublish, ActorID: &actor, Summary: "Published 'Three'"})
	if got := statusOf(t, app); got.State != "held" || got.Count != 3 || got.More != 0 || len(got.Changes) != 3 {
		t.Fatalf("status = %+v, want 3 held changes", got)
	} else if got.RunID == nil || *got.RunID != run {
		t.Fatalf("run_id = %v, want the running build %d", got.RunID, run)
	}
}

func TestPublishStatusShowsAnAuthorTheirOwnHeldChanges(t *testing.T) {
	app, pool := staticStatusApp(t, uploadsConfigured)
	store := auth.NewStore(pool)
	alice, err := store.CreateUser(t.Context(), uuid.NewString()+"@example.test", "Alice", auth.RoleAuthor)
	if err != nil {
		t.Fatalf("create Alice: %v", err)
	}
	bob, err := store.CreateUser(t.Context(), uuid.NewString()+"@example.test", "Bob", auth.RoleAuthor)
	if err != nil {
		t.Fatalf("create Bob: %v", err)
	}
	connectStatusHost(t, pool, false)
	insertFinishedPublish(t, pool, bob.ID, "Published 'By Bob' and 1 more change", skippedPayload(heldChange(alice.ID, "Published 'By Alice'"), heldChange(bob.ID, "Published 'By Bob'")), true)
	for _, tc := range []struct {
		user auth.User
		want string
	}{{alice, "Published 'By Alice'"}, {bob, "Published 'By Bob'"}} {
		token, _, err := store.CreateToken(t.Context(), tc.user.ID, "test", nil)
		if err != nil {
			t.Fatalf("create token: %v", err)
		}
		status, body := request(t, app, http.MethodGet, "/api/v1/admin/publish-status", token, "")
		if status != http.StatusOK {
			t.Fatalf("status = %d body %s, want 200", status, body)
		}
		got := decodePublishStatus(t, body)
		if got.Count != 2 || got.Hidden != 1 || len(got.Changes) != 1 || got.Changes[0].Summary != tc.want {
			t.Fatalf("%s sees %+v, want only %q and 1 hidden", tc.user.Name, got, tc.want)
		}
	}
}

func TestPublishStatusCountsUploadsSkippedBeforeTheUpgrade(t *testing.T) {
	app, pool := staticStatusApp(t, uploadsConfigured)
	var actor uuid.UUID
	if err := pool.QueryRow(t.Context(), `SELECT id FROM users LIMIT 1`).Scan(&actor); err != nil {
		t.Fatalf("read actor: %v", err)
	}
	connectStatusHost(t, pool, false)
	insertFinishedPublish(t, pool, actor, "Updated the menu", `{"upload_skipped":true}`, true)
	insertFinishedPublish(t, pool, actor, "Published 'B' and 1 more change", `{"upload_skipped":true,"entry_ids":["`+uuid.NewString()+`","`+uuid.NewString()+`"]}`, true)
	if got := statusOf(t, app); got.State != "held" || got.Count != 3 || len(got.Changes) != 2 {
		t.Fatalf("status = %+v, want 3 held changes in 2 runs", got)
	}
}

func TestPublishStatusReadsOneMomentWhileAPublishStarts(t *testing.T) {
	app, pool := staticStatusApp(t)
	insertStatusChange(t, pool, deploy.Change{Kind: deploy.KindPublish, Summary: "Published 'One'"})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		for ctx.Err() == nil {
			err := pgx.BeginFunc(context.Background(), pool, func(tx pgx.Tx) error {
				if _, err := tx.Exec(context.Background(), `DELETE FROM pending_publish_changes`); err != nil {
					return err
				}
				_, err := tx.Exec(context.Background(), `INSERT INTO deploys (status, kind, payload, static_build)
					VALUES ('running', 'publish', '{"changes":[{"id":1,"kind":"publish","summary":"Published ''One''","at":"2026-01-01T00:00:00Z"}]}', true)`)
				return err
			})
			if err == nil {
				err = pgx.BeginFunc(context.Background(), pool, func(tx pgx.Tx) error {
					if _, err := tx.Exec(context.Background(), `DELETE FROM deploys`); err != nil {
						return err
					}
					_, err := tx.Exec(context.Background(), `INSERT INTO pending_publish_changes (kind, summary) VALUES ('publish', 'Published ''One''')`)
					return err
				})
			}
			if err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	for range 300 {
		got := statusOf(t, app)
		if got.Count+got.More != 1 || got.State == "idle" {
			cancel()
			t.Fatalf("status = %+v, want exactly the 1 change at any moment (mover: %v)", got, <-done)
		}
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("move the change: %v", err)
	}
}

func TestPublishStatusListsAnAuthorsOwnHeldChangeBehindManyOthers(t *testing.T) {
	app, pool := staticStatusApp(t, uploadsConfigured)
	store := auth.NewStore(pool)
	alice, err := store.CreateUser(t.Context(), uuid.NewString()+"@example.test", "Alice", auth.RoleAuthor)
	if err != nil {
		t.Fatalf("create Alice: %v", err)
	}
	bob, err := store.CreateUser(t.Context(), uuid.NewString()+"@example.test", "Bob", auth.RoleAuthor)
	if err != nil {
		t.Fatalf("create Bob: %v", err)
	}
	connectStatusHost(t, pool, false)
	changes := []string{heldChange(alice.ID, "Published 'By Alice'")}
	for range 55 {
		changes = append(changes, heldChange(bob.ID, "Published 'By Bob'"))
	}
	insertFinishedPublish(t, pool, bob.ID, "Published 'By Bob' and 55 more changes", skippedPayload(changes...), true)
	for range 55 {
		insertFinishedPublish(t, pool, bob.ID, "Published 'By Bob'", skippedPayload(heldChange(bob.ID, "Published 'By Bob'")), true)
	}
	for _, tc := range []struct {
		user                 auth.User
		wantListed, wantHide int
	}{{alice, 1, 110}, {bob, 50, 1}} {
		token, _, err := store.CreateToken(t.Context(), tc.user.ID, "test", nil)
		if err != nil {
			t.Fatalf("create token: %v", err)
		}
		status, body := request(t, app, http.MethodGet, "/api/v1/admin/publish-status", token, "")
		if status != http.StatusOK {
			t.Fatalf("status = %d body %s, want 200", status, body)
		}
		got := decodePublishStatus(t, body)
		if got.Count != 111 || len(got.Changes) != tc.wantListed || got.Hidden != tc.wantHide {
			t.Fatalf("%s: count %d listed %d hidden %d, want 111, %d and %d", tc.user.Name, got.Count, len(got.Changes), got.Hidden, tc.wantListed, tc.wantHide)
		}
	}
}

func TestPublishStatusNamesARunningBuildThatIsNotUploadedAsTheOnlyRun(t *testing.T) {
	app, pool := staticStatusApp(t, uploadsConfigured)
	connectStatusHost(t, pool, false)
	run := insertRunningPublish(t, pool, "publish", `{"id":1,"kind":"publish","summary":"Published 'One'","at":"2026-01-01T00:00:00Z"}`)
	if got := statusOf(t, app); got.State != "held" || got.RunID == nil || *got.RunID != run {
		t.Fatalf("status = %+v, want held with the running build %d", got, run)
	}
}

func TestPublishStatusNamesOnlyWhatAScopedTokenMayOpen(t *testing.T) {
	app, pool := staticStatusApp(t, uploadsConfigured)
	store := auth.NewStore(pool)
	owner, err := store.CreateUser(t.Context(), uuid.NewString()+"@example.test", "Owner", auth.RoleAdministrator)
	if err != nil {
		t.Fatalf("create owner: %v", err)
	}
	writer, err := store.CreateUser(t.Context(), uuid.NewString()+"@example.test", "Writer", auth.RoleAuthor)
	if err != nil {
		t.Fatalf("create writer: %v", err)
	}
	connectStatusHost(t, pool, false)
	own := insertStatusEntry(t, pool, "own", owner.ID)
	foreign := insertStatusEntry(t, pool, "foreign", writer.ID)
	insertFinishedPublish(t, pool, owner.ID, "Created redirect '/held/'", skippedPayload(heldChange(owner.ID, "Created redirect '/held/'")), true)
	insertStatusChange(t, pool, deploy.Change{Kind: deploy.KindPublish, ActorID: &owner.ID, Summary: "Created redirect '/project-x/'"})
	insertStatusChange(t, pool, deploy.Change{Kind: deploy.KindPublish, ActorID: &owner.ID, Summary: "Published 'Foreign'", EntryID: &foreign})
	insertStatusChange(t, pool, deploy.Change{Kind: deploy.KindPublish, ActorID: &owner.ID, Summary: "Published 'Own'", EntryID: &own})

	for _, tc := range []struct {
		name   string
		scopes []string
		want   []string
	}{
		{"entries:read", []string{string(auth.CapEntriesRead)}, []string{"Published 'Own'"}},
		{"entries:read and edit any", []string{string(auth.CapEntriesRead), string(auth.CapEntriesEditAny)}, []string{"Published 'Foreign'", "Published 'Own'"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			token, _, err := store.IssueToken(t.Context(), owner.ID, auth.Credential{}, auth.NewToken{Name: "scoped", Scopes: tc.scopes})
			if err != nil {
				t.Fatalf("create token: %v", err)
			}
			status, body := request(t, app, http.MethodGet, "/api/v1/admin/publish-status", token, "")
			if status != http.StatusOK {
				t.Fatalf("status = %d body %s, want 200", status, body)
			}
			got := decodePublishStatus(t, body)
			named := []string{}
			for _, change := range got.Changes {
				if change.Summary != "" {
					named = append(named, change.Summary)
				}
			}
			slices.Sort(named)
			if len(got.Changes) != 4 || got.Hidden != 0 || !slices.Equal(named, tc.want) {
				t.Fatalf("listed %d hidden %d named %q, want 4, 0 and %q", len(got.Changes), got.Hidden, named, tc.want)
			}
		})
	}
}

// Run again only queues a job. Until the worker starts it, the status says that
// a publish is on its way, also after a failure.
func TestPublishStatusWaitsForAQueuedRetry(t *testing.T) {
	for _, tc := range []struct {
		status string
		opts   []func(*httpapi.Deps)
	}{{status: "succeeded"}, {status: "failed"}, {status: "succeeded", opts: []func(*httpapi.Deps){uploadsConfigured}}} {
		t.Run(fmt.Sprintf("%s, %d options", tc.status, len(tc.opts)), func(t *testing.T) {
			app, pool := staticStatusApp(t, tc.opts...)
			if tc.opts != nil {
				connectStatusHost(t, pool, false)
			}
			var actor uuid.UUID
			if err := pool.QueryRow(t.Context(), `SELECT id FROM users LIMIT 1`).Scan(&actor); err != nil {
				t.Fatalf("read actor: %v", err)
			}
			run := insertFinishedPublish(t, pool, actor, "Published 'One'", `{}`, false)
			if _, err := pool.Exec(t.Context(), `UPDATE deploys SET status = $2 WHERE id = $1`, run, tc.status); err != nil {
				t.Fatalf("set the run's outcome: %v", err)
			}
			if got := statusOf(t, app); got.State != "idle" {
				t.Fatalf("status before the retry = %+v, want idle", got)
			}
			if status, raw := request(t, app, http.MethodPost, fmt.Sprintf("/api/v1/admin/deploys/%d/retry", run), adminToken, ""); status != fiber.StatusAccepted {
				t.Fatalf("retry = %d %s", status, raw)
			}
			if got := statusOf(t, app); got.State != "waiting" || got.Count != 0 || got.GoesLiveAt == nil {
				t.Fatalf("status = %+v, want waiting with a start time", got)
			}

			// The worker starts it: the retry's own run, which carries no changes.
			var job int64
			if err := pool.QueryRow(t.Context(), `UPDATE river_job SET state = 'running', attempt = 1, attempted_at = now() WHERE args->'retry' IS NOT NULL RETURNING id`).Scan(&job); err != nil {
				t.Fatalf("start the job: %v", err)
			}
			started := insertRunningPublish(t, pool, "publish", "")
			if _, err := pool.Exec(t.Context(), `UPDATE deploys SET job_id = $2 WHERE id = $1`, started, job); err != nil {
				t.Fatalf("link the run: %v", err)
			}
			if got := statusOf(t, app); got.State != "publishing" || got.RunID == nil || *got.RunID != started {
				t.Fatalf("status = %+v, want publishing run %d", got, started)
			}

			// It failed, and River tries it again later.
			if _, err := pool.Exec(t.Context(), `UPDATE deploys SET status = 'failed', payload = NULL, finished_at = now() WHERE id = $1`, started); err != nil {
				t.Fatalf("fail the run: %v", err)
			}
			if got := statusOf(t, app); got.State != "idle" {
				t.Fatalf("status = %+v, want idle while the job ends", got)
			}
			if _, err := pool.Exec(t.Context(), `UPDATE river_job SET state = 'retryable', scheduled_at = now() + interval '1 minute' WHERE id = $1`, job); err != nil {
				t.Fatalf("retry the job: %v", err)
			}
			if got := statusOf(t, app); got.State != "failed" || got.GoesLiveAt == nil {
				t.Fatalf("status = %+v, want failed with the next try", got)
			}

			// Its time came, and no worker is free yet.
			if _, err := pool.Exec(t.Context(), `UPDATE river_job SET state = 'available', scheduled_at = now() WHERE id = $1`, job); err != nil {
				t.Fatalf("make the job available: %v", err)
			}
			if got := statusOf(t, app); got.State != "failed" || got.GoesLiveAt == nil {
				t.Fatalf("status = %+v, want failed until the next try starts", got)
			}
		})
	}
}
