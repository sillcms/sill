package httpapi

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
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
	"gocms/api/internal/deploy"
	"gocms/api/internal/languages"
	"gocms/api/internal/media"
	"gocms/api/internal/menus"
	"gocms/api/internal/redirects"
	"gocms/api/internal/settings"
	"gocms/api/internal/storage"
	"gocms/api/internal/terms"
	"gocms/api/internal/testdb"
)

type deployNamesFixture struct {
	app    *fiber.App
	pool   *pgxpool.Pool
	driver storage.Driver
	notify deploy.PublicChangeNotifier
	editor *auth.User
	// editorTok and adminTok are bearer tokens.
	editorTok, adminTok string
}

// newDeployNamesApp wires every store that changes the public site to the real
// deploy notifier, so a request's run shows what the history would.
func newDeployNamesApp(t *testing.T) deployNamesFixture {
	t.Helper()
	pool := testdb.Open(t)
	ctx := t.Context()
	jobs, err := river.NewClient[pgx.Tx](riverpgxv5.New(pool), &river.Config{})
	if err != nil {
		t.Fatalf("river client: %v", err)
	}
	notifier := deploy.NewNotifier(jobs, deploy.Settings{Debounce: 5 * time.Second})
	driver, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatalf("media storage: %v", err)
	}
	authStore := auth.NewStore(pool)
	settingsStore := settings.NewStore(pool, notifier)
	app := New(Deps{
		Pool:          pool,
		Auth:          authStore,
		MediaMaxBytes: 64 << 10,
		Deploys:       notifier,
		Settings:      settingsStore,
		SiteSettings:  settingsStore,
		Menus:         menus.NewStore(pool, notifier),
		Media:         media.NewStore(pool, driver, notifier, jobs),
		Terms:         terms.NewStore(pool, notifier),
		Redirects:     redirects.NewStore(pool, notifier),
		Languages:     languages.NewStore(pool, notifier),
	})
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
	return deployNamesFixture{app: app, pool: pool, driver: driver, notify: notifier, editor: &editor, editorTok: editorTok, adminTok: adminTok}
}

// runs works the queued publish and returns the history, newest first.
func (f deployNamesFixture) runs(t *testing.T) []deploy.Run {
	t.Helper()
	worker := deploy.NewWorker(f.pool, deploy.Settings{Debounce: time.Millisecond},
		deploy.PublisherFunc(func(context.Context, deploy.PublishEvent) error { return nil }))
	if err := worker.Work(t.Context(), &river.Job[deploy.StaticDeployArgs]{Args: deploy.StaticDeployArgs{Reason: "content_changed"}}); err != nil {
		t.Fatalf("deploy worker: %v", err)
	}
	status, raw := apiRequest(t, f.app, http.MethodGet, "/api/v1/admin/deploys", f.adminTok, nil)
	if status != fiber.StatusOK {
		t.Fatalf("GET /deploys = %d %s, want 200", status, raw)
	}
	return decodeData[[]deploy.Run](t, raw)
}

// onlyRun fails unless the history holds one run, and returns it.
func (f deployNamesFixture) onlyRun(t *testing.T) deploy.Run {
	t.Helper()
	runs := f.runs(t)
	if len(runs) != 1 {
		t.Fatalf("deploy runs = %+v, want exactly one", runs)
	}
	return runs[0]
}

func wantRun(t *testing.T, run deploy.Run, actor, summary string) {
	t.Helper()
	got := "<none>"
	if run.Actor != nil {
		got = run.Actor.Name
	}
	if got != actor || run.Summary != summary {
		t.Fatalf("run = actor %s, summary %q; want actor %s, summary %q", got, run.Summary, actor, summary)
	}
}

func TestMenuPutNamesTheEditorAndTheMenu(t *testing.T) {
	f := newDeployNamesApp(t)
	body := map[string]any{"name": "Header", "items": []any{map[string]any{"label": "Docs", "url": "https://example.com/docs"}}}
	if status, raw := apiRequest(t, f.app, http.MethodPut, "/api/v1/admin/menus/header/en", f.editorTok, body); status != fiber.StatusOK {
		t.Fatalf("PUT menu = %d %s, want 200", status, raw)
	}
	wantRun(t, f.onlyRun(t), "Ed Editor", "Saved menu 'Header'")
}

func TestTwoMenuEditsInTheDebounceWindowCountOnce(t *testing.T) {
	f := newDeployNamesApp(t)
	// The name stays fixed, so both summaries read the same; only the items change.
	for _, items := range [][]any{
		{},
		{map[string]any{"label": "Docs", "url": "https://example.com/docs"}},
	} {
		body := map[string]any{"name": "Header", "items": items}
		if status, raw := apiRequest(t, f.app, http.MethodPut, "/api/v1/admin/menus/header/en", f.editorTok, body); status != fiber.StatusOK {
			t.Fatalf("PUT menu = %d %s, want 200", status, raw)
		}
	}
	wantRun(t, f.onlyRun(t), "Ed Editor", "Saved menu 'Header' and 1 more change")
}

