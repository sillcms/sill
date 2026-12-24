package httpapi

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"gocms/api/internal/auth"
	"gocms/api/internal/deploy"
	"gocms/api/internal/globals"
	"gocms/api/internal/languages"
)

func TestDeployHistoryNamesOnlyWhatTheCallerMaySee(t *testing.T) {
	app, pool, authStore := newDeployRetryApp(t)
	_, admin := deployRetryToken(t, authStore, auth.RoleAdministrator, nil)
	_, editor := deployRetryToken(t, authStore, auth.RoleEditor, nil)
	_, runOnly := deployRetryToken(t, authStore, auth.RoleEditor, []string{string(auth.CapDeploysRun)})
	_, runAndEntries := deployRetryToken(t, authStore, auth.RoleEditor, []string{string(auth.CapDeploysRun), string(auth.CapEntriesEditAny)})
	_, runAndManage := deployRetryToken(t, authStore, auth.RoleEditor, []string{"deploys:run", "entries:edit_any", "terms:manage", "menus:manage", "redirects:manage", "media:manage_any"})
	_, runAndPeople := deployRetryToken(t, authStore, auth.RoleEditor, []string{string(auth.CapDeploysRun), string(auth.CapEntriesRead)})
	_, manageOnly := deployRetryToken(t, authStore, auth.RoleAdministrator, []string{string(auth.CapDeploysManage)})
	manageScopes := []string{string(auth.CapDeploysManage)}
	for _, c := range runTextCaps {
		manageScopes = append(manageScopes, string(c))
	}
	_, manageAndText := deployRetryToken(t, authStore, auth.RoleAdministrator, manageScopes)
	// One token per capability the text takes, holding all the others. The list is
	// written out, so a capability dropped from runTextCaps fails here.
	textScopes := []string{"entries:read", "entries:edit_any", "terms:manage", "menus:manage", "redirects:manage", "media:upload", "media:manage_any"}
	lacksOne := map[string]string{}
	for _, c := range textScopes {
		scopes := slices.DeleteFunc(append([]string{"deploys:manage"}, textScopes...), func(scope string) bool { return scope == c })
		_, lacksOne[c] = deployRetryToken(t, authStore, auth.RoleAdministrator, scopes)
	}
	_, noDeploys := deployRetryToken(t, authStore, auth.RoleEditor, []string{string(auth.CapEntriesEditAny)})
	_, author := deployRetryToken(t, authStore, auth.RoleAuthor, nil)

	jobs, err := river.NewClient[pgx.Tx](riverpgxv5.New(pool), &river.Config{})
	if err != nil {
		t.Fatalf("river client: %v", err)
	}
	notifier := deploy.NewNotifier(jobs, deploy.Settings{Debounce: time.Millisecond})
	worker := deploy.NewWorker(pool, deploy.Settings{Debounce: time.Millisecond}, deploy.PublisherFunc(func(context.Context, deploy.PublishEvent) error { return nil }))
	publish := func() {
		t.Helper()
		if err := worker.Work(t.Context(), &river.Job[deploy.StaticDeployArgs]{Args: deploy.StaticDeployArgs{Reason: "content_changed"}}); err != nil {
			t.Fatalf("deploy worker: %v", err)
		}
	}

	person, err := authStore.CreateUser(t.Context(), "person@example.test", "Pat Publisher", auth.RoleEditor)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	impersonator, err := authStore.CreateUser(t.Context(), "root@example.test", "Robin Root", auth.RoleAdministrator)
	if err != nil {
		t.Fatalf("create administrator: %v", err)
	}
	// The stores write these two, so a reworded summary fails here. testdb keeps
	// both tables between tests.
	hidden := false
	if _, err := globals.NewStore(pool, notifier).Create(t.Context(), globals.Input{Key: "history_banner", Label: "Unannounced banner", Type: globals.TypeText, Public: &hidden}); err != nil {
		t.Fatalf("create hidden global: %v", err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM globals WHERE key = 'history_banner'`) })
	publish()
	if _, err := languages.NewStore(pool, notifier).Create(t.Context(), languages.Input{Code: "pt-BR", Name: "Unannounced language"}); err != nil {
		t.Fatalf("create language: %v", err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM languages WHERE code = 'pt-BR'`) })
	publish()
	if _, err := pool.Exec(t.Context(), `INSERT INTO deploys (status, kind, summary, failed_page, hook_name, actor_id, impersonator_id, finished_at) VALUES
		('succeeded', 'publish', 'Retried run 1 (Created global ''Unannounced banner'' and 2 more changes)', '', '', NULL, NULL, now()),
		('succeeded', 'publish', 'Created redirect ''/zebra-old''', '', '', NULL, NULL, now()),
		('succeeded', 'publish', 'Published ''Secret plan''', '', '', NULL, NULL, now()),
		('succeeded', 'hook', 'Ran the internal-build deploy hook', '', 'internal-build', NULL, NULL, now()),
		('succeeded', 'hook', 'Published ''Secret plan''', '', 'internal-build', NULL, NULL, now()),
		('succeeded', 'publish', 'Updated global ''Unannounced banner''', '', '', $1, $2, now()),
		('failed', 'publish', 'Updated ''Secret plan''', '/missing-render/index.html', '', $1, $2, now())`, person.ID, impersonator.ID); err != nil {
		t.Fatalf("insert runs: %v", err)
	}
	var failedID int64
	if err := pool.QueryRow(t.Context(), `SELECT max(id) FROM deploys`).Scan(&failedID); err != nil {
		t.Fatal(err)
	}
	const list, live = "/api/v1/admin/deploys", "/api/v1/admin/deploys/live"
	one := list + "/" + strconv.FormatInt(failedID, 10)

	// What each response names when the caller may see everything.
	const (
		entry    = "secret"
		failed   = "missing-render"
		redirect = "zebra-old"
		global   = "unannounced banner"
		language = "pt-br"
		hook     = "internal-build"
		actor    = "pat publisher"
		viewer   = "robin root"
	)
	names := map[string][]string{
		list: {entry, failed, redirect, global, language, hook, actor, viewer},
		live: {entry, failed, global, actor, viewer},
		one:  {entry, failed, actor, viewer},
	}
	for _, tc := range []struct {
		name   string
		token  string
		status int
		sees   []string
	}{
		{"administrator", admin, fiber.StatusOK, []string{entry, failed, redirect, global, language, hook, actor, viewer}},
		{"editor", editor, fiber.StatusOK, []string{entry, failed, redirect, actor, viewer}},
		{"editor token with deploys:run only", runOnly, fiber.StatusOK, nil},
		{"editor token with deploys:run and entries:edit_any", runAndEntries, fiber.StatusOK, nil},
		{"editor token without entries:read and media:upload", runAndManage, fiber.StatusOK, nil},
		{"editor token with deploys:run and entries:read", runAndPeople, fiber.StatusOK, []string{actor, viewer}},
		{"administrator token with deploys:manage only", manageOnly, fiber.StatusOK, []string{hook}},
		{"administrator token without settings:manage", manageAndText, fiber.StatusOK, []string{entry, failed, redirect, hook, actor, viewer}},
		{"editor token without deploys:run", noDeploys, fiber.StatusForbidden, nil},
		{"author", author, fiber.StatusForbidden, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for path, all := range names {
				status, raw := apiRequest(t, app, http.MethodGet, path, tc.token, nil)
				if status != tc.status {
					t.Fatalf("GET %s = %d %s, want %d", path, status, raw, tc.status)
				}
				for _, name := range all {
					if got, want := strings.Contains(strings.ToLower(string(raw)), name), slices.Contains(tc.sees, name); got != want {
						t.Errorf("GET %s names %q = %v, want %v", path, name, got, want)
					}
				}
			}
		})
	}

	for c, token := range lacksOne {
		status, raw := apiRequest(t, app, http.MethodGet, list, token, nil)
		if status != fiber.StatusOK {
			t.Errorf("a token without %s gets %d %s, want 200", c, status, raw)
		}
		for _, named := range []string{entry, failed} {
			if strings.Contains(strings.ToLower(string(raw)), named) {
				t.Errorf("a token without %s reads %q from the runs", c, named)
			}
		}
	}

	_, raw := apiRequest(t, app, http.MethodGet, list, manageOnly, nil)
	runs := decodeData[[]deploy.Run](t, raw)
	if len(runs) != 9 {
		t.Fatalf("manage-only history = %+v, want all nine runs", runs)
	}
	for _, r := range runs {
		if r.Summary != "" || r.FailedPage != "" || r.Actor != nil || r.Impersonator != nil {
			t.Errorf("manage-only run = %+v, want summary, failed page and people empty", r)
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