func uploadAs(t *testing.T, app *fiber.App, token, filename string, data []byte) (int, []byte) {
	t.Helper()
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	part, err := w.CreateFormFile("file", filename)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write(data)
	_ = w.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/media", &body)
	req.Header.Set("Content-Type", w.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out bytes.Buffer
	_, _ = out.ReadFrom(resp.Body)
	return resp.StatusCode, out.Bytes()
}

func TestMediaUploadSummaryUsesTheCleanedName(t *testing.T) {
	f := newDeployNamesApp(t)
	status, raw := uploadAs(t, f.app, f.editorTok, `C:\Users\alice\Secret Plan.png`, namesPNG(t))
	if status != fiber.StatusCreated {
		t.Fatalf("upload = %d %s, want 201", status, raw)
	}
	run := f.onlyRun(t)
	if strings.Contains(run.Summary, "alice") || strings.Contains(run.Summary, `\`) {
		t.Fatalf("summary %q leaks the client path", run.Summary)
	}
	wantRun(t, run, "Ed Editor", "Uploaded file 'secret-plan.png'")
}

func TestMediaDeleteNamesTheFileOnce(t *testing.T) {
	f := newDeployNamesApp(t)
	status, raw := uploadAs(t, f.app, f.editorTok, "photo.png", namesPNG(t))
	if status != fiber.StatusCreated {
		t.Fatalf("upload = %d %s, want 201", status, raw)
	}
	item := decodeData[media.Item](t, raw)
	f.runs(t) // the upload's own run
	if status, raw := apiRequest(t, f.app, http.MethodDelete, "/api/v1/admin/media/"+item.ID.String(), f.editorTok, nil); status != fiber.StatusNoContent {
		t.Fatalf("DELETE media = %d %s, want 204", status, raw)
	}
	purge := media.NewPurgeWorker(f.pool, f.driver, f.notify)
	for _, args := range testdb.QueuedArgs[media.PurgeDeletedArgs](t, f.pool, "purge_deleted_media") {
		if err := purge.Work(t.Context(), &river.Job[media.PurgeDeletedArgs]{Args: args}); err != nil {
			t.Fatalf("purge deleted media: %v", err)
		}
	}
	run := f.runs(t)[0]
	if strings.Contains(run.Summary, "more change") {
		t.Fatalf("summary %q counts the purge after the object is gone as a change", run.Summary)
	}
	wantRun(t, run, "Ed Editor", "Deleted file 'photo.png'")
}

func TestTermRedirectLanguageAndSettingWritesNameThemselves(t *testing.T) {
	f := newDeployNamesApp(t)
	testdb.RemoveLanguages(t, f.pool, "sv")
	t.Cleanup(func() { testdb.RemoveLanguages(t, f.pool, "sv") })
	cases := []struct {
		name, method, path, tok, summary, actor string
		body                                    any
	}{
		{"term", http.MethodPost, "/api/v1/admin/terms", f.editorTok, "Created term 'News'", "Ed Editor",
			map[string]any{"taxonomy": "category", "lang": "en", "slug": "news", "name": "News"}},
		{"redirect", http.MethodPost, "/api/v1/admin/redirects", f.editorTok, "Created redirect '/old'", "Ed Editor",
			map[string]any{"source_path": "/old", "target": "/new/", "status": 301}},
		{"language", http.MethodPost, "/api/v1/admin/languages", f.adminTok, "Added language 'sv'", "Alice Admin",
			map[string]any{"code": "sv", "name": "Svenska"}},
		{"setting", http.MethodPut, "/api/v1/admin/settings", f.adminTok, "Updated site settings", "Alice Admin",
			map[string]any{"timezone": "UTC"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			status, raw := apiRequest(t, f.app, c.method, c.path, c.tok, c.body)
			if status/100 != 2 {
				t.Fatalf("%s %s = %d %s, want 2xx", c.method, c.path, status, raw)
			}
			wantRun(t, f.runs(t)[0], c.actor, c.summary)
		})
	}
}

func TestTermRedirectAndLanguageEditsNameThemselves(t *testing.T) {
	f := newDeployNamesApp(t)
	testdb.RemoveLanguages(t, f.pool, "sv")
	t.Cleanup(func() { testdb.RemoveLanguages(t, f.pool, "sv") })
	cases := []struct {
		name, createPath, editMethod, editPath, tok, summary, actor string
		create, edit                                                any
	}{
		{"term", "/api/v1/admin/terms", http.MethodPut, "/api/v1/admin/terms/", f.editorTok, "Updated term 'Headlines'", "Ed Editor",
			map[string]any{"taxonomy": "category", "lang": "en", "slug": "news", "name": "News"},
			map[string]any{"taxonomy": "category", "lang": "en", "slug": "news", "name": "Headlines"}},
		{"redirect", "/api/v1/admin/redirects", http.MethodPut, "/api/v1/admin/redirects/", f.editorTok, "Updated redirect '/old'", "Ed Editor",
			map[string]any{"source_path": "/old", "target": "/new/", "status": 301},
			map[string]any{"source_path": "/old", "target": "/newer/", "status": 302}},
		{"language", "/api/v1/admin/languages", http.MethodPatch, "/api/v1/admin/languages/sv", f.adminTok, "Updated language 'sv'", "Alice Admin",
			map[string]any{"code": "sv", "name": "Svenska"},
			map[string]any{"name": "Svenska (Sverige)"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			status, raw := apiRequest(t, f.app, http.MethodPost, c.createPath, c.tok, c.create)
			if status != fiber.StatusCreated {
				t.Fatalf("POST %s = %d %s, want 201", c.createPath, status, raw)
			}
			f.runs(t) // the creation's own run
			path := c.editPath
			if c.name != "language" {
				path += decodeData[struct {
					ID uuid.UUID `json:"id"`
				}](t, raw).ID.String()
			}
			if status, raw := apiRequest(t, f.app, c.editMethod, path, c.tok, c.edit); status != fiber.StatusOK {
				t.Fatalf("%s %s = %d %s, want 200", c.editMethod, path, status, raw)
			}
			wantRun(t, f.runs(t)[0], c.actor, c.summary)
		})
	}
}

func namesPNG(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
